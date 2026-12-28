package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/seam/storage"
)

type failingAccountStore struct{ storage.Store }

func (failingAccountStore) GetAccount(context.Context, string) (domain.Account, error) {
	return domain.Account{}, errors.New("PRIVATE SQL")
}

func TestStoreErrorBoundary(t *testing.T) {
	now := time.Now()
	eng, _, _ := newTestEngine(t, &now)
	defer eng.Shutdown(context.Background())
	eng.store = failingAccountStore{eng.store}
	_, err := eng.GetAccount(context.Background(), "a")
	if !errors.Is(err, domain.ErrUpstreamTemporary) || strings.Contains(err.Error(), "PRIVATE") {
		t.Fatal(err)
	}
}

func TestFinalHookRequestValidation(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	e, _, f := newTestEngine(t, &now)
	defer e.Shutdown(ctx)
	if _, err := e.CreateAccount(ctx, CreateAccountRequest{AccountID: "a", ProviderID: f.desc.Type, WriteEnabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.StartAccount(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	event.OnWaterfall(e.EventBus(), nil, TopicHookOutboundSendMessage, func(_ context.Context, h OutboundSendMessageHook) (OutboundSendMessageHook, error) {
		h.Request.Media = []domain.MediaRef{{}}
		return h, nil
	})
	event.OnWaterfall(e.EventBus(), nil, TopicHookOutboundPublish, func(_ context.Context, h OutboundPublishHook) (OutboundPublishHook, error) {
		h.Request.Kind = domain.ContentKindVideo
		return h, nil
	})
	event.OnWaterfall(e.EventBus(), nil, TopicHookOutboundReplyComment, func(_ context.Context, h OutboundReplyCommentHook) (OutboundReplyCommentHook, error) {
		h.Request.Extras = domain.Extras{"bad": true}
		return h, nil
	})
	if _, err := e.SendMessage(ctx, "a", provider.SendMessageRequest{}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatal(err)
	}
	if _, err := e.ReplyMessage(ctx, "a", provider.ReplyMessageRequest{}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatal(err)
	}
	if _, err := e.PublishContent(ctx, "a", provider.PublishContentRequest{Kind: domain.ContentKindPost}); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatal(err)
	}
	if _, err := e.ReplyComment(ctx, "a", provider.ReplyCommentRequest{}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatal(err)
	}
	d := f.lastDriver
	if d.pubCalls.Load()+d.replyCalls.Load()+d.sendCalls.Load() != 0 {
		t.Fatal("invalid request reached driver")
	}
}
