package xpersonal

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/testing/societytest"
)

func TestDescriptorMetadata(t *testing.T) {
	desc := NewFactory().Descriptor()
	if desc.Type != ProviderType || desc.Platform != Platform {
		t.Fatalf("unexpected descriptor identity: %+v", desc)
	}
	if desc.AccessChannel != provider.AccessChannelPrivate || desc.AccountKind != provider.AccountKindPersonal {
		t.Fatalf("unexpected channel/kind: %s / %s", desc.AccessChannel, desc.AccountKind)
	}
	if desc.StaticCaps.Len() != 32 {
		t.Fatalf("StaticCaps len = %d, want 32 (%v)", desc.StaticCaps.Len(), desc.StaticCaps.Strings())
	}
	if !desc.StaticCaps.Has(capability.RuntimePrivateWeb) {
		t.Fatalf("expected runtime.private_web")
	}
	if guest := guestActiveCaps(); guest.Len() != 11 {
		t.Fatalf("guestActiveCaps len = %d, want 11 (%v)", guest.Len(), guest.Strings())
	}
	secrets := provider.SecretFieldNames(desc.ConfigSchema)
	for _, k := range []string{"cookie", "auth_token", "ct0", "bearer_token"} {
		if !secrets[k] {
			t.Fatalf("expected %q to be marked secret in ConfigSchema: %v", k, secrets)
		}
	}
}

func TestXPersonalAuthenticatedTCK(t *testing.T) {
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: NewFactory(),
		AccountConfig: provider.AccountConfig{
			AccountID:    "xp-acc-1",
			ProviderType: ProviderType,
			Platform:     Platform,
			WriteEnabled: true,
			Config: map[string]any{
				"use_in_memory_transport": true,
				"auth_token":              "tok-initial",
				"ct0":                     "csrf-initial",
				"twid":                    "u%3D100001",
				"watch_users":             []string{"NASA"},
			},
		},
		AuthMethod: "cookie",
		AuthCode:   "auth_token=tok-refresh; ct0=csrf-refresh; twid=u%3D100001",
		ContentID:  "2137264126087016835",
		ContactID:  "11348282",
		TargetID:   "100001-11348282",
		Now:        func() time.Time { return now },
	})
}

func TestXPersonalGuestFallbackAndHotUpgrade(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryTransport(time.Now)
	f := NewFactory(WithTransport(mem))

	drv, err := f.NewDriver(ctx, provider.AccountConfig{
		AccountID:    "xp-guest",
		ProviderType: ProviderType,
		Platform:     Platform,
		Config: map[string]any{
			"allow_guest_fallback": true,
			"watch_users":          []string{"NASA"},
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer drv.Stop(ctx)

	if h := drv.Health(ctx); h.Status != domain.AccountStatusOnline || h.Details["session_mode"] != "guest" {
		t.Fatalf("guest Health = %+v", h)
	}
	rep := drv.ResolveCapabilities(ctx)
	if rep.ActiveCaps.Len() != 11 {
		t.Fatalf("guest ActiveCaps = %d (%v), want 11", rep.ActiveCaps.Len(), rep.ActiveCaps.Strings())
	}
	if len(rep.DisabledReasons) != 21 {
		t.Fatalf("guest DisabledReasons = %d, want 21", len(rep.DisabledReasons))
	}

	// Guest reads work.
	feedPort, _ := provider.As[provider.FeedPort](drv)
	if res, err := feedPort.ListFeed(ctx, provider.ListFeedRequest{AuthorID: "NASA"}); err != nil || len(res.Items) == 0 {
		t.Fatalf("guest ListFeed = %+v, err=%v", res, err)
	}
	if art, err := feedPort.ReadArticle(ctx, provider.ReadArticleRequest{SourceID: "2137141555320287367"}); err != nil || art.Markdown == "" {
		t.Fatalf("guest ReadArticle = %+v, err=%v", art, err)
	}
	if hr, err := feedPort.HandleSubscription(ctx, provider.HandleSubscriptionRequest{
		TargetRef: "golang",
		Action:    domain.SubscriptionActionFollow,
	}); err != nil || !hr.Handled {
		t.Fatalf("guest local follow err=%v", err)
	}

	// Authenticated write fails with ErrAuthRequired in guest mode.
	pubPort, _ := provider.As[provider.PublishingPort](drv)
	if _, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{Kind: domain.ContentKindPost, Body: "blocked"}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("guest PublishContent err=%v, want ErrAuthRequired", err)
	}

	// Hot-upgrade via SubmitAuth activates all 32 capabilities.
	authPort, _ := provider.As[provider.AuthPort](drv)
	ch, err := authPort.StartAuth(ctx, provider.StartAuthRequest{Method: "cookie"})
	if err != nil || ch.Kind != domain.AuthStepKindCookie {
		t.Fatalf("StartAuth = %+v, err=%v", ch, err)
	}
	if _, err := authPort.SubmitAuth(ctx, domain.AuthSubmission{
		SessionID: ch.SessionID,
		Kind:      ch.Kind,
		Fields: map[string]string{
			"auth_token": "tok-live",
			"ct0":        "csrf-live",
			"twid":       "100001",
		},
	}); err != nil {
		t.Fatalf("SubmitAuth: %v", err)
	}
	if rep := drv.ResolveCapabilities(ctx); rep.ActiveCaps.Len() != 32 {
		t.Fatalf("upgraded ActiveCaps = %d, want 32", rep.ActiveCaps.Len())
	}
	if pub, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{Kind: domain.ContentKindPost, Body: "hello ticket"}); err != nil || pub.PublicationID == "" {
		t.Fatalf("upgraded PublishContent = %+v, err=%v", pub, err)
	}

	// Logout downgrades back to 11 guest caps.
	if err := authPort.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if rep := drv.ResolveCapabilities(ctx); rep.ActiveCaps.Len() != 11 {
		t.Fatalf("post-logout ActiveCaps = %d, want 11", rep.ActiveCaps.Len())
	}

	// Strict auth mode (allow_guest_fallback: false).
	strictDrv, err := f.NewDriver(ctx, provider.AccountConfig{
		AccountID:    "xp-strict",
		ProviderType: ProviderType,
		Platform:     Platform,
		Config:       map[string]any{"allow_guest_fallback": false},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("strict NewDriver: %v", err)
	}
	_ = strictDrv.Start(ctx)
	defer strictDrv.Stop(ctx)
	if h := strictDrv.Health(ctx); h.Status != domain.AccountStatusAuthRequired {
		t.Fatalf("strict Health = %+v, want auth_required", h)
	}
	if rep := strictDrv.ResolveCapabilities(ctx); rep.ActiveCaps.Len() != 2 {
		t.Fatalf("strict ActiveCaps = %d, want 2", rep.ActiveCaps.Len())
	}
}

func TestXPersonalHTTPWireAuthenticatedAndGuest(t *testing.T) {
	var seenTx atomic.Int32
	var seenOps []string
	var guestCalls atomic.Int32
	var appendCount atomic.Int32
	var altTextCalled atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/graphql/") || strings.HasPrefix(r.URL.Path, "/1.1/dm/") || strings.HasPrefix(r.URL.Path, "/1.1/account/") || strings.HasPrefix(r.URL.Path, "/1.1/friendships/") || r.URL.Path == "/i/media/upload.json" || r.URL.Path == "/1.1/media/metadata/create.json" {
			if r.Header.Get("x-csrf-token") == "csrf-ok" {
				if r.Header.Get("x-twitter-auth-type") != "OAuth2Session" {
					t.Errorf("missing OAuth2Session on %s", r.URL.Path)
				}
				if r.Header.Get("x-client-transaction-id") == "tx-test" {
					seenTx.Add(1)
				}
			}
		}

		switch {
		case r.URL.Path == "/1.1/guest/activate.json":
			n := guestCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"guest_token": "gt-" + strconv.Itoa(int(n))})

		case strings.Contains(r.URL.Path, "/custom-user-by-sn/UserByScreenName"):
			seenOps = append(seenOps, "UserByScreenName-override")
			if r.Header.Get("x-guest-token") == "gt-1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"user": map[string]any{"result": map[string]any{
					"rest_id": "11348282", "core": map[string]any{"name": "NASA", "screen_name": "NASA"},
				}}},
			})

		case strings.Contains(r.URL.Path, "/CreateTweet"):
			seenOps = append(seenOps, "CreateTweet")
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			vars, _ := body["variables"].(map[string]any)
			txt, _ := vars["tweet_text"].(string)
			if txt == "trigger-226" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"errors": []map[string]any{{"code": 226, "message": "This request looks like it might be automated"}},
				})
				return
			}
			if txt == "trigger-187" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"errors": []map[string]any{{"code": 187, "message": "Status is a duplicate"}},
				})
				return
			}
			if txt == "trigger-88" {
				w.Header().Set("Retry-After", "12")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"errors": []map[string]any{{"code": 88, "message": "Rate limit exceeded"}},
				})
				return
			}
			if txt == "trigger-32" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"errors": []map[string]any{{"code": 32, "message": "Could not authenticate you"}},
				})
				return
			}
			id := "90001"
			if strings.HasPrefix(txt, "part2") {
				id = "90002"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"create_tweet": map[string]any{"tweet_results": map[string]any{"result": map[string]any{
					"rest_id": id, "legacy": map[string]any{"full_text": txt},
				}}}},
			})

		case strings.Contains(r.URL.Path, "/CreateNoteTweet"):
			seenOps = append(seenOps, "CreateNoteTweet")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"notetweet_create": map[string]any{"tweet_results": map[string]any{"result": map[string]any{
					"rest_id": "90003", "legacy": map[string]any{"full_text": "long"},
				}}}},
			})

		case strings.Contains(r.URL.Path, "/CreateScheduledTweet"):
			seenOps = append(seenOps, "CreateScheduledTweet")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"tweet": map[string]any{"rest_id": "sched-9"}}})

		case strings.Contains(r.URL.Path, "/DeleteTweet"):
			seenOps = append(seenOps, "DeleteTweet")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"delete_tweet": map[string]any{}}})

		case strings.Contains(r.URL.Path, "/FavoriteTweet"), strings.Contains(r.URL.Path, "/UnfavoriteTweet"),
			strings.Contains(r.URL.Path, "/CreateRetweet"), strings.Contains(r.URL.Path, "/DeleteRetweet"):
			seenOps = append(seenOps, "Reaction")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"ok": true}})

		case strings.Contains(r.URL.Path, "/HomeTimeline"), strings.Contains(r.URL.Path, "/HomeLatestTimeline"),
			strings.Contains(r.URL.Path, "/SearchTimeline"), strings.Contains(r.URL.Path, "/Bookmarks"),
			strings.Contains(r.URL.Path, "/TweetDetail"):
			seenOps = append(seenOps, "Timeline")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"instructions": []any{map[string]any{"entries": []any{
					map[string]any{"content": map[string]any{"itemContent": map[string]any{"tweet_results": map[string]any{"result": map[string]any{
						"rest_id": "7001",
						"core":    map[string]any{"user_results": map[string]any{"result": map[string]any{"rest_id": "11348282", "core": map[string]any{"name": "NASA", "screen_name": "NASA"}}}},
						"legacy":  map[string]any{"full_text": "focal", "favorite_count": 7, "retweet_count": 2, "reply_count": 1},
						"views":   map[string]any{"count": "1234"},
						"article": map[string]any{"article_results": map[string]any{"result": map[string]any{"title": "Deep Dive", "plain_text": "Full markdown body"}}},
					}}}}},
					map[string]any{"content": map[string]any{"itemContent": map[string]any{"tweet_results": map[string]any{"result": map[string]any{
						"rest_id": "7002",
						"core":    map[string]any{"user_results": map[string]any{"result": map[string]any{"rest_id": "113419064", "core": map[string]any{"name": "Go", "screen_name": "golang"}}}},
						"legacy":  map[string]any{"full_text": "reply text"},
					}}}}},
				}}}},
			})

		case strings.Contains(r.URL.Path, "/CreateBookmark"), strings.Contains(r.URL.Path, "/DeleteBookmark"):
			seenOps = append(seenOps, "BookmarkMut")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"tweet_bookmark_put": "Done"}})

		case strings.Contains(r.URL.Path, "/BookmarkFoldersSlice"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"viewer": map[string]any{"user_results": map[string]any{"result": map[string]any{
					"bookmark_collections_slice": map[string]any{"items": []map[string]any{{"id": "f1", "name": "Tech"}}},
				}}}},
			})

		case r.URL.Path == "/i/media/upload.json":
			_ = r.ParseMultipartForm(4 << 20)
			_ = r.ParseForm()
			cmd := r.FormValue("command")
			switch cmd {
			case "INIT":
				_ = json.NewEncoder(w).Encode(map[string]any{"media_id_string": "555"})
			case "APPEND":
				appendCount.Add(1)
				w.WriteHeader(http.StatusNoContent)
			case "FINALIZE":
				_ = json.NewEncoder(w).Encode(map[string]any{"media_id_string": "555"})
			}

		case r.URL.Path == "/1.1/media/metadata/create.json":
			altTextCalled.Store(true)
			w.WriteHeader(http.StatusOK)

		case r.URL.Path == "/1.1/account/verify_credentials.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id_str": "100001", "screen_name": "self_dev", "name": "Self", "followers_count": 50, "friends_count": 10, "statuses_count": 5,
			})

		case r.URL.Path == "/1.1/account/update_profile.json":
			_ = r.ParseForm()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id_str": "100001", "screen_name": "self_dev", "name": r.FormValue("name"), "description": r.FormValue("description"),
			})

		case r.URL.Path == "/1.1/account/pin_tweet.json", r.URL.Path == "/1.1/account/unpin_tweet.json":
			_ = json.NewEncoder(w).Encode(map[string]any{"pinned_tweets": []string{"7001"}})

		case r.URL.Path == "/1.1/dm/inbox_initial_state.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"inbox_initial_state": map[string]any{"conversations": map[string]any{
					"100001-11348282": map[string]any{"conversation_id": "100001-11348282", "type": "ONE_TO_ONE", "name": "NASA"},
				}},
			})

		case r.URL.Path == "/1.1/dm/new2.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"entries": []map[string]any{{"message": map[string]any{"id": "dm-9", "conversation_id": "100001-11348282", "time": "1735300000000", "message_data": map[string]any{"text": "hi", "sender_id": "100001"}}}},
			})

		case strings.HasPrefix(r.URL.Path, "/1.1/dm/conversation/") && strings.HasSuffix(r.URL.Path, "/mark_read.json"):
			w.WriteHeader(http.StatusNoContent)

		case strings.HasPrefix(r.URL.Path, "/1.1/dm/conversation/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"conversation_timeline": map[string]any{"entries": []map[string]any{{"message": map[string]any{"id": "dm-9", "conversation_id": "100001-11348282", "time": "1735300000000", "message_data": map[string]any{"text": "hi", "sender_id": "100001"}}}}},
			})

		case r.URL.Path == "/1.1/friendships/create.json":
			_ = json.NewEncoder(w).Encode(map[string]any{"id_str": "11348282", "screen_name": "NASA", "name": "NASA"})

		case r.URL.Path == "/1.1/friendships/destroy.json":
			_ = json.NewEncoder(w).Encode(map[string]any{"id_str": "11348282"})

		default:
			t.Errorf("unexpected HTTP request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	txGen := TransactionIDGeneratorFunc(func(_ context.Context, _, _ string) (string, error) {
		return "tx-test", nil
	})
	f := NewFactory(WithHTTPClient(srv.Client()), WithTransactionIDGenerator(txGen), WithUploadChunkSize(4))
	ctx := context.Background()

	// Guest token rotation + query_ids override.
	guestDrv, _ := f.NewDriver(ctx, provider.AccountConfig{
		AccountID:    "xp-g-wire",
		ProviderType: ProviderType,
		Platform:     Platform,
		Config: map[string]any{
			"api_base_url":       srv.URL,
			"guest_api_base_url": srv.URL,
			"upload_base_url":    srv.URL,
			"web_base_url":       srv.URL,
			"query_ids":          map[string]any{"UserByScreenName": "custom-user-by-sn"},
		},
	}, provider.HostServices{})
	_ = guestDrv.Start(ctx)
	defer guestDrv.Stop(ctx)
	dirGuest, _ := provider.As[provider.DirectoryPort](guestDrv)
	if c, err := dirGuest.GetContact(ctx, "NASA"); err != nil || c.ContactID != "11348282" {
		t.Fatalf("guest GetContact = %+v, err=%v", c, err)
	}
	if guestCalls.Load() != 2 {
		t.Fatalf("expected guest token rotation (2 calls), got %d", guestCalls.Load())
	}

	// Authenticated full wire flow.
	drv, _ := f.NewDriver(ctx, provider.AccountConfig{
		AccountID:    "xp-auth-wire",
		ProviderType: ProviderType,
		Platform:     Platform,
		Config: map[string]any{
			"auth_token":         "tok-ok",
			"ct0":                "csrf-ok",
			"twid":               "100001",
			"api_base_url":       srv.URL,
			"guest_api_base_url": srv.URL,
			"upload_base_url":    srv.URL,
			"web_base_url":       srv.URL,
		},
	}, provider.HostServices{})
	_ = drv.Start(ctx)
	defer drv.Stop(ctx)

	pubPort, _ := provider.As[provider.PublishingPort](drv)
	if pub, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{
		Kind:  domain.ContentKindPost,
		Body:  "part1",
		Media: []domain.MediaRef{{InlineBytes: []byte("0123456789"), MimeType: "image/png", Filename: "a.png"}},
		Extras: domain.Extras{
			"x.thread_posts":    []string{"part2"},
			"x.media_alt_texts": []string{"alt description"},
			"x.quote_tweet_id":  "7001",
		},
	}); err != nil || pub.PublicationID != "90001" {
		t.Fatalf("PublishContent thread = %+v, err=%v", pub, err)
	}
	if appendCount.Load() != 3 || !altTextCalled.Load() {
		t.Fatalf("expected 3 upload chunks and alt text metadata call, got chunks=%d alt=%v", appendCount.Load(), altTextCalled.Load())
	}
	if _, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{Kind: domain.ContentKindPost, Body: strings.Repeat("a", 290)}); err != nil {
		t.Fatalf("CreateNoteTweet failed: %v", err)
	}
	if _, err := pubPort.SchedulePublish(ctx, provider.SchedulePublishRequest{Kind: domain.ContentKindPost, Body: "later", ScheduledAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatalf("SchedulePublish failed: %v", err)
	}
	if err := pubPort.DeletePublication(ctx, provider.DeletePublicationRequest{PublicationID: "90001"}); err != nil {
		t.Fatalf("DeletePublication failed: %v", err)
	}

	// GraphQL error mapping checks.
	for _, tc := range []struct {
		body string
		want error
	}{
		{"trigger-226", domain.ErrPermissionDenied},
		{"trigger-187", domain.ErrAlreadyExists},
		{"trigger-88", domain.ErrRateLimited},
		{"trigger-32", domain.ErrAuthRequired},
	} {
		if _, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{Kind: domain.ContentKindPost, Body: tc.body}); !errors.Is(err, tc.want) {
			t.Fatalf("%s err = %v, want %v", tc.body, err, tc.want)
		}
	}

	engPort, _ := provider.As[provider.EngagementPort](drv)
	if cmts, err := engPort.ListComments(ctx, provider.ListCommentsRequest{ContentID: "7001"}); err != nil || len(cmts.Comments) != 1 {
		t.Fatalf("ListComments = %+v, err=%v", cmts, err)
	}
	if _, err := engPort.ReplyComment(ctx, provider.ReplyCommentRequest{ContentID: "7001", Text: "nice"}); err != nil {
		t.Fatalf("ReplyComment: %v", err)
	}
	if err := engPort.DeleteComment(ctx, provider.DeleteCommentRequest{CommentID: "90001"}); err != nil {
		t.Fatalf("DeleteComment: %v", err)
	}
	if ok, err := engPort.SetReaction(ctx, provider.SetReactionRequest{SubjectID: "7001", Reaction: "like", Active: true}); err != nil || !ok {
		t.Fatalf("SetReaction like: %v %v", ok, err)
	}
	if ok, err := engPort.SetReaction(ctx, provider.SetReactionRequest{SubjectID: "7001", Reaction: "retweet", Active: true}); err != nil || !ok {
		t.Fatalf("SetReaction retweet: %v %v", ok, err)
	}

	feedPort, _ := provider.As[provider.FeedPort](drv)
	if _, err := feedPort.ListFeed(ctx, provider.ListFeedRequest{FeedKind: "following"}); err != nil {
		t.Fatalf("ListFeed following: %v", err)
	}
	if _, err := feedPort.ListFeed(ctx, provider.ListFeedRequest{Query: "golang"}); err != nil {
		t.Fatalf("ListFeed search: %v", err)
	}
	if art, err := feedPort.ReadArticle(ctx, provider.ReadArticleRequest{SourceID: "7001"}); err != nil || art.Title != "Deep Dive" {
		t.Fatalf("ReadArticle = %+v, err=%v", art, err)
	}
	if _, err := feedPort.PinFeedItem(ctx, provider.PinFeedItemRequest{ItemID: "7001", Pinned: true}); err != nil {
		t.Fatalf("PinFeedItem: %v", err)
	}
	if _, err := feedPort.HandleSubscription(ctx, provider.HandleSubscriptionRequest{TargetRef: "11348282", Action: domain.SubscriptionActionFollow}); err != nil {
		t.Fatalf("Follow: %v", err)
	}
	if _, err := feedPort.HandleSubscription(ctx, provider.HandleSubscriptionRequest{TargetRef: "11348282", Action: domain.SubscriptionActionUnfollow}); err != nil {
		t.Fatalf("Unfollow: %v", err)
	}

	colPort, _ := provider.As[provider.CollectionPort](drv)
	if _, err := colPort.SaveCollection(ctx, provider.SaveCollectionRequest{SourceMessageID: "7001"}); err != nil {
		t.Fatalf("SaveCollection: %v", err)
	}
	if _, err := colPort.ListCollections(ctx, provider.ListCollectionsRequest{}); err != nil {
		t.Fatalf("ListCollections: %v", err)
	}
	if tags, err := colPort.ListCollectionTags(ctx); err != nil || len(tags) != 1 || tags[0].Name != "Tech" {
		t.Fatalf("ListCollectionTags = %+v, err=%v", tags, err)
	}
	if err := colPort.DeleteCollection(ctx, "7001"); err != nil {
		t.Fatalf("DeleteCollection: %v", err)
	}

	msgPort, _ := provider.As[provider.MessagingPort](drv)
	dirPort, _ := provider.As[provider.DirectoryPort](drv)
	if tgts, err := dirPort.ListTargets(ctx, provider.ListTargetsRequest{}); err != nil || len(tgts.Targets) == 0 {
		t.Fatalf("ListTargets = %+v, err=%v", tgts, err)
	}
	if _, err := msgPort.SendMessage(ctx, provider.SendMessageRequest{TargetID: "100001-11348282", Text: "hi"}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if _, err := msgPort.ListMessages(ctx, provider.ListMessagesRequest{TargetID: "100001-11348282"}); err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if err := msgPort.MarkRead(ctx, provider.MarkReadRequest{TargetID: "100001-11348282", UpToMessageID: "dm-9"}); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}

	profPort, _ := provider.As[provider.ProfilePort](drv)
	if prof, err := profPort.GetOwnProfile(ctx, provider.GetOwnProfileRequest{}); err != nil || prof.Handle != "self_dev" {
		t.Fatalf("GetOwnProfile = %+v, err=%v", prof, err)
	}
	name := "New Name"
	if prof, err := profPort.UpdateOwnProfile(ctx, provider.UpdateOwnProfileRequest{DisplayName: &name}); err != nil || prof.DisplayName != "New Name" {
		t.Fatalf("UpdateOwnProfile = %+v, err=%v", prof, err)
	}

	anPort, _ := provider.As[provider.AnalyticsPort](drv)
	if snap, err := anPort.GetAccountMetrics(ctx, provider.GetAccountMetricsRequest{}); err != nil || snap.Counters["followers"] != 50 {
		t.Fatalf("GetAccountMetrics = %+v, err=%v", snap, err)
	}
	if snap, err := anPort.GetContentMetrics(ctx, provider.GetContentMetricsRequest{ContentID: "7001"}); err != nil || snap.Counters["views"] != 1234 {
		t.Fatalf("GetContentMetrics = %+v, err=%v", snap, err)
	}

	mediaPort, _ := provider.As[provider.MediaPort](drv)
	rc, _, err := mediaPort.DownloadMedia(ctx, domain.MediaRef{InlineBytes: []byte("abc"), MimeType: "text/plain"})
	if err != nil {
		t.Fatalf("DownloadMedia: %v", err)
	}
	data, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(data) != "abc" {
		t.Fatalf("DownloadMedia got %q", data)
	}

	if seenTx.Load() == 0 {
		t.Fatalf("expected x-client-transaction-id header to be sent")
	}
	if len(seenOps) == 0 {
		t.Fatalf("expected GraphQL ops to be called")
	}
}

func TestXPersonalPollerEmitsInboundPublication(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	mem := NewMemoryTransport(func() time.Time { return now })

	drv, err := NewFactory(WithTransport(mem)).NewDriver(ctx, provider.AccountConfig{
		AccountID:    "xp-poll",
		ProviderType: ProviderType,
		Platform:     Platform,
		Config: map[string]any{
			"watch_users":           []string{"NASA"},
			"poll_interval_seconds": 1,
		},
	}, provider.HostServices{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	d := drv.(*Driver)
	if err := d.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = d.Stop(ctx) }()

	// Wait briefly for initial baseline poll, then confirm no baseline spam.
	time.Sleep(50 * time.Millisecond)
	select {
	case ev := <-d.Events():
		t.Fatalf("unexpected baseline event: %+v", ev)
	default:
	}

	seeded := mem.SeedTweet("NASA", "Brand new launch update!")
	d.poller.pollOnce(ctx)

	select {
	case ev := <-d.Events():
		if ev.Topic != domain.EventTopicInboundPublication || ev.Publication == nil || ev.Publication.PublicationID != seeded.PublicationID || ev.Publication.Body != seeded.Body {
			t.Fatalf("unexpected polled event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for event.inbound.publication")
	}
}

func TestXPersonalFeedPrecedenceBookmarkUpdateAndCanceledError(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryTransport(time.Now)
	drv, err := NewFactory(WithTransport(mem)).NewDriver(ctx, provider.AccountConfig{
		AccountID: "x-prec",
		Config: map[string]any{
			"auth_token":  "tok",
			"ct0":         "csrf",
			"watch_users": []string{"NASA"},
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	fp := drv.(provider.FeedPort)
	home, err := fp.ListFeed(ctx, provider.ListFeedRequest{})
	if err != nil || len(home.Items) == 0 {
		t.Fatalf("expected authenticated empty ListFeed to return home timeline, got %+v err=%v", home, err)
	}
	watch, err := fp.ListFeed(ctx, provider.ListFeedRequest{FeedKind: "watch"})
	if err != nil || len(watch.Items) == 0 {
		t.Fatalf("expected FeedKind=watch to aggregate watch_users, got %+v err=%v", watch, err)
	}

	// HTTP-mode UpdateCollection must return ErrUnsupportedCapability.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer srv.Close()
	httpDrv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "x-http-col",
		Config: map[string]any{
			"auth_token":   "tok",
			"ct0":          "csrf",
			"api_base_url": srv.URL,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := httpDrv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = httpDrv.Stop(ctx) }()
	if _, err := httpDrv.(provider.CollectionPort).UpdateCollection(ctx, provider.UpdateCollectionRequest{ItemID: "1"}); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("expected ErrUnsupportedCapability from HTTP UpdateCollection, got %v", err)
	}

	// context.Canceled must map to Retryable=false; context.DeadlineExceeded to Retryable=true.
	var cErr *domain.DomainError
	if err := wrapTransportError("op", context.Canceled); !errors.As(err, &cErr) || !errors.Is(err, domain.ErrUpstreamTemporary) || cErr.Retryable {
		t.Fatalf("expected non-retryable ErrUpstreamTemporary for context.Canceled, got %+v", err)
	}
	var dErr *domain.DomainError
	if err := wrapTransportError("op", context.DeadlineExceeded); !errors.As(err, &dErr) || !errors.Is(err, domain.ErrUpstreamTemporary) || !dErr.Retryable {
		t.Fatalf("expected retryable ErrUpstreamTemporary for context.DeadlineExceeded, got %+v", err)
	}
}
