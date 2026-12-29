package wechatpersonal

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/provider/wechat_personal/internal/qrdecode"
)

// HTTPTransportConfig configures HTTPTransport for a single agent-wechat account.
type HTTPTransportConfig struct {
	BaseURL      string
	AccountID    string
	APIToken     string
	HTTPClient   *http.Client
	StreamClient *http.Client
	PollInterval time.Duration
	MaxPollWait  time.Duration
}

// HTTPTransport implements Transport against the real agent-wechat HTTP + SSE API.
type HTTPTransport struct {
	baseURL      string
	accountID    string
	apiToken     string
	httpClient   *http.Client
	streamClient *http.Client
	pollInterval time.Duration
	maxPollWait  time.Duration
}

var _ Transport = (*HTTPTransport)(nil)

// NewHTTPTransport constructs an HTTPTransport targeting baseURL for accountID.
func NewHTTPTransport(cfg HTTPTransportConfig) (*HTTPTransport, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "daemon_url must not be empty")
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid daemon_url %q", cfg.BaseURL))
	}
	if err := validatePathSegment("account_id", cfg.AccountID); err != nil {
		return nil, err
	}
	client := cfg.HTTPClient
	if client == nil {
		client = newDefaultHTTPClient(defaultHTTPTimeout)
	} else if client.Transport == nil {
		cp := *client
		cp.Transport = newDefaultHTTPClient(defaultHTTPTimeout).Transport
		client = &cp
	}
	streamClient := cfg.StreamClient
	if streamClient == nil {
		streamClient = newStreamHTTPClient()
	} else if streamClient.Transport == nil {
		cp := *streamClient
		cp.Transport = newStreamHTTPClient().Transport
		streamClient = &cp
	}
	poll := cfg.PollInterval
	if poll <= 0 {
		poll = defaultPollInterval
	}
	maxWait := cfg.MaxPollWait
	if maxWait <= 0 {
		maxWait = 20 * time.Second
	}
	return &HTTPTransport{
		baseURL:      base,
		accountID:    cfg.AccountID,
		apiToken:     cfg.APIToken,
		httpClient:   client,
		streamClient: streamClient,
		pollInterval: poll,
		maxPollWait:  maxWait,
	}, nil
}

func (t *HTTPTransport) accountPath(suffix string) string {
	return t.baseURL + "/v1/accounts/" + url.PathEscape(t.accountID) + suffix
}

func newIdempotencyKey(prefix string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	if prefix == "" {
		prefix = "wx"
	}
	return prefix + "-" + hex.EncodeToString(b[:])
}

func (t *HTTPTransport) applyHeaders(req *http.Request, idempotencyKey string) {
	if t.apiToken != "" {
		req.Header.Set("Authorization", "Bearer "+t.apiToken)
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
}

func (t *HTTPTransport) doJSON(ctx context.Context, method, fullURL, idempotencyKey string, reqBody, out any) (int, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		buf, err := json.Marshal(reqBody)
		if err != nil {
			return 0, domain.WrapError(domain.ErrInvalidArgument, "marshal request: "+err.Error())
		}
		bodyReader = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return 0, mapAgentWeChatError(err)
	}
	t.applyHeaders(req, idempotencyKey)
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")

	resp, err := t.httpClient.Do(req)
	if err != nil {
		return 0, mapAgentWeChatError(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		errBytes, _ := readBoundedBody(resp.Body, maxErrorBodyBytes)
		return resp.StatusCode, mapAgentWeChatError(parseAPIError(resp.StatusCode, resp.Header, errBytes))
	}
	if resp.StatusCode == http.StatusNoContent || out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
		return resp.StatusCode, nil
	}
	data, err := readBoundedBody(resp.Body, 16*1024*1024)
	if err != nil {
		return resp.StatusCode, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return resp.StatusCode, nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return resp.StatusCode, domain.WrapError(domain.ErrUpstreamTemporary, "decode daemon JSON: "+err.Error())
	}
	return resp.StatusCode, nil
}

func (t *HTTPTransport) doBytes(ctx context.Context, method, fullURL, accept string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, method, fullURL, nil)
	if err != nil {
		return nil, "", mapAgentWeChatError(err)
	}
	t.applyHeaders(req, "")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := t.httpClient.Do(req)
	if err != nil {
		return nil, "", mapAgentWeChatError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		errBytes, _ := readBoundedBody(resp.Body, maxErrorBodyBytes)
		return nil, "", mapAgentWeChatError(parseAPIError(resp.StatusCode, resp.Header, errBytes))
	}
	data, err := readBoundedBody(resp.Body, 16*1024*1024)
	if err != nil {
		return nil, "", err
	}
	return data, resp.Header.Get("Content-Type"), nil
}

func (t *HTTPTransport) doStreamDownload(ctx context.Context, fullURL string) (io.ReadCloser, string, string, int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return nil, "", "", 0, mapAgentWeChatError(err)
	}
	t.applyHeaders(req, "")
	resp, err := t.streamClient.Do(req)
	if err != nil {
		return nil, "", "", 0, mapAgentWeChatError(err)
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		errBytes, _ := readBoundedBody(resp.Body, maxErrorBodyBytes)
		return nil, "", "", 0, mapAgentWeChatError(parseAPIError(resp.StatusCode, resp.Header, errBytes))
	}
	mimeType := resp.Header.Get("Content-Type")
	filename := ""
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		if _, after, ok := strings.Cut(cd, "filename="); ok {
			filename = strings.Trim(strings.TrimSpace(after), `"`)
		}
	}
	return resp.Body, mimeType, filename, resp.ContentLength, nil
}

func (t *HTTPTransport) doBinaryUpload(ctx context.Context, method, fullURL, mimeType string, data []byte) error {
	if mimeType == "" {
		mimeType = "image/png"
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bytes.NewReader(data))
	if err != nil {
		return mapAgentWeChatError(err)
	}
	t.applyHeaders(req, "")
	req.Header.Set("Content-Type", mimeType)
	resp, err := t.httpClient.Do(req)
	if err != nil {
		return mapAgentWeChatError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		errBytes, _ := readBoundedBody(resp.Body, maxErrorBodyBytes)
		return mapAgentWeChatError(parseAPIError(resp.StatusCode, resp.Header, errBytes))
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
	return nil
}

func (t *HTTPTransport) waitOperation(ctx context.Context, op NativeOperation) (NativeOperation, error) {
	state := strings.ToLower(strings.TrimSpace(op.State))
	if state == "" || state == "succeeded" {
		return op, nil
	}
	if state == "needs_review" {
		return op, needsReviewError(op.Kind, op.ID, op.Code, op.Reason)
	}
	if state == "failed" || state == "expired" || state == "canceled" {
		return op, mapAgentWeChatError(&APIError{
			StatusCode: http.StatusBadGateway,
			Code:       op.Code,
			Reason:     op.Reason,
			Message:    op.Message,
		})
	}
	if op.ID == "" {
		return op, nil
	}

	pollCtx, cancel := context.WithTimeout(ctx, t.maxPollWait)
	defer cancel()
	ticker := time.NewTicker(t.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-pollCtx.Done():
			return op, mapAgentWeChatError(pollCtx.Err())
		case <-ticker.C:
			cur, err := t.GetOperation(pollCtx, op.ID)
			if err != nil {
				return op, err
			}
			op = cur
			switch strings.ToLower(strings.TrimSpace(op.State)) {
			case "succeeded":
				return op, nil
			case "needs_review":
				return op, needsReviewError(op.Kind, op.ID, op.Code, op.Reason)
			case "failed", "expired", "canceled":
				return op, mapAgentWeChatError(&APIError{
					StatusCode: http.StatusBadGateway,
					Code:       op.Code,
					Reason:     op.Reason,
					Message:    op.Message,
				})
			}
		}
	}
}

func (t *HTTPTransport) doAsyncJSON(ctx context.Context, method, fullURL, idempotencyKey string, reqBody, out any) error {
	var raw json.RawMessage
	status, err := t.doJSON(ctx, method, fullURL, idempotencyKey, reqBody, &raw)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if status == http.StatusAccepted {
		var op NativeOperation
		if json.Unmarshal(raw, &op) == nil && op.State != "" && op.ID != "" {
			done, err := t.waitOperation(ctx, op)
			if err != nil {
				return err
			}
			if out != nil && len(bytes.TrimSpace(done.Result)) > 0 {
				if err := json.Unmarshal(done.Result, out); err == nil {
					return nil
				}
			}
			if out != nil {
				_ = json.Unmarshal(raw, out)
			}
			return nil
		}
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, "decode async response: "+err.Error())
		}
	}
	return nil
}

func buildQuery(kv ...string) string {
	q := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			q.Set(kv[i], kv[i+1])
		}
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

func intStr(v int32) string {
	if v <= 0 {
		return ""
	}
	return strconv.FormatInt(int64(v), 10)
}

func boolStr(v bool) string {
	if !v {
		return ""
	}
	return "true"
}

func ensureIdem(key, prefix string) string {
	if strings.TrimSpace(key) != "" {
		return key
	}
	return newIdempotencyKey(prefix)
}

// --- Health, account, capabilities, auth, events ---

func (t *HTTPTransport) GetAccount(ctx context.Context) (AccountSummary, error) {
	var out AccountSummary
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath(""), "", nil, &out)
	return out, err
}

func (t *HTTPTransport) GetCapabilities(ctx context.Context) (AccountCapabilities, error) {
	var out AccountCapabilities
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/capabilities"), "", nil, &out)
	return out, err
}

func (t *HTTPTransport) StartLogin(ctx context.Context, req LoginRequest) (NativeOperation, error) {
	var out NativeOperation
	_, err := t.doJSON(ctx, http.MethodPost, t.accountPath("/auth/login"), "", req, &out)
	return out, err
}

func (t *HTTPTransport) GetOperation(ctx context.Context, operationID string) (NativeOperation, error) {
	if err := validatePathSegment("operation_id", operationID); err != nil {
		return NativeOperation{}, err
	}
	var out NativeOperation
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/account-operations/"+url.PathEscape(operationID)), "", nil, &out)
	return out, err
}

func (t *HTTPTransport) GetOperationQR(ctx context.Context, operationID string) ([]byte, error) {
	if err := validatePathSegment("operation_id", operationID); err != nil {
		return nil, err
	}
	data, _, err := t.doBytes(ctx, http.MethodGet, t.accountPath("/account-operations/"+url.PathEscape(operationID)+"/qr"), "image/png")
	return data, err
}

func (t *HTTPTransport) Logout(ctx context.Context, idempotencyKey string) error {
	return t.doAsyncJSON(ctx, http.MethodPost, t.accountPath("/logout"), ensureIdem(idempotencyKey, "logout"), nil, nil)
}

func (t *HTTPTransport) Sync(ctx context.Context) (NativeOperation, error) {
	var out NativeOperation
	_, err := t.doJSON(ctx, http.MethodPost, t.accountPath("/sync"), "", nil, &out)
	if err != nil {
		return NativeOperation{}, err
	}
	return t.waitOperation(ctx, out)
}

func (t *HTTPTransport) OpenEventStream(ctx context.Context, cursor string, newest bool) (<-chan StreamEvent, error) {
	qs := buildQuery("after", cursor, "newest", boolStr(newest && cursor == ""))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.accountPath("/events/stream")+qs, nil)
	if err != nil {
		return nil, mapAgentWeChatError(err)
	}
	t.applyHeaders(req, "")
	req.Header.Set("Accept", "text/event-stream")
	if cursor != "" {
		req.Header.Set("Last-Event-ID", cursor)
	}
	resp, err := t.streamClient.Do(req)
	if err != nil {
		return nil, mapAgentWeChatError(err)
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		errBytes, _ := readBoundedBody(resp.Body, maxErrorBodyBytes)
		return nil, mapAgentWeChatError(parseAPIError(resp.StatusCode, resp.Header, errBytes))
	}

	ch := make(chan StreamEvent, 64)
	go func() {
		defer resp.Body.Close()
		defer close(ch)

		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 64*1024), maxStreamLineBytes)

		var eventType, eventID string
		var dataLines []string

		flush := func() bool {
			if len(dataLines) == 0 {
				eventType = ""
				eventID = ""
				return true
			}
			payload := strings.Join(dataLines, "\n")
			dataLines = dataLines[:0]

			raw := json.RawMessage(payload)
			var probe struct {
				ID        string          `json:"id"`
				Cursor    string          `json:"cursor"`
				Kind      string          `json:"kind"`
				AccountID string          `json:"accountId"`
				ThreadID  string          `json:"threadId"`
				Timestamp string          `json:"timestamp"`
				Data      json.RawMessage `json:"data"`
			}
			var ev StreamEvent
			if err := json.Unmarshal(raw, &probe); err == nil && len(probe.Data) > 0 && (eventType == "" || probe.Kind == eventType) {
				ev = StreamEvent{
					ID:        probe.ID,
					Cursor:    probe.Cursor,
					Kind:      probe.Kind,
					AccountID: probe.AccountID,
					ThreadID:  probe.ThreadID,
					Timestamp: probe.Timestamp,
					Data:      probe.Data,
				}
			} else {
				ev = StreamEvent{
					ID:        eventID,
					Cursor:    eventID,
					Kind:      eventType,
					AccountID: probe.AccountID,
					ThreadID:  probe.ThreadID,
					Timestamp: probe.Timestamp,
					Data:      raw,
				}
				if ev.ID == "" {
					ev.ID = probe.ID
				}
			}
			if ev.Kind == "" {
				ev.Kind = eventType
			}
			if ev.ID == "" {
				ev.ID = eventID
			}
			if ev.Cursor == "" {
				ev.Cursor = eventID
			}
			eventType = ""
			eventID = ""

			select {
			case ch <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}

		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				if !flush() {
					return
				}
				continue
			}
			if strings.HasPrefix(line, ":") {
				continue
			}
			field, val, found := strings.Cut(line, ":")
			if !found {
				continue
			}
			val = strings.TrimPrefix(val, " ")
			switch field {
			case "event":
				eventType = val
			case "id":
				eventID = val
			case "data":
				dataLines = append(dataLines, val)
			}
		}
		_ = flush()
	}()
	return ch, nil
}

// --- Profile, status, typing ---

func (t *HTTPTransport) GetOwnProfile(ctx context.Context, refresh bool) (OwnProfileView, error) {
	var out OwnProfileView
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/profile")+buildQuery("refresh", boolStr(refresh)), "", nil, &out)
	return out, err
}

func (t *HTTPTransport) UpdateOwnProfile(ctx context.Context, patch OwnProfilePatchInput) (OwnProfileView, error) {
	var out OwnProfileView
	_, err := t.doJSON(ctx, http.MethodPatch, t.accountPath("/profile"), "", patch, &out)
	return out, err
}

func (t *HTTPTransport) UploadProfileAvatar(ctx context.Context, mimeType string, data []byte) error {
	return t.doBinaryUpload(ctx, http.MethodPut, t.accountPath("/profile/avatar"), mimeType, data)
}

func (t *HTTPTransport) UploadProfileCover(ctx context.Context, mimeType string, data []byte) error {
	return t.doBinaryUpload(ctx, http.MethodPut, t.accountPath("/profile/cover"), mimeType, data)
}

func (t *HTTPTransport) GetProfileQRCode(ctx context.Context) ([]byte, error) {
	data, _, err := t.doBytes(ctx, http.MethodGet, t.accountPath("/profile/qr-code"), "image/png")
	return data, err
}

func (t *HTTPTransport) GetTextStatus(ctx context.Context) (OwnTextStatusView, error) {
	var out OwnTextStatusView
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/profile/status"), "", nil, &out)
	return out, err
}

func (t *HTTPTransport) SetTextStatus(ctx context.Context, idempotencyKey string, req SetOwnTextStatusInput) (OwnTextStatus, error) {
	var raw json.RawMessage
	_, err := t.doJSON(ctx, http.MethodPut, t.accountPath("/profile/status"), ensureIdem(idempotencyKey, "status"), req, &raw)
	if err != nil {
		return OwnTextStatus{}, err
	}
	var view OwnTextStatusView
	if json.Unmarshal(raw, &view) == nil && view.Status != nil {
		return *view.Status, nil
	}
	var out OwnTextStatus
	if err := json.Unmarshal(raw, &out); err != nil {
		return OwnTextStatus{}, domain.WrapError(domain.ErrUpstreamTemporary, "decode text status: "+err.Error())
	}
	return out, nil
}

func (t *HTTPTransport) ClearTextStatus(ctx context.Context) (OwnTextStatusClearResult, error) {
	var out OwnTextStatusClearResult
	_, err := t.doJSON(ctx, http.MethodDelete, t.accountPath("/profile/status"), "", nil, &out)
	return out, err
}

func (t *HTTPTransport) SetTyping(ctx context.Context, threadID string, req TypingSendRequest) (TypingUpdate, error) {
	if err := validatePathSegment("thread_id", threadID); err != nil {
		return TypingUpdate{}, err
	}
	var out TypingUpdate
	_, err := t.doJSON(ctx, http.MethodPut, t.accountPath("/threads/"+url.PathEscape(threadID)+"/typing"), "", req, &out)
	return out, err
}

// --- Threads & messages ---

func (t *HTTPTransport) ListThreads(ctx context.Context, query string, limit int32, cursor string) (NativePage[NativeThread], error) {
	var out NativePage[NativeThread]
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/threads")+buildQuery("query", query, "limit", intStr(limit), "cursor", cursor), "", nil, &out)
	return out, err
}

func (t *HTTPTransport) ListMessages(ctx context.Context, threadID, before, after string, limit int32, cursor string) (NativePage[NativeMessage], error) {
	if err := validatePathSegment("thread_id", threadID); err != nil {
		return NativePage[NativeMessage]{}, err
	}
	var out NativePage[NativeMessage]
	u := t.accountPath("/threads/"+url.PathEscape(threadID)+"/messages") + buildQuery("before", before, "after", after, "limit", intStr(limit), "cursor", cursor)
	_, err := t.doJSON(ctx, http.MethodGet, u, "", nil, &out)
	return out, err
}

func (t *HTTPTransport) SearchMessages(ctx context.Context, threadID, query string, limit int32, cursor string) (NativePage[NativeMessage], error) {
	var out NativePage[NativeMessage]
	u := t.accountPath("/messages") + buildQuery("threadId", threadID, "query", query, "limit", intStr(limit), "cursor", cursor)
	_, err := t.doJSON(ctx, http.MethodGet, u, "", nil, &out)
	return out, err
}

func (t *HTTPTransport) GetMessage(ctx context.Context, messageID string) (NativeMessage, error) {
	if err := validatePathSegment("message_id", messageID); err != nil {
		return NativeMessage{}, err
	}
	var out NativeMessage
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/messages/"+url.PathEscape(messageID)), "", nil, &out)
	return out, err
}

func (t *HTTPTransport) waitSendOperation(ctx context.Context, op SendOperation) (SendOperation, error) {
	state := strings.ToLower(strings.TrimSpace(op.State))
	if state == "" || state == "succeeded" || state == "accepted" {
		return op, nil
	}
	errCode := op.Code
	if errCode == "" && op.ErrorCode != nil {
		errCode = *op.ErrorCode
	}
	if state == "needs_review" {
		return op, needsReviewError("send", op.ID, errCode, op.Reason)
	}
	if state == "failed" || state == "expired" || state == "canceled" || state == "cancelled" {
		return op, mapAgentWeChatError(&APIError{
			StatusCode: http.StatusBadGateway,
			Code:       errCode,
			Reason:     op.Reason,
		})
	}
	pollCtx, cancel := context.WithTimeout(ctx, t.maxPollWait)
	defer cancel()
	ticker := time.NewTicker(t.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-pollCtx.Done():
			return op, mapAgentWeChatError(pollCtx.Err())
		case <-ticker.C:
			var cur SendOperation
			if _, err := t.doJSON(pollCtx, http.MethodGet, t.accountPath("/sends/"+url.PathEscape(op.ID)), "", nil, &cur); err != nil {
				return op, err
			}
			op = cur
			curErrCode := op.Code
			if curErrCode == "" && op.ErrorCode != nil {
				curErrCode = *op.ErrorCode
			}
			switch strings.ToLower(strings.TrimSpace(op.State)) {
			case "succeeded", "accepted":
				return op, nil
			case "needs_review":
				return op, needsReviewError("send", op.ID, curErrCode, op.Reason)
			case "failed", "expired", "canceled", "cancelled":
				return op, mapAgentWeChatError(&APIError{
					StatusCode: http.StatusBadGateway,
					Code:       curErrCode,
					Reason:     op.Reason,
				})
			}
		}
	}
}

func (t *HTTPTransport) SendMessage(ctx context.Context, idempotencyKey string, intent SendIntent) (NativeMessage, error) {
	var raw json.RawMessage
	status, err := t.doJSON(ctx, http.MethodPost, t.accountPath("/sends"), ensureIdem(idempotencyKey, "send"), intent, &raw)
	if err != nil {
		return NativeMessage{}, err
	}
	if status == http.StatusAccepted {
		var op SendOperation
		if err := json.Unmarshal(raw, &op); err == nil && op.State != "" && op.ID != "" {
			done, err := t.waitSendOperation(ctx, op)
			if err != nil {
				return NativeMessage{}, err
			}
			if done.Message != nil {
				return *done.Message, nil
			}
			msgID := done.MessageID
			if msgID == "" && done.LocalMessageID != nil {
				msgID = *done.LocalMessageID
			}
			if msgID != "" {
				if fetched, fetchErr := t.GetMessage(ctx, msgID); fetchErr == nil {
					return fetched, nil
				}
				return NativeMessage{ID: msgID, ThreadID: intent.ThreadID, Kind: intent.Kind, Text: intent.Text, IsOutgoing: true}, nil
			}
			if done.ServerID != nil && *done.ServerID != "" {
				return NativeMessage{ID: *done.ServerID, ServerID: done.ServerID, ThreadID: intent.ThreadID, Kind: intent.Kind, Text: intent.Text, IsOutgoing: true}, nil
			}
			return NativeMessage{ID: done.ID, ThreadID: intent.ThreadID, Kind: intent.Kind, Text: intent.Text, IsOutgoing: true}, nil
		}
	}
	var msg NativeMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		return NativeMessage{}, domain.WrapError(domain.ErrUpstreamTemporary, "decode send response: "+err.Error())
	}
	return msg, nil
}

func (t *HTTPTransport) RecallMessage(ctx context.Context, idempotencyKey, messageID string) error {
	if err := validatePathSegment("message_id", messageID); err != nil {
		return err
	}
	return t.doAsyncJSON(ctx, http.MethodPost, t.accountPath("/messages/"+url.PathEscape(messageID)+"/recall"), ensureIdem(idempotencyKey, "recall"), nil, nil)
}

func (t *HTTPTransport) ForwardMessages(ctx context.Context, idempotencyKey string, req ForwardRequest) ([]NativeMessage, error) {
	var raw json.RawMessage
	if err := t.doAsyncJSON(ctx, http.MethodPost, t.accountPath("/forwards"), ensureIdem(idempotencyKey, "fwd"), req, &raw); err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	var direct []NativeMessage
	if json.Unmarshal(raw, &direct) == nil {
		return direct, nil
	}
	var fwdRes struct {
		Items []struct {
			LocalMessageID string `json:"localMessageId"`
			ServerID       string `json:"serverId"`
		} `json:"items"`
	}
	if json.Unmarshal(raw, &fwdRes) == nil && len(fwdRes.Items) > 0 {
		out := make([]NativeMessage, 0, len(fwdRes.Items))
		for _, it := range fwdRes.Items {
			id := firstNonEmpty(it.LocalMessageID, it.ServerID)
			if id != "" {
				out = append(out, NativeMessage{ID: id, ThreadID: req.Destination, IsOutgoing: true})
			}
		}
		return out, nil
	}
	return nil, nil
}

func (t *HTTPTransport) MarkRead(ctx context.Context, threadID string, req ThreadReadStateRequest) error {
	if err := validatePathSegment("thread_id", threadID); err != nil {
		return err
	}
	_, err := t.doJSON(ctx, http.MethodPost, t.accountPath("/threads/"+url.PathEscape(threadID)+"/read-state"), "", req, nil)
	return err
}

func (t *HTTPTransport) SetThreadUnreadMark(ctx context.Context, threadID string, req ThreadUnreadMarkRequest) (NativeThread, error) {
	if err := validatePathSegment("thread_id", threadID); err != nil {
		return NativeThread{}, err
	}
	var out NativeThread
	_, err := t.doJSON(ctx, http.MethodPut, t.accountPath("/threads/"+url.PathEscape(threadID)+"/unread-mark"), "", req, &out)
	return out, err
}

func (t *HTTPTransport) SetThreadNotifications(ctx context.Context, threadID string, req ThreadNotificationsRequest) (NativeThread, error) {
	if err := validatePathSegment("thread_id", threadID); err != nil {
		return NativeThread{}, err
	}
	var out NativeThread
	err := t.doAsyncJSON(ctx, http.MethodPut, t.accountPath("/threads/"+url.PathEscape(threadID)+"/notifications"), "", req, &out)
	return out, err
}

func (t *HTTPTransport) SetThreadPin(ctx context.Context, threadID string, req ThreadPinRequest) (NativeThread, error) {
	if err := validatePathSegment("thread_id", threadID); err != nil {
		return NativeThread{}, err
	}
	var out NativeThread
	err := t.doAsyncJSON(ctx, http.MethodPut, t.accountPath("/threads/"+url.PathEscape(threadID)+"/pin"), "", req, &out)
	return out, err
}

func (t *HTTPTransport) SetThreadFold(ctx context.Context, threadID string, req ThreadFoldRequest) (NativeThread, error) {
	if err := validatePathSegment("thread_id", threadID); err != nil {
		return NativeThread{}, err
	}
	var out NativeThread
	err := t.doAsyncJSON(ctx, http.MethodPut, t.accountPath("/threads/"+url.PathEscape(threadID)+"/fold"), "", req, &out)
	return out, err
}

func (t *HTTPTransport) TranslateMessage(ctx context.Context, messageID string, req MessageTranslationRequest) (MessageTranslation, error) {
	if err := validatePathSegment("message_id", messageID); err != nil {
		return MessageTranslation{}, err
	}
	var out MessageTranslation
	_, err := t.doJSON(ctx, http.MethodPost, t.accountPath("/messages/"+url.PathEscape(messageID)+"/translation"), "", req, &out)
	return out, err
}

func (t *HTTPTransport) ClearMessageTranslation(ctx context.Context, messageID string) error {
	if err := validatePathSegment("message_id", messageID); err != nil {
		return err
	}
	_, err := t.doJSON(ctx, http.MethodDelete, t.accountPath("/messages/"+url.PathEscape(messageID)+"/translation"), "", nil, nil)
	return err
}

func (t *HTTPTransport) TranscribeMessage(ctx context.Context, messageID string) (MessageTranscript, error) {
	if err := validatePathSegment("message_id", messageID); err != nil {
		return MessageTranscript{}, err
	}
	var out MessageTranscript
	_, err := t.doJSON(ctx, http.MethodPost, t.accountPath("/messages/"+url.PathEscape(messageID)+"/transcript"), "", nil, &out)
	return out, err
}

func (t *HTTPTransport) GetMessageArticle(ctx context.Context, messageID string, itemIndex int32) (MessageArticle, error) {
	if err := validatePathSegment("message_id", messageID); err != nil {
		return MessageArticle{}, err
	}
	qs := ""
	if itemIndex > 0 {
		qs = buildQuery("item", intStr(itemIndex))
	}
	var out MessageArticle
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/messages/"+url.PathEscape(messageID)+"/article")+qs, "", nil, &out)
	return out, err
}

// --- Contacts, labels, friend requests ---

func (t *HTTPTransport) ListContacts(ctx context.Context, query string, limit int32, cursor string) (NativePage[NativeContact], error) {
	var out NativePage[NativeContact]
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/contacts")+buildQuery("query", query, "limit", intStr(limit), "cursor", cursor), "", nil, &out)
	return out, err
}

func (t *HTTPTransport) SearchContacts(ctx context.Context, req ContactSearchRequest) (NativePage[NativeContact], error) {
	var out NativePage[NativeContact]
	_, err := t.doJSON(ctx, http.MethodPost, t.accountPath("/search/contacts"), "", req, &out)
	return out, err
}

func (t *HTTPTransport) GetContact(ctx context.Context, contactID string) (NativeContact, error) {
	if err := validatePathSegment("contact_id", contactID); err != nil {
		return NativeContact{}, err
	}
	var out NativeContact
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/contacts/"+url.PathEscape(contactID)), "", nil, &out)
	return out, err
}

func (t *HTTPTransport) UpdateContact(ctx context.Context, contactID string, patch ContactPatchRequest) (NativeContact, error) {
	if err := validatePathSegment("contact_id", contactID); err != nil {
		return NativeContact{}, err
	}
	var out NativeContact
	err := t.doAsyncJSON(ctx, http.MethodPatch, t.accountPath("/contacts/"+url.PathEscape(contactID)), "", patch, &out)
	return out, err
}

func (t *HTTPTransport) DeleteContact(ctx context.Context, contactID string) error {
	if err := validatePathSegment("contact_id", contactID); err != nil {
		return err
	}
	return t.doAsyncJSON(ctx, http.MethodDelete, t.accountPath("/contacts/"+url.PathEscape(contactID)), "", nil, nil)
}

func (t *HTTPTransport) ListContactLabels(ctx context.Context) (NativeContactLabelList, error) {
	var out NativeContactLabelList
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/contact-labels"), "", nil, &out)
	return out, err
}

func (t *HTTPTransport) CreateContactLabel(_ context.Context, _ string) (NativeContactLabel, error) {
	return NativeContactLabel{}, domain.WrapError(domain.ErrUnsupportedCapability, "agent-wechat daemon transport does not support creating contact labels; use native transport mode")
}

func (t *HTTPTransport) DeleteContactLabel(_ context.Context, _ int64) error {
	return domain.WrapError(domain.ErrUnsupportedCapability, "agent-wechat daemon transport does not support deleting contact labels; use native transport mode")
}

func (t *HTTPTransport) ListContactRequests(ctx context.Context, direction string, actionableOnly bool, query string, limit int32, cursor string) (NativePage[NativeContactRequest], error) {
	var out NativePage[NativeContactRequest]
	qs := buildQuery("direction", direction, "actionableOnly", boolStr(actionableOnly), "query", query, "limit", intStr(limit), "cursor", cursor)
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/contact-requests")+qs, "", nil, &out)
	return out, err
}

func (t *HTTPTransport) CreateContactRequest(ctx context.Context, idempotencyKey string, req CreateContactRequestInput) (NativeContactRequest, error) {
	var out NativeContactRequest
	err := t.doAsyncJSON(ctx, http.MethodPost, t.accountPath("/contact-requests"), ensureIdem(idempotencyKey, "creq"), req, &out)
	return out, err
}

func (t *HTTPTransport) AcceptContactRequest(ctx context.Context, idempotencyKey, requestID string, req ContactRequestVersionInput) (NativeContact, error) {
	if err := validatePathSegment("request_id", requestID); err != nil {
		return NativeContact{}, err
	}
	var body any
	if req.ExpectedVersion != "" {
		body = req
	}
	var out NativeContact
	err := t.doAsyncJSON(ctx, http.MethodPost, t.accountPath("/contact-requests/"+url.PathEscape(requestID)+"/accept"), ensureIdem(idempotencyKey, "cacc"), body, &out)
	return out, err
}

func (t *HTTPTransport) RejectContactRequest(ctx context.Context, requestID string, req ContactRequestVersionInput) error {
	if err := validatePathSegment("request_id", requestID); err != nil {
		return err
	}
	var body any
	if req.ExpectedVersion != "" {
		body = req
	}
	return t.doAsyncJSON(ctx, http.MethodDelete, t.accountPath("/contact-requests/"+url.PathEscape(requestID)), "", body, nil)
}

// --- Groups ---

func (t *HTTPTransport) GetGroup(ctx context.Context, groupID string) (NativeGroup, error) {
	if err := validatePathSegment("group_id", groupID); err != nil {
		return NativeGroup{}, err
	}
	var out NativeGroup
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/groups/"+url.PathEscape(groupID)), "", nil, &out)
	return out, err
}

func (t *HTTPTransport) ListGroupMembers(ctx context.Context, groupID string, limit int32, cursor string) (NativePage[NativeGroupMember], error) {
	if err := validatePathSegment("group_id", groupID); err != nil {
		return NativePage[NativeGroupMember]{}, err
	}
	var out NativePage[NativeGroupMember]
	u := t.accountPath("/groups/"+url.PathEscape(groupID)+"/members") + buildQuery("limit", intStr(limit), "cursor", cursor)
	_, err := t.doJSON(ctx, http.MethodGet, u, "", nil, &out)
	return out, err
}

func (t *HTTPTransport) CreateGroup(ctx context.Context, idempotencyKey string, req CreateGroupRequest) (NativeGroup, error) {
	var out NativeGroup
	err := t.doAsyncJSON(ctx, http.MethodPost, t.accountPath("/groups"), ensureIdem(idempotencyKey, "grp"), req, &out)
	return out, err
}

func (t *HTTPTransport) UpdateGroup(ctx context.Context, groupID string, req UpdateGroupRequest) (NativeGroup, error) {
	if err := validatePathSegment("group_id", groupID); err != nil {
		return NativeGroup{}, err
	}
	var out NativeGroup
	err := t.doAsyncJSON(ctx, http.MethodPatch, t.accountPath("/groups/"+url.PathEscape(groupID)), "", req, &out)
	return out, err
}

func (t *HTTPTransport) AddGroupMembers(ctx context.Context, idempotencyKey, groupID string, req GroupMembersRequest) ([]string, []string, error) {
	if err := validatePathSegment("group_id", groupID); err != nil {
		return nil, nil, err
	}
	var res struct {
		SucceededIDs []string `json:"succeededIds"`
		FailedIDs    []string `json:"failedIds"`
	}
	if err := t.doAsyncJSON(ctx, http.MethodPost, t.accountPath("/groups/"+url.PathEscape(groupID)+"/members"), ensureIdem(idempotencyKey, "gadd"), req, &res); err != nil {
		return nil, nil, err
	}
	if len(res.SucceededIDs) == 0 && len(res.FailedIDs) == 0 {
		return req.Members, nil, nil
	}
	return res.SucceededIDs, res.FailedIDs, nil
}

func (t *HTTPTransport) RemoveGroupMembers(ctx context.Context, idempotencyKey, groupID string, req GroupMembersRequest) ([]string, []string, error) {
	if err := validatePathSegment("group_id", groupID); err != nil {
		return nil, nil, err
	}
	var res struct {
		SucceededIDs []string `json:"succeededIds"`
		FailedIDs    []string `json:"failedIds"`
	}
	if err := t.doAsyncJSON(ctx, http.MethodDelete, t.accountPath("/groups/"+url.PathEscape(groupID)+"/members"), ensureIdem(idempotencyKey, "grem"), req, &res); err != nil {
		return nil, nil, err
	}
	if len(res.SucceededIDs) == 0 && len(res.FailedIDs) == 0 {
		return req.Members, nil, nil
	}
	return res.SucceededIDs, res.FailedIDs, nil
}

func (t *HTTPTransport) SetGroupAnnouncement(ctx context.Context, idempotencyKey, groupID string, req GroupAnnouncementRequest) (NativeGroup, error) {
	if err := validatePathSegment("group_id", groupID); err != nil {
		return NativeGroup{}, err
	}
	var out NativeGroup
	err := t.doAsyncJSON(ctx, http.MethodPut, t.accountPath("/groups/"+url.PathEscape(groupID)+"/announcement"), ensureIdem(idempotencyKey, "gann"), req, &out)
	return out, err
}

func (t *HTTPTransport) SetGroupMyName(ctx context.Context, groupID string, req GroupMyNameRequest) (NativeGroup, error) {
	if err := validatePathSegment("group_id", groupID); err != nil {
		return NativeGroup{}, err
	}
	var out NativeGroup
	err := t.doAsyncJSON(ctx, http.MethodPut, t.accountPath("/groups/"+url.PathEscape(groupID)+"/my-name"), "", req, &out)
	return out, err
}

func (t *HTTPTransport) SetGroupJoinApproval(ctx context.Context, groupID string, req GroupJoinApprovalRequest) (NativeGroup, error) {
	if err := validatePathSegment("group_id", groupID); err != nil {
		return NativeGroup{}, err
	}
	var out NativeGroup
	_, err := t.doJSON(ctx, http.MethodPut, t.accountPath("/groups/"+url.PathEscape(groupID)+"/join-approval"), "", req, &out)
	return out, err
}

func (t *HTTPTransport) SetGroupAdmin(ctx context.Context, groupID, memberID string, admin bool) error {
	if err := validatePathSegment("group_id", groupID); err != nil {
		return err
	}
	if err := validatePathSegment("member_id", memberID); err != nil {
		return err
	}
	method := http.MethodDelete
	if admin {
		method = http.MethodPut
	}
	_, err := t.doJSON(ctx, method, t.accountPath("/groups/"+url.PathEscape(groupID)+"/administrators/"+url.PathEscape(memberID)), "", nil, nil)
	return err
}

func (t *HTTPTransport) LeaveGroup(ctx context.Context, idempotencyKey, groupID string) error {
	if err := validatePathSegment("group_id", groupID); err != nil {
		return err
	}
	return t.doAsyncJSON(ctx, http.MethodPost, t.accountPath("/groups/"+url.PathEscape(groupID)+"/leave"), ensureIdem(idempotencyKey, "gleave"), nil, nil)
}

func (t *HTTPTransport) PinGroupMessage(ctx context.Context, groupID, messageID string, pinned bool) (bool, error) {
	if err := validatePathSegment("group_id", groupID); err != nil {
		return false, err
	}
	if pinned {
		_, err := t.doJSON(ctx, http.MethodPost, t.accountPath("/groups/"+url.PathEscape(groupID)+"/pins"), "", GroupPinRequest{MessageID: messageID}, nil)
		return err == nil, err
	}
	if err := validatePathSegment("message_id", messageID); err != nil {
		return false, err
	}
	_, err := t.doJSON(ctx, http.MethodDelete, t.accountPath("/groups/"+url.PathEscape(groupID)+"/pins/"+url.PathEscape(messageID)), "", nil, nil)
	return false, err
}

func (t *HTTPTransport) GetGroupQRCode(ctx context.Context, groupID string) (GroupQRCodeResult, error) {
	if err := validatePathSegment("group_id", groupID); err != nil {
		return GroupQRCodeResult{}, err
	}
	data, _, err := t.doBytes(ctx, http.MethodGet, t.accountPath("/groups/"+url.PathEscape(groupID)+"/qr-code"), "image/png")
	if err != nil {
		return GroupQRCodeResult{}, err
	}
	res := GroupQRCodeResult{Image: data}
	if len(data) > 0 {
		if decoded, decErr := qrdecode.Decode(data); decErr == nil && decoded != "" {
			res.URL = decoded
		}
	}
	return res, nil
}

// --- Moments ---

func (t *HTTPTransport) ListMoments(ctx context.Context, authorID, query string, pinnedOnly bool, limit int32, cursor string) (NativePage[Moment], error) {
	var out NativePage[Moment]
	qs := buildQuery("authorId", authorID, "query", query, "pinnedOnly", boolStr(pinnedOnly), "limit", intStr(limit), "cursor", cursor)
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/moments")+qs, "", nil, &out)
	return out, err
}

func (t *HTTPTransport) GetMoment(ctx context.Context, momentID string, refresh bool) (Moment, error) {
	if err := validatePathSegment("moment_id", momentID); err != nil {
		return Moment{}, err
	}
	var out Moment
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/moments/"+url.PathEscape(momentID))+buildQuery("refresh", boolStr(refresh)), "", nil, &out)
	return out, err
}

func (t *HTTPTransport) PostMoment(ctx context.Context, idempotencyKey string, req MomentPostRequest) (Moment, error) {
	var raw json.RawMessage
	status, err := t.doJSON(ctx, http.MethodPost, t.accountPath("/moments"), ensureIdem(idempotencyKey, "moment"), req, &raw)
	if err != nil {
		return Moment{}, err
	}
	if status == http.StatusAccepted {
		var job MomentPostJob
		if err := json.Unmarshal(raw, &job); err == nil && job.State != "" && job.ID != "" {
			state := strings.ToLower(job.State)
			if state == "needs_review" {
				return Moment{}, needsReviewError("moment_post", job.ID, job.Result.Code, job.Result.RemoteOutcome)
			}
			if state == "succeeded" {
				if job.Result.MomentID != "" {
					if m, err := t.GetMoment(ctx, job.Result.MomentID, false); err == nil {
						return m, nil
					}
					return Moment{ID: job.Result.MomentID, Text: req.Content.Text, Title: req.Content.Title, URL: req.Content.URL}, nil
				}
			}
			done, err := t.waitOperation(ctx, NativeOperation{ID: job.ID, Kind: "moment_post", State: job.State, Code: job.Result.Code})
			if err != nil {
				return Moment{}, err
			}
			var doneRes MomentPostResult
			if len(done.Result) > 0 && json.Unmarshal(done.Result, &doneRes) == nil && doneRes.MomentID != "" {
				return Moment{ID: doneRes.MomentID, Text: req.Content.Text, Title: req.Content.Title, URL: req.Content.URL}, nil
			}
			return Moment{ID: job.ID, Text: req.Content.Text, Title: req.Content.Title, URL: req.Content.URL}, nil
		}
	}
	var out Moment
	if err := json.Unmarshal(raw, &out); err != nil {
		return Moment{}, domain.WrapError(domain.ErrUpstreamTemporary, "decode moment response: "+err.Error())
	}
	return out, nil
}

func (t *HTTPTransport) UpdateMoment(ctx context.Context, momentID string, req MomentUpdate) (Moment, error) {
	if err := validatePathSegment("moment_id", momentID); err != nil {
		return Moment{}, err
	}
	var out Moment
	_, err := t.doJSON(ctx, http.MethodPatch, t.accountPath("/moments/"+url.PathEscape(momentID)), "", req, &out)
	return out, err
}

func (t *HTTPTransport) DeleteMoment(ctx context.Context, momentID string) error {
	if err := validatePathSegment("moment_id", momentID); err != nil {
		return err
	}
	_, err := t.doJSON(ctx, http.MethodDelete, t.accountPath("/moments/"+url.PathEscape(momentID)), "", nil, nil)
	return err
}

func (t *HTTPTransport) SetMomentLike(ctx context.Context, momentID string, liked bool) (bool, error) {
	if err := validatePathSegment("moment_id", momentID); err != nil {
		return false, err
	}
	method := http.MethodDelete
	if liked {
		method = http.MethodPut
	}
	_, err := t.doJSON(ctx, method, t.accountPath("/moments/"+url.PathEscape(momentID)+"/like"), "", nil, nil)
	return liked && err == nil, err
}

func (t *HTTPTransport) AddMomentComment(ctx context.Context, idempotencyKey, momentID string, req MomentCommentBody) (MomentComment, error) {
	if err := validatePathSegment("moment_id", momentID); err != nil {
		return MomentComment{}, err
	}
	var out MomentComment
	if err := t.doAsyncJSON(ctx, http.MethodPost, t.accountPath("/moments/"+url.PathEscape(momentID)+"/comments"), ensureIdem(idempotencyKey, "mcmt"), req, &out); err != nil {
		return MomentComment{}, err
	}
	if out.MomentID == "" {
		out.MomentID = momentID
	}
	if out.Text == "" {
		out.Text = req.Text
	}
	return out, nil
}

func (t *HTTPTransport) DeleteMomentComment(ctx context.Context, momentID, commentID string) error {
	if err := validatePathSegment("moment_id", momentID); err != nil {
		return err
	}
	if err := validatePathSegment("comment_id", commentID); err != nil {
		return err
	}
	_, err := t.doJSON(ctx, http.MethodDelete, t.accountPath("/moments/"+url.PathEscape(momentID)+"/comments/"+url.PathEscape(commentID)), "", nil, nil)
	return err
}

func (t *HTTPTransport) GetMomentArticle(ctx context.Context, momentID string, itemIndex int32) (MessageArticle, error) {
	if err := validatePathSegment("moment_id", momentID); err != nil {
		return MessageArticle{}, err
	}
	qs := ""
	if itemIndex > 0 {
		qs = buildQuery("item", intStr(itemIndex))
	}
	var out MessageArticle
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/moments/"+url.PathEscape(momentID)+"/article")+qs, "", nil, &out)
	return out, err
}

// --- Official accounts ---

func (t *HTTPTransport) ListOfficialAccounts(ctx context.Context, kind string, starredOnly bool, limit int32, cursor string) (NativePage[OfficialAccount], error) {
	var out NativePage[OfficialAccount]
	qs := buildQuery("kind", kind, "starredOnly", boolStr(starredOnly), "limit", intStr(limit), "cursor", cursor)
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/official-accounts")+qs, "", nil, &out)
	return out, err
}

func (t *HTTPTransport) ListOfficialAccountFeed(ctx context.Context, query string, limit int32, cursor string) (NativePage[OfficialAccountFeedItem], error) {
	var out NativePage[OfficialAccountFeedItem]
	qs := buildQuery("query", query, "limit", intStr(limit), "cursor", cursor)
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/official-accounts/feed")+qs, "", nil, &out)
	return out, err
}

func (t *HTTPTransport) SearchOfficialAccounts(ctx context.Context, req OfficialAccountSearchRequest) (NativePage[OfficialAccount], error) {
	var out NativePage[OfficialAccount]
	_, err := t.doJSON(ctx, http.MethodPost, t.accountPath("/official-accounts/search"), "", req, &out)
	return out, err
}

func (t *HTTPTransport) FollowOfficialAccount(ctx context.Context, idempotencyKey string, req FollowOfficialAccountRequest) (OfficialAccount, error) {
	var out OfficialAccount
	err := t.doAsyncJSON(ctx, http.MethodPost, t.accountPath("/official-accounts"), ensureIdem(idempotencyKey, "oa"), req, &out)
	return out, err
}

func (t *HTTPTransport) UnfollowOfficialAccount(ctx context.Context, id string) error {
	if err := validatePathSegment("official_account_id", id); err != nil {
		return err
	}
	return t.doAsyncJSON(ctx, http.MethodDelete, t.accountPath("/official-accounts/"+url.PathEscape(id)), "", nil, nil)
}

func (t *HTTPTransport) SetOfficialAccountStar(ctx context.Context, id string, req OfficialAccountStarRequest) (OfficialAccount, error) {
	if err := validatePathSegment("official_account_id", id); err != nil {
		return OfficialAccount{}, err
	}
	var out OfficialAccount
	err := t.doAsyncJSON(ctx, http.MethodPut, t.accountPath("/official-accounts/"+url.PathEscape(id)+"/star"), "", req, &out)
	return out, err
}

func (t *HTTPTransport) ClickOfficialAccountMenu(ctx context.Context, idempotencyKey, id string, req OfficialAccountMenuClickRequest) error {
	if err := validatePathSegment("official_account_id", id); err != nil {
		return err
	}
	return t.doAsyncJSON(ctx, http.MethodPost, t.accountPath("/official-accounts/"+url.PathEscape(id)+"/menu-clicks"), ensureIdem(idempotencyKey, "oamenu"), req, nil)
}

// --- Favorites ---

func (t *HTTPTransport) ListFavorites(ctx context.Context, kind, tag string, starredOnly bool, query string, limit int32, cursor string) (NativePage[Favorite], error) {
	var out NativePage[Favorite]
	qs := buildQuery("kind", kind, "tag", tag, "starredOnly", boolStr(starredOnly), "query", query, "limit", intStr(limit), "cursor", cursor)
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/favorites")+qs, "", nil, &out)
	return out, err
}

func (t *HTTPTransport) GetFavorite(ctx context.Context, id string) (Favorite, error) {
	if err := validatePathSegment("favorite_id", id); err != nil {
		return Favorite{}, err
	}
	var out Favorite
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/favorites/"+url.PathEscape(id)), "", nil, &out)
	return out, err
}

func (t *HTTPTransport) GetFavoriteArticle(ctx context.Context, id string, itemIndex int32) (MessageArticle, error) {
	if err := validatePathSegment("favorite_id", id); err != nil {
		return MessageArticle{}, err
	}
	qs := ""
	if itemIndex > 0 {
		qs = buildQuery("item", intStr(itemIndex))
	}
	var out MessageArticle
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/favorites/"+url.PathEscape(id)+"/article")+qs, "", nil, &out)
	return out, err
}

func (t *HTTPTransport) CreateFavorite(ctx context.Context, idempotencyKey string, req FavoriteCreateRequest) (Favorite, error) {
	var raw json.RawMessage
	if _, err := t.doJSON(ctx, http.MethodPost, t.accountPath("/favorites"), ensureIdem(idempotencyKey, "fav"), req, &raw); err != nil {
		return Favorite{}, err
	}
	var add FavoriteAdd
	if json.Unmarshal(raw, &add) == nil && (add.Favorite != nil || add.Outcome != "") {
		if add.Favorite != nil {
			return *add.Favorite, nil
		}
		if add.ID != nil {
			return Favorite{ID: *add.ID}, nil
		}
		return Favorite{}, nil
	}
	var out Favorite
	if err := json.Unmarshal(raw, &out); err != nil {
		return Favorite{}, domain.WrapError(domain.ErrUpstreamTemporary, "decode favorite response: "+err.Error())
	}
	return out, nil
}

func (t *HTTPTransport) PatchFavorite(ctx context.Context, id string, req FavoritePatchRequest) (Favorite, error) {
	if err := validatePathSegment("favorite_id", id); err != nil {
		return Favorite{}, err
	}
	var out Favorite
	_, err := t.doJSON(ctx, http.MethodPatch, t.accountPath("/favorites/"+url.PathEscape(id)), "", req, &out)
	return out, err
}

func (t *HTTPTransport) SetFavoriteNote(ctx context.Context, id string, req FavoriteNoteRequest) (FavoriteNoteChange, error) {
	if err := validatePathSegment("favorite_id", id); err != nil {
		return FavoriteNoteChange{}, err
	}
	var out FavoriteNoteChange
	_, err := t.doJSON(ctx, http.MethodPut, t.accountPath("/favorites/"+url.PathEscape(id)+"/note"), "", req, &out)
	return out, err
}

func (t *HTTPTransport) DeleteFavorite(ctx context.Context, id string) error {
	if err := validatePathSegment("favorite_id", id); err != nil {
		return err
	}
	_, err := t.doJSON(ctx, http.MethodDelete, t.accountPath("/favorites/"+url.PathEscape(id)), "", nil, nil)
	return err
}

func (t *HTTPTransport) ListFavoriteTags(ctx context.Context) ([]FavoriteTag, error) {
	var out struct {
		Tags  []FavoriteTag `json:"tags"`
		Items []FavoriteTag `json:"items"`
	}
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/favorite-tags"), "", nil, &out)
	if len(out.Tags) > 0 {
		return out.Tags, err
	}
	return out.Items, err
}

// --- Media & uploads ---

func (t *HTTPTransport) UploadMedia(ctx context.Context, filename, mimeType string, data []byte) (OwnedMediaSource, error) {
	if filename == "" {
		filename = "upload.bin"
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename=%q`, filename))
	h.Set("Content-Type", mimeType)
	part, err := mw.CreatePart(h)
	if err != nil {
		return OwnedMediaSource{}, domain.WrapError(domain.ErrInvalidArgument, "create multipart upload: "+err.Error())
	}
	if _, err := part.Write(data); err != nil {
		return OwnedMediaSource{}, domain.WrapError(domain.ErrInvalidArgument, "write multipart upload: "+err.Error())
	}
	if err := mw.Close(); err != nil {
		return OwnedMediaSource{}, domain.WrapError(domain.ErrInvalidArgument, "close multipart upload: "+err.Error())
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.accountPath("/uploads"), &body)
	if err != nil {
		return OwnedMediaSource{}, mapAgentWeChatError(err)
	}
	t.applyHeaders(req, "")
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json")

	resp, err := t.httpClient.Do(req)
	if err != nil {
		return OwnedMediaSource{}, mapAgentWeChatError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		errBytes, _ := readBoundedBody(resp.Body, maxErrorBodyBytes)
		return OwnedMediaSource{}, mapAgentWeChatError(parseAPIError(resp.StatusCode, resp.Header, errBytes))
	}
	respBytes, err := readBoundedBody(resp.Body, 4*1024*1024)
	if err != nil {
		return OwnedMediaSource{}, err
	}
	var out OwnedMediaSource
	if err := json.Unmarshal(respBytes, &out); err != nil {
		return OwnedMediaSource{}, domain.WrapError(domain.ErrUpstreamTemporary, "decode upload response: "+err.Error())
	}
	return out, nil
}

func (t *HTTPTransport) DownloadMedia(ctx context.Context, mediaID string) (io.ReadCloser, string, string, int64, error) {
	if err := validatePathSegment("media_id", mediaID); err != nil {
		return nil, "", "", 0, err
	}
	return t.doStreamDownload(ctx, t.accountPath("/media/"+url.PathEscape(mediaID)+"/content"))
}

func (t *HTTPTransport) CreateDownload(ctx context.Context, req DownloadRequest) (MediaJob, error) {
	var job MediaJob
	_, err := t.doJSON(ctx, http.MethodPost, t.accountPath("/downloads"), "", req, &job)
	if err != nil {
		return MediaJob{}, err
	}
	if strings.ToLower(job.State) == "needs_review" {
		return job, needsReviewError("download", job.ID, job.Code, job.Reason)
	}
	if job.ID == "" || strings.ToLower(job.State) == "succeeded" || job.State == "" {
		return job, nil
	}
	pollCtx, cancel := context.WithTimeout(ctx, t.maxPollWait)
	defer cancel()
	ticker := time.NewTicker(t.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-pollCtx.Done():
			return job, mapAgentWeChatError(pollCtx.Err())
		case <-ticker.C:
			var cur MediaJob
			if _, err := t.doJSON(pollCtx, http.MethodGet, t.accountPath("/downloads/"+url.PathEscape(job.ID)), "", nil, &cur); err != nil {
				return job, err
			}
			job = cur
			switch strings.ToLower(job.State) {
			case "succeeded":
				return job, nil
			case "needs_review":
				return job, needsReviewError("download", job.ID, job.Code, job.Reason)
			case "failed", "expired":
				return job, mapAgentWeChatError(&APIError{StatusCode: http.StatusBadGateway, Code: job.Code, Reason: job.Reason})
			}
		}
	}
}

func (t *HTTPTransport) GetDownloadContent(ctx context.Context, jobID string) (io.ReadCloser, string, string, int64, error) {
	if err := validatePathSegment("job_id", jobID); err != nil {
		return nil, "", "", 0, err
	}
	return t.doStreamDownload(ctx, t.accountPath("/downloads/"+url.PathEscape(jobID)+"/content"))
}

// --- Payments ---

func (t *HTTPTransport) ListTransfers(ctx context.Context, direction string, limit int32, cursor string) (NativePage[NativeTransfer], error) {
	var out NativePage[NativeTransfer]
	qs := buildQuery("direction", direction, "limit", intStr(limit), "cursor", cursor)
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/transfers")+qs, "", nil, &out)
	return out, err
}

func (t *HTTPTransport) AcceptTransfer(ctx context.Context, idempotencyKey, messageID string) (TransferActionResult, error) {
	if err := validatePathSegment("message_id", messageID); err != nil {
		return TransferActionResult{}, err
	}
	var out TransferActionResult
	_, err := t.doJSON(ctx, http.MethodPost, t.accountPath("/messages/"+url.PathEscape(messageID)+"/transfer/accept"), ensureIdem(idempotencyKey, "xfer-acc"), nil, &out)
	return out, err
}

func (t *HTTPTransport) RefuseTransfer(ctx context.Context, idempotencyKey, messageID string) (TransferActionResult, error) {
	if err := validatePathSegment("message_id", messageID); err != nil {
		return TransferActionResult{}, err
	}
	var out TransferActionResult
	_, err := t.doJSON(ctx, http.MethodPost, t.accountPath("/messages/"+url.PathEscape(messageID)+"/transfer/refuse"), ensureIdem(idempotencyKey, "xfer-ref"), nil, &out)
	return out, err
}

func (t *HTTPTransport) GetRedPacket(ctx context.Context, messageID string) (RedPacketView, error) {
	if err := validatePathSegment("message_id", messageID); err != nil {
		return RedPacketView{}, err
	}
	var out RedPacketView
	_, err := t.doJSON(ctx, http.MethodGet, t.accountPath("/messages/"+url.PathEscape(messageID)+"/red-packet"), "", nil, &out)
	return out, err
}

func (t *HTTPTransport) OpenRedPacket(ctx context.Context, idempotencyKey, messageID string) (RedPacketOpenResult, error) {
	if err := validatePathSegment("message_id", messageID); err != nil {
		return RedPacketOpenResult{}, err
	}
	var out RedPacketOpenResult
	_, err := t.doJSON(ctx, http.MethodPost, t.accountPath("/messages/"+url.PathEscape(messageID)+"/red-packet/open"), ensureIdem(idempotencyKey, "rp-open"), nil, &out)
	return out, err
}
