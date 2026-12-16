// Package modules is the source registry of pluggable bot modules. A module
// is code shipped in the binary; the web UI only configures registered keys.
package modules

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"app/telegram"
)

const (
	FileReplyKey = "file_reply"

	KindDocument = "document"
	KindPhoto    = "photo"
	KindVideo    = "video"
	KindAudio    = "audio"
)

var mediaKinds = []string{KindDocument, KindPhoto, KindVideo, KindAudio}

// MediaKinds returns every attachment kind the file reply module can echo.
func MediaKinds() []string {
	return slices.Clone(mediaKinds)
}

// Definition describes one registered module and its configuration codec.
type Definition struct {
	Key            string
	Label          string
	Description    string
	Icon           string
	SchemaVersion  int
	DefaultConfig  func() ([]byte, error)
	ValidateConfig func(json.RawMessage) error
}

// DefaultConfigJSON returns the module's serialized default configuration.
func (d Definition) DefaultConfigJSON() ([]byte, error) {
	if d.DefaultConfig == nil {
		return []byte("{}"), nil
	}

	return d.DefaultConfig()
}

// Validate checks a raw JSON config payload against the module's schema.
func (d Definition) Validate(raw json.RawMessage) error {
	if d.ValidateConfig == nil {
		return nil
	}

	return d.ValidateConfig(raw)
}

func defaultFileReplyConfigJSON() ([]byte, error) {
	return json.Marshal(DefaultFileReplyConfig())
}

// All returns the module registry. Registration order is display order.
func All() []Definition {
	return []Definition{
		{
			Key:            FileReplyKey,
			Label:          "File reply",
			Description:    "Echo a private-chat attachment back as a Telegram file.",
			Icon:           "paperClip",
			SchemaVersion:  1,
			DefaultConfig:  defaultFileReplyConfigJSON,
			ValidateConfig: ValidateFileReplyConfig,
		},
	}
}

func Lookup(key string) (Definition, bool) {
	for _, definition := range All() {
		if definition.Key == key {
			return definition, true
		}
	}

	return Definition{}, false
}

// FileReplyConfig configures the file reply module.
type FileReplyConfig struct {
	Kinds  []string `json:"kinds"`
	Silent bool     `json:"silent"`
}

func DefaultFileReplyConfig() FileReplyConfig {
	return FileReplyConfig{Kinds: MediaKinds()}
}

func (c FileReplyConfig) Allows(kind string) bool {
	return slices.Contains(c.Kinds, kind)
}

// DecodeFileReplyConfig falls back to defaults for empty or unreadable
// stored config so a corrupt row cannot widen or break delivery.
func DecodeFileReplyConfig(raw string) FileReplyConfig {
	if strings.TrimSpace(raw) == "" {
		return DefaultFileReplyConfig()
	}

	var config FileReplyConfig
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		return DefaultFileReplyConfig()
	}
	if config.Kinds == nil {
		config.Kinds = MediaKinds()
	}

	return config
}

// ValidateFileReplyConfig rejects unknown fields and kinds outside the
// supported set.
func ValidateFileReplyConfig(raw json.RawMessage) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()

	var config FileReplyConfig
	if err := decoder.Decode(&config); err != nil {
		return fmt.Errorf("invalid file reply configuration: %w", err)
	}
	for _, kind := range config.Kinds {
		if !slices.Contains(mediaKinds, kind) {
			return fmt.Errorf("invalid file reply configuration: unsupported media kind %q", kind)
		}
	}

	return nil
}

// AttachmentFromMessage extracts the single supported attachment from a
// message, returning its kind and the file_id scoped to the receiving bot.
func AttachmentFromMessage(message telegram.Message) (kind, fileID string, ok bool) {
	if message.Document != nil && message.Document.FileID != "" {
		return KindDocument, message.Document.FileID, true
	}
	if len(message.Photo) > 0 {
		largest := message.Photo[len(message.Photo)-1]
		if largest.FileID != "" {
			return KindPhoto, largest.FileID, true
		}
	}
	if message.Video != nil && message.Video.FileID != "" {
		return KindVideo, message.Video.FileID, true
	}
	if message.Audio != nil && message.Audio.FileID != "" {
		return KindAudio, message.Audio.FileID, true
	}

	return "", "", false
}
