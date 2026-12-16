package wechatoa

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"regexp"
	"sort"
	"strings"
)

const pkcs7BlockSize = 32

// VerifySignature validates WeChat's SHA1 webhook query signature.
func VerifySignature(token, timestamp, nonce, signature string) bool {
	if token == "" || timestamp == "" || nonce == "" || signature == "" {
		return false
	}
	expected := Sign(token, timestamp, nonce)

	return subtle.ConstantTimeCompare([]byte(strings.ToLower(signature)), []byte(expected)) == 1
}

// VerifyMsgSignature validates WeChat Safe Mode's SHA1 message signature.
func VerifyMsgSignature(token, timestamp, nonce, encrypted, msgSignature string) bool {
	if token == "" || timestamp == "" || nonce == "" || encrypted == "" || msgSignature == "" {
		return false
	}
	expected := Sign(token, timestamp, nonce, encrypted)

	return subtle.ConstantTimeCompare([]byte(strings.ToLower(msgSignature)), []byte(expected)) == 1
}

// Sign computes the sorted-concat SHA1 hex digest required by WeChat webhooks.
func Sign(parts ...string) string {
	copied := append([]string(nil), parts...)
	sort.Strings(copied)
	sum := sha1.Sum([]byte(strings.Join(copied, "")))

	return hex.EncodeToString(sum[:])
}

func decodeAESKey(encodingAESKey string) ([]byte, error) {
	trimmed := strings.TrimSpace(encodingAESKey)
	if len(trimmed) != 43 {
		return nil, errors.New("wechat encoding_aes_key must be 43 characters")
	}
	key, err := base64.StdEncoding.DecodeString(trimmed + "=")
	if err != nil || len(key) != 32 {
		return nil, errors.New("invalid wechat encoding_aes_key")
	}

	return key, nil
}

// DecryptMessage decrypts a WeChat Safe Mode AES-256-CBC payload and verifies
// the trailing AppID matches expectedAppID (when provided).
func DecryptMessage(encodingAESKey, encryptedBase64, expectedAppID string) ([]byte, error) {
	key, err := decodeAESKey(encodingAESKey)
	if err != nil {
		return nil, err
	}
	ciphertext, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encryptedBase64))
	if err != nil {
		return nil, fmt.Errorf("decode ciphertext: %w", err)
	}
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, errors.New("invalid ciphertext block size")
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, key[:aes.BlockSize]).CryptBlocks(plain, ciphertext)

	unpadded, err := pkcs7Unpad(plain, pkcs7BlockSize)
	if err != nil {
		return nil, err
	}
	if len(unpadded) < 20 {
		return nil, errors.New("decrypted payload too short")
	}

	msgLen := int(binary.BigEndian.Uint32(unpadded[16:20]))
	if msgLen < 0 || 20+msgLen > len(unpadded) {
		return nil, errors.New("invalid decrypted message length")
	}
	xmlBytes := unpadded[20 : 20+msgLen]
	appID := string(unpadded[20+msgLen:])
	if expectedAppID != "" && appID != expectedAppID {
		return nil, errors.New("decrypted app_id mismatch")
	}

	return xmlBytes, nil
}

// EncryptMessage encrypts a passive XML reply in WeChat Safe Mode format.
func EncryptMessage(encodingAESKey, appID string, plainXML []byte) (string, error) {
	key, err := decodeAESKey(encodingAESKey)
	if err != nil {
		return "", err
	}
	prefix := make([]byte, 16)
	if _, err := rand.Read(prefix); err != nil {
		return "", err
	}
	lenBuf := make([]byte, 4)
	binary.BigEndian.PutUint32(lenBuf, uint32(len(plainXML)))

	var raw bytes.Buffer
	raw.Write(prefix)
	raw.Write(lenBuf)
	raw.Write(plainXML)
	raw.WriteString(appID)

	padded := pkcs7Pad(raw.Bytes(), pkcs7BlockSize)
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	ciphertext := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, key[:aes.BlockSize]).CryptBlocks(ciphertext, padded)

	return base64.StdEncoding.EncodeToString(ciphertext), nil
}

func pkcs7Pad(data []byte, blockSize int) []byte {
	pad := blockSize - (len(data) % blockSize)
	if pad == 0 {
		pad = blockSize
	}
	out := make([]byte, len(data)+pad)
	copy(out, data)
	for i := len(data); i < len(out); i++ {
		out[i] = byte(pad)
	}

	return out
}

func pkcs7Unpad(data []byte, blockSize int) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("empty plaintext")
	}
	pad := int(data[len(data)-1])
	if pad < 1 || pad > blockSize || pad > len(data) {
		return nil, errors.New("invalid pkcs7 padding")
	}
	for _, b := range data[len(data)-pad:] {
		if int(b) != pad {
			return nil, errors.New("invalid pkcs7 padding bytes")
		}
	}

	return data[:len(data)-pad], nil
}

// EncryptedEnvelope is the outer XML wrapper sent by WeChat in Safe Mode.
type EncryptedEnvelope struct {
	XMLName    xml.Name `xml:"xml"`
	ToUserName string   `xml:"ToUserName"`
	Encrypt    string   `xml:"Encrypt"`
}

// InboundMessage represents a decoded WeChat Official Account XML message/event.
type InboundMessage struct {
	XMLName      xml.Name `xml:"xml"`
	ToUserName   string   `xml:"ToUserName"`
	FromUserName string   `xml:"FromUserName"`
	CreateTime   int64    `xml:"CreateTime"`
	MsgType      string   `xml:"MsgType"`
	Content      string   `xml:"Content"`
	MsgId        string   `xml:"MsgId"`
	PicUrl       string   `xml:"PicUrl"`
	MediaId      string   `xml:"MediaId"`
	Event        string   `xml:"Event"`
	EventKey     string   `xml:"EventKey"`
}

// ParseInboundXML decodes a plaintext WeChat XML message.
func ParseInboundXML(raw []byte) (InboundMessage, error) {
	var msg InboundMessage
	if err := xml.Unmarshal(raw, &msg); err != nil {
		return InboundMessage{}, err
	}

	return msg, nil
}

type cdata struct {
	Value string `xml:",cdata"`
}

type passiveTextReply struct {
	XMLName      xml.Name `xml:"xml"`
	ToUserName   cdata    `xml:"ToUserName"`
	FromUserName cdata    `xml:"FromUserName"`
	CreateTime   int64    `xml:"CreateTime"`
	MsgType      cdata    `xml:"MsgType"`
	Content      cdata    `xml:"Content"`
}

type encryptedReplyEnvelope struct {
	XMLName      xml.Name `xml:"xml"`
	Encrypt      cdata    `xml:"Encrypt"`
	MsgSignature cdata    `xml:"MsgSignature"`
	TimeStamp    string   `xml:"TimeStamp"`
	Nonce        cdata    `xml:"Nonce"`
}

// BuildPassiveTextReply encodes a synchronous WeChat passive XML text reply.
func BuildPassiveTextReply(toUser, fromUser string, timestamp int64, content string) ([]byte, error) {
	return xml.Marshal(passiveTextReply{
		ToUserName:   cdata{Value: toUser},
		FromUserName: cdata{Value: fromUser},
		CreateTime:   timestamp,
		MsgType:      cdata{Value: "text"},
		Content:      cdata{Value: content},
	})
}

// BuildEncryptedReply wraps a plaintext XML reply into a signed Safe Mode XML
// envelope ready to return directly to WeChat.
func BuildEncryptedReply(token, encodingAESKey, appID, timestamp, nonce string, plainXML []byte) ([]byte, error) {
	enc, err := EncryptMessage(encodingAESKey, appID, plainXML)
	if err != nil {
		return nil, err
	}
	sig := Sign(token, timestamp, nonce, enc)

	return xml.Marshal(encryptedReplyEnvelope{
		Encrypt:      cdata{Value: enc},
		MsgSignature: cdata{Value: sig},
		TimeStamp:    timestamp,
		Nonce:        cdata{Value: nonce},
	})
}

var (
	reBold   = regexp.MustCompile(`\*\*(.+?)\*\*`)
	reItalic = regexp.MustCompile(`\*(.+?)\*`)
	reCode   = regexp.MustCompile("`([^`]+)`")
	reLink   = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^)\s]+)\)`)
)

// RenderWeChatHTML converts Markdown content and optional inline mmbiz image
// URLs into clean, XSS-safe HTML with inline styling compatible with the WeChat
// Official Account article editor.
func RenderWeChatHTML(markdown string, inlineImageURLs []string) string {
	lines := strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n")
	var out strings.Builder
	var para []string
	inList := false

	flushPara := func() {
		if len(para) == 0 {
			return
		}
		out.WriteString(`<p style="margin:0 0 14px;line-height:1.8;font-size:15px;color:#222;">`)
		out.WriteString(formatInlineMarkdown(strings.Join(para, "<br/>")))
		out.WriteString(`</p>`)
		para = para[:0]
	}
	closeList := func() {
		if inList {
			out.WriteString(`</ul>`)
			inList = false
		}
	}

	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			flushPara()
			closeList()
			continue
		}
		switch {
		case strings.HasPrefix(line, "### "):
			flushPara()
			closeList()
			out.WriteString(`<h3 style="margin:18px 0 10px;font-size:16px;font-weight:600;color:#111;">`)
			out.WriteString(formatInlineMarkdown(strings.TrimPrefix(line, "### ")))
			out.WriteString(`</h3>`)
		case strings.HasPrefix(line, "## "):
			flushPara()
			closeList()
			out.WriteString(`<h2 style="margin:20px 0 12px;font-size:18px;font-weight:600;color:#111;">`)
			out.WriteString(formatInlineMarkdown(strings.TrimPrefix(line, "## ")))
			out.WriteString(`</h2>`)
		case strings.HasPrefix(line, "# "):
			flushPara()
			closeList()
			out.WriteString(`<h1 style="margin:22px 0 14px;font-size:20px;font-weight:700;color:#111;">`)
			out.WriteString(formatInlineMarkdown(strings.TrimPrefix(line, "# ")))
			out.WriteString(`</h1>`)
		case strings.HasPrefix(line, "> "):
			flushPara()
			closeList()
			out.WriteString(`<blockquote style="margin:14px 0;padding:10px 14px;border-left:3px solid #3b82f6;background:#f8fafc;color:#475569;font-size:14px;line-height:1.7;">`)
			out.WriteString(formatInlineMarkdown(strings.TrimPrefix(line, "> ")))
			out.WriteString(`</blockquote>`)
		case strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* "):
			flushPara()
			if !inList {
				out.WriteString(`<ul style="margin:0 0 14px;padding-left:20px;line-height:1.8;font-size:15px;color:#222;">`)
				inList = true
			}
			out.WriteString(`<li style="margin:4px 0;">`)
			out.WriteString(formatInlineMarkdown(strings.TrimSpace(line[2:])))
			out.WriteString(`</li>`)
		default:
			closeList()
			para = append(para, line)
		}
	}
	flushPara()
	closeList()

	for _, imgURL := range inlineImageURLs {
		imgURL = strings.TrimSpace(imgURL)
		if imgURL == "" {
			continue
		}
		out.WriteString(`<p style="margin:16px 0;text-align:center;"><img src="`)
		out.WriteString(html.EscapeString(imgURL))
		out.WriteString(`" style="max-width:100%;height:auto;border-radius:6px;" /></p>`)
	}

	return out.String()
}

func formatInlineMarkdown(s string) string {
	escaped := html.EscapeString(s)
	escaped = strings.ReplaceAll(escaped, "&lt;br/&gt;", "<br/>")
	escaped = reCode.ReplaceAllString(escaped, `<code style="padding:2px 5px;border-radius:4px;background:#f1f5f9;font-size:13px;">$1</code>`)
	escaped = reBold.ReplaceAllString(escaped, `<strong>$1</strong>`)
	escaped = reItalic.ReplaceAllString(escaped, `<em>$1</em>`)
	escaped = reLink.ReplaceAllString(escaped, `<a href="$2" style="color:#2563eb;text-decoration:underline;">$1</a>`)

	return escaped
}
