package wechatpersonal_test

import (
	"context"
	"testing"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/seam/provider"
	wechatpersonal "github.com/eslizn/society/provider/wechat_personal"
)

func TestDescriptorPureNative(t *testing.T) {
	f := wechatpersonal.NewFactory()
	desc := f.Descriptor()
	if desc.Type != "wechat.personal" || desc.Platform != "wechat" {
		t.Fatalf("unexpected identity: %+v", desc)
	}
	if desc.AccessChannel != provider.AccessChannelPrivate || desc.AccountKind != provider.AccountKindPersonal {
		t.Fatalf("unexpected channel/kind: %s/%s", desc.AccessChannel, desc.AccountKind)
	}
	if !desc.StaticCaps.Has(capability.RuntimeNativeProtocol) || desc.StaticCaps.Len() != 27 {
		t.Fatalf("expected 27 native caps, got %d (%v)", desc.StaticCaps.Len(), desc.StaticCaps.Slice())
	}
	// Default factory config constructs a native driver without any daemon_url.
	drv, err := f.NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "wx-default",
		Config:    map[string]any{"disable_persistence": true, "disable_sync": true},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver failed: %v", err)
	}
	if drv.ResolveCapabilities(context.Background()).ActiveCaps.Len() != 0 {
		t.Fatalf("stopped driver must have 0 active caps")
	}
}
