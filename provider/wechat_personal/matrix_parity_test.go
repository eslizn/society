package wechatpersonal_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/seam/provider"
	wechatpersonal "github.com/eslizn/society/provider/wechat_personal"
)

func splitMarkdownRow(line string) []string {
	s := strings.TrimSpace(line)
	s = strings.TrimPrefix(s, "|")
	s = strings.TrimSuffix(s, "|")
	parts := strings.Split(s, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func stripBackticks(s string) string {
	return strings.Trim(strings.TrimSpace(s), "`")
}

func normalizeHeaderCol(s string) string {
	return strings.ReplaceAll(strings.TrimSpace(s), "<br>", "")
}

func countPorts(drv provider.AccountDriver) int {
	count := 0
	if _, ok := provider.As[provider.AuthPort](drv); ok {
		count++
	}
	if _, ok := provider.As[provider.EntityPort](drv); ok {
		count++
	}
	if _, ok := provider.As[provider.RelationPort](drv); ok {
		count++
	}
	if _, ok := provider.As[provider.RoomPort](drv); ok {
		count++
	}
	if _, ok := provider.As[provider.MessagingPort](drv); ok {
		count++
	}
	if _, ok := provider.As[provider.ContentPort](drv); ok {
		count++
	}
	if _, ok := provider.As[provider.RemoteDraftPort](drv); ok {
		count++
	}
	if _, ok := provider.As[provider.InteractionPort](drv); ok {
		count++
	}
	if _, ok := provider.As[provider.CollectionPort](drv); ok {
		count++
	}
	if _, ok := provider.As[provider.TaxonomyPort](drv); ok {
		count++
	}
	if _, ok := provider.As[provider.MediaPort](drv); ok {
		count++
	}
	if _, ok := provider.As[provider.InsightPort](drv); ok {
		count++
	}
	if _, ok := provider.As[provider.WebhookInboundPort](drv); ok {
		count++
	}
	return count
}

func TestMatrixParity(t *testing.T) {
	readmeBytes, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	docBytes, err := os.ReadFile(filepath.Join("..", "..", "docs", "capability-model.md"))
	if err != nil {
		t.Fatalf("read docs/capability-model.md: %v", err)
	}

	fac := wechatpersonal.NewFactory()
	desc := fac.Descriptor()
	drv, err := fac.NewDriver(context.Background(), provider.AccountConfig{
		AccountID:    "parity-wechat-personal",
		ProviderType: desc.Type,
		Platform:     desc.Platform,
		Config:       map[string]any{"disable_persistence": true, "disable_sync": true},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	portCount := countPorts(drv)

	// 1. README Platforms & Channels table.
	readme := string(readmeBytes)
	foundPlatform := false
	inPlatforms := false
	for _, line := range strings.Split(readme, "\n") {
		tr := strings.TrimSpace(line)
		if strings.HasPrefix(tr, "## Platforms & Channels") {
			inPlatforms = true
			continue
		}
		if inPlatforms && strings.HasPrefix(tr, "## ") {
			break
		}
		if !inPlatforms || !strings.HasPrefix(tr, "|") {
			continue
		}
		cols := splitMarkdownRow(tr)
		if len(cols) < 4 || stripBackticks(cols[1]) != desc.Type {
			continue
		}
		foundPlatform = true
		if got := stripBackticks(cols[2]); got != string(desc.AccessChannel) {
			t.Errorf("README AccessChannel = %q, live = %q", got, desc.AccessChannel)
		}
		if got := stripBackticks(cols[3]); got != string(desc.AccountKind) {
			t.Errorf("README AccountKind = %q, live = %q", got, desc.AccountKind)
		}
	}
	if !foundPlatform {
		t.Fatalf("README Platforms & Channels missing %q", desc.Type)
	}

	// 2. README full capability matrix (84 cells for wechat.personal).
	inDetails := false
	colIdx := -1
	seen := make(map[string]string)
	for _, line := range strings.Split(readme, "\n") {
		tr := strings.TrimSpace(line)
		if strings.Contains(tr, "Expand Full Capability Matrix") {
			inDetails = true
			continue
		}
		if inDetails && strings.HasPrefix(tr, "</details>") {
			break
		}
		if !inDetails || !strings.HasPrefix(tr, "|") {
			continue
		}
		cols := splitMarkdownRow(tr)
		if len(cols) < 2 || strings.HasPrefix(cols[0], "---") {
			continue
		}
		if cols[0] == "Capability" {
			for i, c := range cols {
				if normalizeHeaderCol(c) == "wechat.personal" {
					colIdx = i
					break
				}
			}
			continue
		}
		if colIdx < 0 || colIdx >= len(cols) {
			t.Fatalf("wechat.personal column missing or short row: %q", tr)
		}
		seen[stripBackticks(cols[0])] = cols[colIdx]
	}
	if colIdx < 0 {
		t.Fatalf("README full capability matrix missing wechat.personal column")
	}
	allCaps := capability.AllCaps()
	if len(seen) != len(allCaps) {
		t.Fatalf("expected %d rows in matrix, got %d", len(allCaps), len(seen))
	}
	for _, c := range allCaps {
		want := "—"
		if desc.StaticCaps.Has(c) {
			want = "✓"
		}
		if got := seen[string(c)]; got != want {
			t.Errorf("README matrix[%s][wechat.personal] = %q, want %q", c, got, want)
		}
	}

	// 3. docs/capability-model.md Section 4 table.
	inSection := false
	foundDoc := false
	for _, line := range strings.Split(string(docBytes), "\n") {
		tr := strings.TrimSpace(line)
		if strings.HasPrefix(tr, "## 4. Provider Implementation Details") {
			inSection = true
			continue
		}
		if inSection && strings.HasPrefix(tr, "## ") {
			break
		}
		if !inSection || !strings.HasPrefix(tr, "|") {
			continue
		}
		cols := splitMarkdownRow(tr)
		if len(cols) < 4 || stripBackticks(cols[0]) != desc.Type {
			continue
		}
		foundDoc = true
		docCaps, err := strconv.Atoi(strings.TrimSpace(cols[2]))
		if err != nil {
			t.Fatalf("invalid Static Caps %q: %v", cols[2], err)
		}
		docPorts, err := strconv.Atoi(strings.TrimSpace(cols[3]))
		if err != nil {
			t.Fatalf("invalid Ports %q: %v", cols[3], err)
		}
		if docCaps != desc.StaticCaps.Len() {
			t.Errorf("docs/capability-model.md Static Caps = %d, live = %d", docCaps, desc.StaticCaps.Len())
		}
		if docPorts != portCount {
			t.Errorf("docs/capability-model.md Ports = %d, live = %d", docPorts, portCount)
		}
	}
	if !foundDoc {
		t.Fatalf("docs/capability-model.md Section 4 missing %q", desc.Type)
	}
}
