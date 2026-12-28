package xguest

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
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/core/security"
	"github.com/eslizn/society/core/storage/memory"
	"github.com/eslizn/society/testing/societytest"
)

func TestDescriptorMetadata(t *testing.T) {
	desc := NewFactory().Descriptor()
	if desc.Type != ProviderType || desc.Platform != Platform {
		t.Fatalf("unexpected descriptor identity: %+v", desc)
	}
	if desc.AccessChannel != provider.AccessChannelPrivate || desc.AccountKind != provider.AccountKindGuest {
		t.Fatalf("unexpected channel/kind: %s / %s", desc.AccessChannel, desc.AccountKind)
	}
	if desc.StaticCaps.Len() != 10 {
		t.Fatalf("StaticCaps len = %d, want 10 (%v)", desc.StaticCaps.Len(), desc.StaticCaps.Strings())
	}
	if !desc.StaticCaps.Has(capability.RuntimePrivateWeb) {
		t.Fatalf("expected runtime.private_web")
	}
	drv, _ := NewFactory(WithTransport(NewMemoryTransport(time.Now))).NewDriver(context.Background(), provider.AccountConfig{
		AccountID:    "xg-check",
		ProviderType: ProviderType,
		Platform:     Platform,
	}, provider.HostServices{})
	if _, hasAuth := provider.As[provider.AuthPort](drv); hasAuth {
		t.Fatalf("x.guest_web must NOT implement AuthPort")
	}
}

func TestXGuestTCK(t *testing.T) {
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: NewFactory(),
		AccountConfig: provider.AccountConfig{
			AccountID:    "xg-acc-1",
			ProviderType: ProviderType,
			Platform:     Platform,
			WriteEnabled: true,
			Config: map[string]any{
				"use_in_memory_transport": true,
				"watch_users":             []string{"NASA"},
			},
		},
		ContentID: "2137264126087016835",
		ContactID: "11348282",
		Now:       func() time.Time { return now },
	})
}

func TestXGuestHTTPWireTokenRotationAndModes(t *testing.T) {
	var activateCalls atomic.Int32
	var userTweetsCalls atomic.Int32
	var seenOps []string
	var manifestCalls atomic.Int32

	resetEpoch := strconv.FormatInt(time.Date(2026, 12, 28, 4, 10, 0, 0, time.UTC).Unix(), 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/manifest.json":
			manifestCalls.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		case r.URL.Path == "/1.1/guest/activate.json":
			if r.Method != http.MethodPost {
				t.Errorf("activate method = %s, want POST", r.Method)
			}
			n := activateCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"guest_token": "gt-" + strconv.Itoa(int(n))})
		case strings.Contains(r.URL.Path, "/UserByScreenName"):
			seenOps = append(seenOps, "UserByScreenName:"+r.Header.Get("x-guest-token"))
			if r.Header.Get("x-guest-token") == "gt-1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"user": map[string]any{
						"result": map[string]any{
							"rest_id":          "11348282",
							"is_blue_verified": true,
							"core":             map[string]any{"name": "NASA", "screen_name": "NASA"},
							"avatar":           map[string]any{"image_url": "https://pbs.twimg.com/nasa.jpg"},
							"profile_bio":      map[string]any{"description": "Space for everybody"},
						},
					},
				},
			})
		case strings.Contains(r.URL.Path, "/UserOriginalsTimeline"):
			seenOps = append(seenOps, "UserOriginalsTimeline")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"instructions": []any{
						map[string]any{
							"entries": []any{
								map[string]any{
									"content": map[string]any{
										"itemContent": map[string]any{
											"tweet_results": map[string]any{
												"result": map[string]any{
													"__typename": "TweetWithVisibilityResults",
													"tweet": map[string]any{
														"rest_id": "200",
														"legacy": map[string]any{
															"full_text":      "short",
															"created_at":     "Mon Dec 28 03:00:00 +0000 2026",
															"favorite_count": 42,
														},
														"note_tweet": map[string]any{
															"note_tweet_results": map[string]any{
																"result": map[string]any{"text": "full long note text"},
															},
														},
														"core": map[string]any{
															"user_results": map[string]any{
																"result": map[string]any{
																	"rest_id": "11348282",
																	"core":    map[string]any{"name": "NASA", "screen_name": "NASA"},
																},
															},
														},
														"views": map[string]any{"count": "12345"},
													},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			})
		case strings.Contains(r.URL.Path, "/UserTweets"):
			n := userTweetsCalls.Add(1)
			seenOps = append(seenOps, "UserTweets")
			if n == 1 || n == 2 {
				// First two calls return chronological original + retweet + Bottom cursor.
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{
						"instructions": []any{
							map[string]any{
								"entries": []any{
									map[string]any{
										"content": map[string]any{
											"itemContent": map[string]any{
												"tweet_results": map[string]any{
													"result": map[string]any{
														"rest_id": "301",
														"legacy": map[string]any{
															"full_text":  "latest original",
															"created_at": "Mon Dec 28 03:55:00 +0000 2026",
														},
													},
												},
											},
										},
									},
									map[string]any{
										"content": map[string]any{
											"itemContent": map[string]any{
												"tweet_results": map[string]any{
													"result": map[string]any{
														"rest_id": "302",
														"legacy": map[string]any{
															"full_text":               "RT @other: repost",
															"created_at":              "Mon Dec 28 03:50:00 +0000 2026",
															"retweeted_status_result": map[string]any{"result": map[string]any{"rest_id": "99"}},
														},
													},
												},
											},
										},
									},
									map[string]any{
										"content": map[string]any{
											"cursorType": "Bottom",
											"value":      "cursor-bottom-1",
										},
									},
								},
							},
						},
					},
				})
				return
			}
			if n == 3 || n == 4 {
				// HTTP 429 triggers fallback to UserOriginalsTimeline on originals mode.
				w.Header().Set("x-rate-limit-reset", resetEpoch)
				w.Header().Set("x-rate-limit-remaining", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			// GraphQL HTTP 200 error code 88 without data -> ErrRateLimited after rotation.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data":   nil,
				"errors": []map[string]any{{"code": 88, "message": "Rate limit exceeded"}},
			})
		case r.URL.Path == "/media/ok.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("x-media-bytes"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	tr := NewHTTPTransport(Config{
		APIBaseURL: srv.URL,
		WebBaseURL: srv.URL,
		// QueryIDManifestURL intentionally empty -> zero third-party manifest calls.
	}, srv.Client(), func() time.Time { return now })

	ctx := context.Background()
	// First call hits gt-1 -> 401 -> rotates once to gt-2 -> succeeds with 2026 core schema.
	u, err := tr.GetUserByScreenName(ctx, "@NASA")
	if err != nil {
		t.Fatalf("GetUserByScreenName: %v", err)
	}
	if u.ContactID != "11348282" || u.Name != "NASA" || u.Handle != "NASA" || u.Bio != "Space for everybody" {
		t.Fatalf("unexpected user: %+v", u)
	}
	if activateCalls.Load() != 2 {
		t.Fatalf("expected 1 token rotation (2 activate calls), got %d", activateCalls.Load())
	}
	if manifestCalls.Load() != 0 {
		t.Fatalf("expected zero manifest calls when URL unset, got %d", manifestCalls.Load())
	}

	// originals mode uses UserTweets chronologically, filters retweets client-side, and keeps Bottom cursor.
	items, next, err := tr.ListUserTweets(ctx, "NASA", "originals", 10, "")
	if err != nil || len(items) != 1 || items[0].PublicationID != "301" || next != "cursor-bottom-1" {
		t.Fatalf("ListUserTweets originals = %+v next=%q err=%v", items, next, err)
	}

	// all mode keeps retweets.
	allItems, _, err := tr.ListUserTweets(ctx, "NASA", "all", 10, "")
	if err != nil || len(allItems) != 2 {
		t.Fatalf("ListUserTweets all = %+v err=%v", allItems, err)
	}

	// When UserTweets hits 429 on first page in originals mode, fall back to UserOriginalsTimeline.
	fbItems, _, err := tr.ListUserTweets(ctx, "NASA", "originals", 10, "")
	if err != nil || len(fbItems) != 1 || fbItems[0].Body != "full long note text" || fbItems[0].Extras["x.view_count"] != int64(12345) {
		t.Fatalf("ListUserTweets fallback = %+v err=%v", fbItems, err)
	}

	// all mode returns ErrRateLimited on GraphQL HTTP 200 code 88 without data (no fallback).
	_, _, err = tr.ListUserTweets(ctx, "NASA", "all", 10, "")
	if !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("GraphQL code 88 err = %#v, want ErrRateLimited", err)
	}

	// Direct MediaPort unit tests.
	ref, err := tr.ResolveMediaRef(ctx, domain.MediaRef{RemoteURL: srv.URL + "/media/ok.jpg", MimeType: "image/jpeg"})
	if err != nil {
		t.Fatalf("ResolveMediaRef: %v", err)
	}
	rc, meta, err := tr.DownloadMedia(ctx, ref)
	if err != nil {
		t.Fatalf("DownloadMedia: %v", err)
	}
	defer rc.Close()
	gotBytes, _ := io.ReadAll(rc)
	if string(gotBytes) != "x-media-bytes" || meta.SizeBytes != int64(len("x-media-bytes")) {
		t.Fatalf("DownloadMedia got %q meta=%+v", gotBytes, meta)
	}
}

func TestXGuestEndToEndOnPublicationSubscription(t *testing.T) {
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	mem := NewMemoryTransport(func() time.Time { return now })
	ctx := context.Background()

	eng, err := engine.New(engine.Options{SecretBox: security.NewPlaintextBox(),
		Store: memory.New(),
		Now:   func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	if _, err := eng.RegisterProvider(eng.RootScope(), NewFactory(WithTransport(mem))); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	received := make(chan domain.EventEnvelope, 4)
	unsub := event.On(eng.EventBus(), eng.RootScope(), engine.TopicInboundPublication, func(_ context.Context, ev domain.EventEnvelope) error {
		received <- ev
		return nil
	})
	defer unsub()

	// Declarative watch_users works with WriteEnabled: false (read-only account).
	acc, err := eng.CreateAccount(ctx, engine.CreateAccountRequest{
		AccountID:    "x-guest-ro",
		ProviderID:   ProviderType,
		DisplayName:  "X Guest NASA Watcher",
		WriteEnabled: false,
		Config: map[string]any{
			"watch_users":           []string{"@NASA"},
			"poll_interval_seconds": 1,
		},
	})
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := eng.StartAccount(ctx, acc.AccountID); err != nil {
		t.Fatalf("StartAccount: %v", err)
	}
	defer func() { _ = eng.Shutdown(ctx) }()

	// Wait for baseline poll, confirm no pre-existing tweets emitted.
	time.Sleep(50 * time.Millisecond)
	select {
	case ev := <-received:
		t.Fatalf("unexpected baseline inbound publication: %+v", ev)
	default:
	}

	// Seed a new tweet placed AFTER an older pinned tweet at index 0.
	newID := mem.SeedTweet(domain.Publication{
		PublicationID: "2137264126087016999",
		AuthorID:      "11348282",
		AuthorName:    "NASA",
		AuthorHandle:  "NASA",
		Body:          "Live splashdown confirmed!",
		PublishedAt:   now.Add(time.Minute),
	}, true)

	select {
	case ev := <-received:
		if ev.Topic != domain.EventTopicInboundPublication || ev.Publication == nil {
			t.Fatalf("unexpected event: %+v", ev)
		}
		if ev.Publication.PublicationID != newID || ev.Publication.AuthorHandle != "NASA" {
			t.Fatalf("unexpected publication: %+v", ev.Publication)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for TopicInboundPublication after pinned tweet")
	}
}

func TestXGuestDynamicFollowStartsPoller(t *testing.T) {
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	mem := NewMemoryTransport(func() time.Time { return now })
	ctx := context.Background()

	drv, err := NewFactory(WithTransport(mem)).NewDriver(ctx, provider.AccountConfig{
		AccountID:    "xg-dyn",
		ProviderType: ProviderType,
		Platform:     Platform,
		Config: map[string]any{
			"poll_interval_seconds": 1,
		},
	}, provider.HostServices{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	d := drv.(*Driver)
	if err := d.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer d.Stop(ctx)

	d.mu.RLock()
	before := d.pollCancel != nil
	d.mu.RUnlock()
	if before {
		t.Fatal("expected poller inactive when watch_users is empty")
	}
	if _, err := d.HandleSubscription(ctx, provider.HandleSubscriptionRequest{
		Action:    domain.SubscriptionActionFollow,
		TargetRef: "@NASA",
	}); err != nil {
		t.Fatalf("HandleSubscription(follow): %v", err)
	}
	d.mu.RLock()
	after := d.pollCancel != nil
	d.mu.RUnlock()
	if !after {
		t.Fatal("expected HandleSubscription(follow) to start poller when poll_interval_seconds > 0")
	}
}

type aggregateTransport struct {
	Transport
	allFail bool
}

func (t *aggregateTransport) ListUserTweets(_ context.Context, id, _ string, _ int32, _ string) ([]domain.Publication, string, error) {
	if t.allFail || id == "222" {
		return nil, "", domain.ErrRateLimited
	}
	return []domain.Publication{{PublicationID: "test"}}, "", nil
}
func TestAggregatePartialAndAllFailed(t *testing.T) {
	ctx := context.Background()
	tr := &aggregateTransport{Transport: NewMemoryTransport(time.Now)}
	drv, err := NewFactory(WithTransport(tr)).NewDriver(ctx, provider.AccountConfig{AccountID: "test", Config: map[string]any{"watch_users": []string{"111", "222"}}}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer drv.Stop(ctx)
	port, _ := provider.As[provider.FeedPort](drv)
	r, err := port.ListFeed(ctx, provider.ListFeedRequest{})
	if err != nil || !r.Partial || len(r.Items) != 1 || len(r.Failures) != 1 || r.Failures[0].TargetID != "222" {
		t.Fatal(r, err)
	}
	tr.allFail = true
	if _, err = port.ListFeed(ctx, provider.ListFeedRequest{}); !errors.Is(err, domain.ErrRateLimited) {
		t.Fatal(err)
	}
}

func TestXGuestNewReadPortsAndQueryIDOverride(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryTransport(time.Now)
	drv, err := NewFactory(WithTransport(mem)).NewDriver(ctx, provider.AccountConfig{
		AccountID:    "xg-read",
		ProviderType: ProviderType,
		Platform:     Platform,
		Config:       map[string]any{"watch_users": []string{"NASA"}},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer drv.Stop(ctx)

	dir, _ := provider.As[provider.DirectoryPort](drv)
	tgts, err := dir.ListTargets(ctx, provider.ListTargetsRequest{})
	if err != nil || len(tgts.Targets) != 1 || tgts.Targets[0].TargetID != "NASA" {
		t.Fatalf("ListTargets = %+v, err=%v", tgts, err)
	}
	c, err := dir.GetContact(ctx, "11348282")
	if err != nil || c.Handle != "NASA" {
		t.Fatalf("GetContact(rest_id) = %+v, err=%v", c, err)
	}

	eng, _ := provider.As[provider.EngagementPort](drv)
	cmts, err := eng.ListComments(ctx, provider.ListCommentsRequest{ContentID: "2137264126087016835"})
	if err != nil || len(cmts.Comments) == 0 {
		t.Fatalf("ListComments = %+v, err=%v", cmts, err)
	}
	if _, err := eng.ReplyComment(ctx, provider.ReplyCommentRequest{ContentID: "2137264126087016835", Text: "no"}); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("ReplyComment err=%v, want ErrUnsupportedCapability", err)
	}

	feed, _ := provider.As[provider.FeedPort](drv)
	art, err := feed.ReadArticle(ctx, provider.ReadArticleRequest{SourceID: "2137141555320287367"})
	if err != nil || art.Markdown == "" {
		t.Fatalf("ReadArticle = %+v, err=%v", art, err)
	}

	var hitCustomRest, hitCustomDetail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/1.1/guest/activate.json":
			_ = json.NewEncoder(w).Encode(map[string]any{"guest_token": "gt-1"})
		case strings.Contains(r.URL.Path, "/custom-rest/UserByRestId"):
			hitCustomRest.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"user": map[string]any{"result": map[string]any{
				"rest_id": "11348282", "core": map[string]any{"name": "NASA", "screen_name": "NASA"},
			}}}})
		case strings.Contains(r.URL.Path, "/custom-detail/TweetDetail"):
			hitCustomDetail.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"instructions": []any{map[string]any{"entries": []any{
				map[string]any{"content": map[string]any{"itemContent": map[string]any{"tweet_results": map[string]any{"result": map[string]any{
					"rest_id": "7001", "legacy": map[string]any{"full_text": "focal"},
					"article": map[string]any{"article_results": map[string]any{"result": map[string]any{"title": "X Art", "plain_text": "Article body"}}},
				}}}}},
				map[string]any{"content": map[string]any{"itemContent": map[string]any{"tweet_results": map[string]any{"result": map[string]any{
					"rest_id": "7002", "legacy": map[string]any{"full_text": "reply body"},
				}}}}},
			}}}}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	httpDrv, _ := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID:    "xg-http-new",
		ProviderType: ProviderType,
		Platform:     Platform,
		Config: map[string]any{
			"api_base_url": srv.URL,
			"web_base_url": srv.URL,
			"query_ids": map[string]any{
				"UserByRestId": "custom-rest",
				"TweetDetail":  "custom-detail",
			},
		},
	}, provider.HostServices{})
	_ = httpDrv.Start(ctx)
	defer httpDrv.Stop(ctx)

	hDir, _ := provider.As[provider.DirectoryPort](httpDrv)
	if _, err := hDir.GetContact(ctx, "11348282"); err != nil {
		t.Fatalf("HTTP GetContact(rest_id): %v", err)
	}
	hEng, _ := provider.As[provider.EngagementPort](httpDrv)
	if cmts, err := hEng.ListComments(ctx, provider.ListCommentsRequest{ContentID: "7001"}); err != nil || len(cmts.Comments) != 1 || cmts.Comments[0].CommentID != "7002" {
		t.Fatalf("HTTP ListComments = %+v, err=%v", cmts, err)
	}
	hFeed, _ := provider.As[provider.FeedPort](httpDrv)
	if art, err := hFeed.ReadArticle(ctx, provider.ReadArticleRequest{SourceID: "7001"}); err != nil || art.Title != "X Art" {
		t.Fatalf("HTTP ReadArticle = %+v, err=%v", art, err)
	}
	if !hitCustomRest.Load() || !hitCustomDetail.Load() {
		t.Fatalf("expected custom query_ids to be used: rest=%v detail=%v", hitCustomRest.Load(), hitCustomDetail.Load())
	}
}
