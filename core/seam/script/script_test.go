package script

import (
	"errors"
	"net/netip"
	"testing"

	"github.com/eslizn/society/core/domain"
)

func TestPermissionsAndAllowedHosts(t *testing.T) {
	perms := []Permission{domain.PluginPermissionReadEvents, domain.PluginPermissionKVStorage}
	if !HasPermission(perms, domain.PluginPermissionReadEvents) {
		t.Fatalf("expected HasPermission true")
	}
	if err := RequirePermission(perms, domain.PluginPermissionSendMessages); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %v", err)
	}

	// HTTP outbound requires non-empty allowed_hosts without global wildcard.
	if err := ValidatePermissions([]Permission{domain.PluginPermissionHTTPOutbound}, nil); !errors.Is(err, domain.ErrPluginValidationFailed) {
		t.Fatalf("expected ErrPluginValidationFailed for empty allowed_hosts, got %v", err)
	}
	if err := ValidatePermissions([]Permission{domain.PluginPermissionHTTPOutbound}, []string{"*"}); !errors.Is(err, domain.ErrPluginValidationFailed) {
		t.Fatalf("expected ErrPluginValidationFailed for wildcard *, got %v", err)
	}
	if err := ValidatePermissions([]Permission{domain.PluginPermissionHTTPOutbound}, []string{"api.telegram.org", "*.example.com"}); err != nil {
		t.Fatalf("expected valid permissions and hosts, got %v", err)
	}

	// Host matching.
	allowed := []string{"api.telegram.org", "*.example.com"}
	if !MatchAllowedHost("api.telegram.org:443", allowed) {
		t.Fatalf("expected exact host match with port")
	}
	if !MatchAllowedHost("sub.example.com", allowed) {
		t.Fatalf("expected wildcard subdomain match")
	}
	if MatchAllowedHost("example.com", allowed) {
		t.Fatalf("wildcard *.example.com must not match apex example.com")
	}
	if MatchAllowedHost("evil.com", allowed) {
		t.Fatalf("unexpected match for evil.com")
	}

	// SSRF IP blocking.
	blocked := []string{"127.0.0.1", "::1", "10.0.0.1", "172.16.1.2", "192.168.1.1", "169.254.169.254", "fe80::1", "fc00::1"}
	for _, s := range blocked {
		if !IsBlockedSSRFIP(netip.MustParseAddr(s)) {
			t.Errorf("expected SSRF block for %s", s)
		}
	}
	if IsBlockedSSRFIP(netip.MustParseAddr("93.184.216.34")) {
		t.Errorf("expected public IP 93.184.216.34 allowed")
	}
}
