// Package mtproto implements the pure-Go gotd/td Personal Telegram MTProto
// adapter: encrypted session storage, interactive QR/phone/2FA login handoff,
// dialog discovery, live update ingestion, and bounded streaming media bridge.
package mtproto

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/gotd/td/session"
	"go.laravel.com/model"
	"rsc.io/qr"

	"app/models"
)

// DBSessionStorage implements gotd's session.Storage backed by an encrypted
// accounts.session_encrypted column in SQLite.
type DBSessionStorage struct {
	accountID int64
	mu        sync.Mutex
}

func NewDBSessionStorage(accountID int64) *DBSessionStorage {
	return &DBSessionStorage{accountID: accountID}
}

func (s *DBSessionStorage) LoadSession(ctx context.Context) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	acc, err := model.Find[models.Account](ctx, s.accountID)
	if err != nil {
		return nil, err
	}
	raw, err := acc.SessionBytes()
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, session.ErrNotFound
	}

	return raw, nil
}

func (s *DBSessionStorage) StoreSession(ctx context.Context, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	acc, err := model.Find[models.Account](ctx, s.accountID)
	if err != nil {
		return err
	}
	acc.SetSessionBytes(data)

	return model.Save(ctx, &acc)
}

// RenderQRSVG encodes content into a self-contained crisp inline SVG QR code
// with a 4-module quiet zone so the browser renders it without extra JS deps.
func RenderQRSVG(content string) (string, error) {
	if strings.TrimSpace(content) == "" {
		return "", errors.New("empty QR content")
	}

	code, err := qr.Encode(content, qr.M)
	if err != nil {
		return "", err
	}

	const quiet = 4
	total := code.Size + quiet*2

	var path strings.Builder
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if code.Black(x, y) {
				fmt.Fprintf(&path, "M%d,%dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}

	return fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges" role="img" aria-label="Telegram QR login code"><rect width="100%%" height="100%%" fill="#ffffff"/><path fill="#111827" d="%s"/></svg>`,
		total, total, path.String(),
	), nil
}

// MaskPhoneHint redacts the middle digits of a phone number for safe display
// in accounts.meta_json without persisting full personal phone numbers.
func MaskPhoneHint(phone string) string {
	cleaned := strings.TrimSpace(phone)
	if cleaned == "" {
		return ""
	}
	var digits []rune
	for _, r := range cleaned {
		if r >= '0' && r <= '9' {
			digits = append(digits, r)
		}
	}
	if len(digits) <= 4 {
		return "••••"
	}
	prefix := ""
	if strings.HasPrefix(cleaned, "+") {
		prefix = "+"
	}
	head := string(digits[:min(2, len(digits)-4)])
	tail := string(digits[len(digits)-4:])

	return prefix + head + "••••" + tail
}
