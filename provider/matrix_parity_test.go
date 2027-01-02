package provider_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	dianpingpersonal "github.com/eslizn/society/provider/dianping_personal"
	doubanpersonal "github.com/eslizn/society/provider/douban_personal"
	douyinopen "github.com/eslizn/society/provider/douyin_open"
	douyinpersonal "github.com/eslizn/society/provider/douyin_personal"
	"github.com/eslizn/society/provider/mock"
	telegrambot "github.com/eslizn/society/provider/telegram_bot"
	telegrammtproto "github.com/eslizn/society/provider/telegram_mtproto"
	tiktokapi "github.com/eslizn/society/provider/tiktok_api"
	wechatoa "github.com/eslizn/society/provider/wechat_oa"
	weibopersonal "github.com/eslizn/society/provider/weibo_personal"
	xapi "github.com/eslizn/society/provider/x_api"
	xweb "github.com/eslizn/society/provider/x_web"
	xiaohongshupersonal "github.com/eslizn/society/provider/xiaohongshu_personal"
	xueqiupersonal "github.com/eslizn/society/provider/xueqiu_personal"
)

type providerSpec struct {
	factory   provider.ProviderFactory
	readmeCol string
	driverCfg map[string]any
	hasGuest  bool
}

func allProviderSpecs() []providerSpec {
	return []providerSpec{
		{factory: wechatoa.NewFactory(), readmeCol: "wechat.oa"},
		{
			factory:   telegrammtproto.NewFactory(),
			readmeCol: "telegram.mtproto",
			driverCfg: map[string]any{"bridge_url": "https://bridge.invalid"},
		},
		{factory: telegrambot.NewFactory(), readmeCol: "telegram.bot"},
		{factory: douyinpersonal.NewFactory(), readmeCol: "douyin.personal"},
		{factory: douyinopen.NewFactory(), readmeCol: "douyin.open"},
		{
			factory:   xiaohongshupersonal.NewFactory(),
			readmeCol: "xhs.personal",
			driverCfg: map[string]any{"data_gateway_url": "https://gateway.invalid"},
			hasGuest:  true,
		},
		{
			factory:   xueqiupersonal.NewFactory(),
			readmeCol: "xueqiu.personal",
			driverCfg: map[string]any{"allow_anonymous_fallback": true},
			hasGuest:  true,
		},
		{
			factory:   dianpingpersonal.NewFactory(),
			readmeCol: "dianping.personal",
			driverCfg: map[string]any{"data_gateway_url": "https://gateway.invalid", "member_id": "1"},
			hasGuest:  true,
		},
		{factory: weibopersonal.NewFactory(), readmeCol: "weibo.personal"},
		{
			factory:   doubanpersonal.NewFactory(),
			readmeCol: "douban.personal",
			driverCfg: map[string]any{"allow_anonymous_fallback": true},
			hasGuest:  true,
		},
		{factory: xapi.NewFactory(), readmeCol: "x.api_v2"},
		{
			factory:   xweb.NewFactory(),
			readmeCol: "x.web",
			driverCfg: map[string]any{"allow_guest_fallback": true},
			hasGuest:  true,
		},
		{factory: tiktokapi.NewFactory(), readmeCol: "tiktok.api"},
		{factory: mock.NewFactory(), readmeCol: "mock.memory"},
	}
}

func countImplementedPorts(drv provider.AccountDriver) int {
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

type platformRow struct {
	channel     string
	accountKind string
}

type capabilityDocRow struct {
	staticCaps int
	ports      int
}

func parsePlatformsTable(t *testing.T, readme string) map[string]platformRow {
	t.Helper()
	out := make(map[string]platformRow)
	lines := strings.Split(readme, "\n")
	inSection := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## Platforms & Channels") {
			inSection = true
			continue
		}
		if inSection && strings.HasPrefix(trimmed, "## ") {
			break
		}
		if !inSection || !strings.HasPrefix(trimmed, "|") {
			continue
		}
		cols := splitMarkdownRow(trimmed)
		if len(cols) < 4 || cols[0] == "Platform" || strings.HasPrefix(cols[0], "---") {
			continue
		}
		id := stripBackticks(cols[1])
		out[id] = platformRow{
			channel:     stripBackticks(cols[2]),
			accountKind: stripBackticks(cols[3]),
		}
	}
	if len(out) != 15 {
		t.Fatalf("expected 15 rows in README Platforms & Channels table, got %d", len(out))
	}
	return out
}

func parseDomainOverviewTable(t *testing.T, readme string) ([]string, map[string]map[string]string) {
	t.Helper()
	lines := strings.Split(readme, "\n")
	inSection := false
	var headers []string
	rows := make(map[string]map[string]string)
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "### Domain Overview") {
			inSection = true
			continue
		}
		if inSection && (strings.HasPrefix(trimmed, "<details>") || strings.HasPrefix(trimmed, "## ")) {
			break
		}
		if !inSection || !strings.HasPrefix(trimmed, "|") {
			continue
		}
		cols := splitMarkdownRow(trimmed)
		if len(cols) < 2 || strings.HasPrefix(cols[0], "---") {
			continue
		}
		if cols[0] == "Provider ID" {
			headers = cols[1:]
			continue
		}
		id := stripBackticks(cols[0])
		if len(cols)-1 != len(headers) {
			t.Fatalf("Domain Overview row %q has %d cols, want %d", id, len(cols)-1, len(headers))
		}
		m := make(map[string]string, len(headers))
		for i, h := range headers {
			m[h] = cols[i+1]
		}
		rows[id] = m
	}
	if len(headers) != 13 {
		t.Fatalf("expected 13 domains in README Domain Overview, got %d (%v)", len(headers), headers)
	}
	if len(rows) != 15 {
		t.Fatalf("expected 15 provider rows in README Domain Overview, got %d", len(rows))
	}
	return headers, rows
}

func parseFullCapabilityMatrix(t *testing.T, readme string) ([]string, map[string]map[string]string) {
	t.Helper()
	lines := strings.Split(readme, "\n")
	inDetails := false
	var colNames []string
	matrix := make(map[string]map[string]string)
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, "Expand Full Capability Matrix") {
			inDetails = true
			continue
		}
		if inDetails && strings.HasPrefix(trimmed, "</details>") {
			break
		}
		if !inDetails || !strings.HasPrefix(trimmed, "|") {
			continue
		}
		cols := splitMarkdownRow(trimmed)
		if len(cols) < 2 || strings.HasPrefix(cols[0], "---") {
			continue
		}
		if cols[0] == "Capability" {
			for _, c := range cols[1:] {
				colNames = append(colNames, normalizeHeaderCol(c))
			}
			continue
		}
		capKey := stripBackticks(cols[0])
		if len(cols)-1 != len(colNames) {
			t.Fatalf("Capability matrix row %q has %d cells, want %d", capKey, len(cols)-1, len(colNames))
		}
		row := make(map[string]string, len(colNames))
		for i, col := range colNames {
			row[col] = cols[i+1]
		}
		matrix[capKey] = row
	}
	if len(colNames) != 15 {
		t.Fatalf("expected 15 provider columns in full capability matrix, got %d (%v)", len(colNames), colNames)
	}
	allCaps := capability.AllCaps()
	if len(matrix) != len(allCaps) {
		t.Fatalf("expected %d capability rows in full capability matrix, got %d", len(allCaps), len(matrix))
	}
	return colNames, matrix
}

func parseCapabilityModelDoc(t *testing.T, doc string) map[string]capabilityDocRow {
	t.Helper()
	lines := strings.Split(doc, "\n")
	inSection := false
	out := make(map[string]capabilityDocRow)
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## 4. Provider Implementation Details") {
			inSection = true
			continue
		}
		if inSection && strings.HasPrefix(trimmed, "## ") {
			break
		}
		if !inSection || !strings.HasPrefix(trimmed, "|") {
			continue
		}
		cols := splitMarkdownRow(trimmed)
		if len(cols) < 4 || cols[0] == "Provider ID" || strings.HasPrefix(cols[0], "---") {
			continue
		}
		id := stripBackticks(cols[0])
		staticCaps, err := strconv.Atoi(strings.TrimSpace(cols[2]))
		if err != nil {
			t.Fatalf("invalid Static Caps count %q for %q: %v", cols[2], id, err)
		}
		ports, err := strconv.Atoi(strings.TrimSpace(cols[3]))
		if err != nil {
			t.Fatalf("invalid Ports count %q for %q: %v", cols[3], id, err)
		}
		out[id] = capabilityDocRow{staticCaps: staticCaps, ports: ports}
	}
	if len(out) != 15 {
		t.Fatalf("expected 15 rows in docs/capability-model.md Section 4, got %d", len(out))
	}
	return out
}

func domainCaps() map[string][]capability.Cap {
	return map[string][]capability.Cap{
		"Auth": {
			capability.AuthQR, capability.AuthCode, capability.AuthOAuth, capability.AuthTicket,
		},
		"Entity": {
			capability.EntityReadSelf, capability.EntityReadUser, capability.EntityReadConversation,
			capability.EntityReadRoom, capability.EntityReadOfficialAccount, capability.EntityReadShop,
			capability.EntityReadSymbol, capability.EntityReadWork, capability.EntityQRSelf,
			capability.EntityQRRoom, capability.EntitySync, capability.EntityWriteSelf,
			capability.EntityWriteUser, capability.EntityWriteConversation, capability.EntityWriteRoom,
		},
		"Relation": {
			capability.RelationReadFollow, capability.RelationReadFriend, capability.RelationReadBlock,
			capability.RelationActUser, capability.RelationActOfficialAccount, capability.RelationActShop,
			capability.RelationActSymbol, capability.RelationActFriend,
		},
		"Room": {
			capability.RoomMembersRead, capability.RoomCreate, capability.RoomLeave,
			capability.RoomMembersAdd, capability.RoomMembersRemove, capability.RoomModerate,
		},
		"Messaging": {
			capability.MessagingHistory, capability.MessagingSearch, capability.MessagingMarkRead,
			capability.MessagingTyping, capability.MessagingSend, capability.MessagingEdit,
			capability.MessagingForward,
		},
		"Content": {
			capability.ContentRead, capability.ContentSearch, capability.CommentRead,
			capability.PublishText, capability.PublishImage, capability.PublishGallery,
			capability.PublishVideo, capability.PublishArticleHTML, capability.PublishReviewShop,
			capability.PublishRemoteSchedule, capability.CommentWrite,
		},
		"Drafts": {
			capability.PublishRemoteDraft,
		},
		"Interact": {
			capability.ReactMessage, capability.ReactPublication, capability.ReactComment,
			capability.PinConversation, capability.PinMessage, capability.PinPublication,
			capability.PinComment, capability.DeleteMessage, capability.DeletePublication,
			capability.DeleteComment, capability.DeleteCollection,
		},
		"Collect": {
			capability.CollectionRead, capability.CollectionBookmark, capability.CollectionNote,
		},
		"Tags": {
			capability.TagRead, capability.TagManage, capability.TagAssign,
		},
		"Media": {
			capability.MediaUpload, capability.MediaDownload,
		},
		"Insight": {
			capability.InsightMetricsAccount, capability.InsightMetricsContent,
			capability.InsightMetricsEntity, capability.InsightArticleExtract,
		},
		"Webhook": {
			capability.WebhookInbound,
		},
	}
}

func TestMatrixParity(t *testing.T) {
	readmeBytes, err := os.ReadFile(filepath.Join("..", "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	docBytes, err := os.ReadFile(filepath.Join("..", "docs", "capability-model.md"))
	if err != nil {
		t.Fatalf("read docs/capability-model.md: %v", err)
	}

	platforms := parsePlatformsTable(t, string(readmeBytes))
	domainHeaders, domainOverview := parseDomainOverviewTable(t, string(readmeBytes))
	_, matrix := parseFullCapabilityMatrix(t, string(readmeBytes))
	capModel := parseCapabilityModelDoc(t, string(docBytes))

	allCaps := capability.AllCaps()
	domCaps := domainCaps()
	ctx := context.Background()

	// Sanity-check all 84 capability rows exist in matrix.
	for _, c := range allCaps {
		if _, ok := matrix[string(c)]; !ok {
			t.Errorf("README full capability matrix missing row for %q", c)
		}
	}

	// Verify exact expected dimensions (84 x 15).
	if len(allCaps) != 84 {
		t.Errorf("expected 84 canonical caps, got %d", len(allCaps))
	}

	for _, spec := range allProviderSpecs() {
		desc := spec.factory.Descriptor()
		id := desc.Type
		t.Run(id, func(t *testing.T) {
			// 1. Platforms & Channels table parity.
			prow, ok := platforms[id]
			if !ok {
				t.Fatalf("README Platforms & Channels missing %q", id)
			}
			if prow.channel != string(desc.AccessChannel) {
				t.Errorf("Platforms & Channels AccessChannel mismatch for %q: README=%q live=%q", id, prow.channel, desc.AccessChannel)
			}
			if prow.accountKind != string(desc.AccountKind) {
				t.Errorf("Platforms & Channels AccountKind mismatch for %q: README=%q live=%q", id, prow.accountKind, desc.AccountKind)
			}

			// 2. Construct driver for port count and optional guest-tier capability check.
			drv, err := spec.factory.NewDriver(ctx, provider.AccountConfig{
				AccountID:    "parity-" + id,
				ProviderType: id,
				Platform:     desc.Platform,
				Config:       spec.driverCfg,
			}, provider.HostServices{})
			if err != nil {
				t.Fatalf("NewDriver(%s): %v", id, err)
			}
			portCount := countImplementedPorts(drv)

			var guestActive capability.Set
			if spec.hasGuest {
				if err := drv.Start(ctx); err != nil {
					t.Fatalf("Start(%s guest): %v", id, err)
				}
				h := drv.Health(ctx)
				if h.SessionTier != domain.SessionTierGuestReadOnly {
					t.Fatalf("expected SessionTierGuestReadOnly for %s guest config, got %+v", id, h)
				}
				guestActive = drv.ResolveCapabilities(ctx).ActiveCaps
				_ = drv.Stop(ctx)
			}

			// 3. docs/capability-model.md Section 4 Static Caps & Ports counts.
			drow, ok := capModel[id]
			if !ok {
				t.Fatalf("docs/capability-model.md Section 4 missing %q", id)
			}
			if drow.staticCaps != desc.StaticCaps.Len() {
				t.Errorf("capability-model.md Static Caps mismatch for %q: doc=%d live=%d", id, drow.staticCaps, desc.StaticCaps.Len())
			}
			if drow.ports != portCount {
				t.Errorf("capability-model.md Ports mismatch for %q: doc=%d live=%d", id, drow.ports, portCount)
			}

			// 4. Full Capability Matrix (84 cells for this provider, distinguishing ✓ vs ✓* vs —).
			for _, c := range allCaps {
				row, ok := matrix[string(c)]
				if !ok {
					continue
				}
				gotCell, ok := row[spec.readmeCol]
				if !ok {
					t.Fatalf("README full capability matrix missing column %q for %q", spec.readmeCol, id)
				}
				wantCell := "—"
				if desc.StaticCaps.Has(c) {
					if spec.hasGuest && guestActive.Has(c) {
						wantCell = "✓*"
					} else {
						wantCell = "✓"
					}
				}
				if gotCell != wantCell {
					t.Errorf("README matrix[%s][%s]: got %q, want %q", c, spec.readmeCol, gotCell, wantCell)
				}
			}

			// 5. Domain Overview parity (13 domains).
			ov, ok := domainOverview[id]
			if !ok {
				t.Fatalf("README Domain Overview missing %q", id)
			}
			for _, dom := range domainHeaders {
				caps, known := domCaps[dom]
				if !known {
					t.Fatalf("unknown Domain Overview column %q", dom)
				}
				present := 0
				for _, c := range caps {
					if desc.StaticCaps.Has(c) {
						present++
					}
				}
				gotSym := ov[dom]
				switch dom {
				case "Drafts", "Tags", "Media", "Webhook":
					wantSym := "○"
					if present == len(caps) {
						wantSym = "●"
					} else if present > 0 {
						wantSym = "◐"
					}
					if gotSym != wantSym {
						t.Errorf("Domain Overview[%s][%s]: got %q, want %q (%d/%d)", id, dom, gotSym, wantSym, present, len(caps))
					}
				default:
					if present == 0 && gotSym != "○" {
						t.Errorf("Domain Overview[%s][%s]: got %q, want ○ (0/%d caps)", id, dom, gotSym, len(caps))
					} else if present > 0 && gotSym != "●" && gotSym != "◐" {
						t.Errorf("Domain Overview[%s][%s]: got %q, want ● or ◐ (%d/%d caps)", id, dom, gotSym, present, len(caps))
					}
				}
			}
		})
	}
}
