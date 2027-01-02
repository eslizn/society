package mock

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

// Driver implements AccountDriver and all 13 domain ports strictly in memory.
type Driver struct {
	*providerkit.DriverBase
	authMgr *providerkit.AuthSessionManager
	seq     atomic.Uint64

	mu          sync.RWMutex
	entities    map[string]domain.Entity
	relations   map[string]domain.RelationEdge
	roomMembers map[string][]domain.RoomMember
	messages    map[string][]domain.Message
	posts       map[string]domain.Publication
	comments    map[string][]domain.Comment
	drafts      map[string]domain.ContentDraft
	reactions   map[string]bool
	pins        map[string]bool
	collections map[string]domain.CollectionItem
	tags        map[string]domain.Tag
	blobs       map[string][]byte
}

var (
	_ provider.AccountDriver      = (*Driver)(nil)
	_ provider.AuthPort           = (*Driver)(nil)
	_ provider.EntityPort         = (*Driver)(nil)
	_ provider.RelationPort       = (*Driver)(nil)
	_ provider.RoomPort           = (*Driver)(nil)
	_ provider.MessagingPort      = (*Driver)(nil)
	_ provider.ContentPort        = (*Driver)(nil)
	_ provider.RemoteDraftPort    = (*Driver)(nil)
	_ provider.InteractionPort    = (*Driver)(nil)
	_ provider.CollectionPort     = (*Driver)(nil)
	_ provider.TaxonomyPort       = (*Driver)(nil)
	_ provider.MediaPort          = (*Driver)(nil)
	_ provider.InsightPort        = (*Driver)(nil)
	_ provider.WebhookInboundPort = (*Driver)(nil)
)

func newDriver(cfg provider.AccountConfig, host provider.HostServices, desc provider.ProviderDescriptor) *Driver {
	base := providerkit.NewDriverBase(cfg, host, desc, 128)
	d := &Driver{
		DriverBase:  base,
		authMgr:     providerkit.NewAuthSessionManager(cfg.AccountID, base.Now),
		entities:    make(map[string]domain.Entity),
		relations:   make(map[string]domain.RelationEdge),
		roomMembers: make(map[string][]domain.RoomMember),
		messages:    make(map[string][]domain.Message),
		posts:       make(map[string]domain.Publication),
		comments:    make(map[string][]domain.Comment),
		drafts:      make(map[string]domain.ContentDraft),
		reactions:   make(map[string]bool),
		pins:        make(map[string]bool),
		collections: make(map[string]domain.CollectionItem),
		tags:        make(map[string]domain.Tag),
		blobs:       make(map[string][]byte),
	}
	now := d.Now()
	d.entities[domain.SelfSubject().Key()] = domain.Entity{
		Subject: domain.SelfSubject(), AccountID: cfg.AccountID, Platform: Platform,
		Handle: "mock_self", Name: cfg.DisplayName, UpdatedAt: now,
		Profile: &domain.ProfileFacet{Country: "HK"},
	}
	d.entities[domain.UserSubject("user-1").Key()] = domain.Entity{
		Subject: domain.UserSubject("user-1"), AccountID: cfg.AccountID, Platform: Platform,
		Handle: "alice", Name: "Alice", UpdatedAt: now,
	}
	d.entities[domain.RoomSubject("room-1").Key()] = domain.Entity{
		Subject: domain.RoomSubject("room-1"), AccountID: cfg.AccountID, Platform: Platform,
		Name: "General", UpdatedAt: now, Room: &domain.RoomFacet{Topic: "General", MemberCount: 2},
	}
	d.entities[domain.ShopSubject("shop-1").Key()] = domain.Entity{
		Subject: domain.ShopSubject("shop-1"), AccountID: cfg.AccountID, Platform: Platform,
		Name: "Mock Cafe", UpdatedAt: now, Shop: &domain.ShopFacet{City: "HK", Rating: 4.8},
	}
	d.entities[domain.SymbolSubject("SH600519").Key()] = domain.Entity{
		Subject: domain.SymbolSubject("SH600519"), AccountID: cfg.AccountID, Platform: Platform,
		Handle: "SH600519", Name: "Mock Ticker", UpdatedAt: now, Symbol: &domain.SymbolFacet{Market: "CN", Price: 1500.0},
	}
	d.entities[domain.WorkSubject("movie:1292052").Key()] = domain.Entity{
		Subject: domain.WorkSubject("movie:1292052"), AccountID: cfg.AccountID, Platform: Platform,
		Handle: "1292052", Name: "The Shawshank Redemption", UpdatedAt: now,
		Work: &domain.WorkFacet{Category: "movie", Rating: 9.7, RatingCount: 3000000, ReleaseDate: "1994"},
	}
	d.roomMembers["room-1"] = []domain.RoomMember{
		{MemberID: "user-1", RoomID: "room-1", Name: "Alice", Role: "admin", JoinedAt: now},
	}
	pub := domain.Publication{
		Subject: domain.PublicationSubject("post-1", "tok-1"), PublicationID: "post-1",
		AccountID: cfg.AccountID, Platform: Platform, Kind: domain.ContentKindPost,
		Status: domain.PublishStatusPublished, Title: "Hello Mock", Body: "Seed post",
		AuthorID: "user-1", PublishedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	d.posts["post-1"] = pub
	return d
}

func (d *Driver) nextID(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, d.seq.Add(1))
}

func (d *Driver) Start(context.Context) error {
	d.MarkStarted(domain.AccountStatusOnline, domain.SessionTierAuthenticated, "mock ready")
	return nil
}

func (d *Driver) Stop(context.Context) error {
	d.authMgr.Reset()
	d.MarkStopped("stopped")
	return nil
}

func (d *Driver) ResolveCapabilities(context.Context) capability.Report {
	return d.BaseCapabilities(
		capability.AuthQR,
		capability.AuthCode,
		capability.AuthOAuth,
		capability.AuthTicket,
		capability.WebhookInbound,
	)
}
