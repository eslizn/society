package societytest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 12. FeedSuite
// -----------------------------------------------------------------------------

// RunFeedSuite validates FeedPort operations gated by active capabilities.
func RunFeedSuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	opts = opts.normalized()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	drv, cleanup := startDriverOnline(t, ctx, opts)
	defer cleanup()

	port, ok := provider.As[provider.FeedPort](drv)
	if !ok {
		t.Fatalf("driver does not implement FeedPort")
	}
	caps := drv.ResolveCapabilities(ctx)

	var firstItemID string
	if caps.Has(capability.FeedRead) {
		res, err := port.ListFeed(ctx, provider.ListFeedRequest{PageSize: 10})
		if err != nil {
			t.Fatalf("ListFeed: %v", err)
		}
		if res.Partial != (len(res.Failures) > 0) {
			t.Fatal("ListFeed: Partial must match Failures")
		}
		for _, failure := range res.Failures {
			if failure.TargetID == "" || failure.Code == "" || failure.Message == "" {
				t.Fatal("ListFeed: incomplete failure metadata")
			}
		}
		if len(res.Items) > 0 {
			firstItemID = res.Items[0].PublicationID
			if _, err := port.GetFeedItem(ctx, provider.GetFeedItemRequest{ItemID: firstItemID}); err != nil {
				t.Fatalf("GetFeedItem(%s): %v", firstItemID, err)
			}
		}
	}
	if caps.Has(capability.FeedPin) && firstItemID != "" {
		if _, err := port.PinFeedItem(ctx, provider.PinFeedItemRequest{ItemID: firstItemID, Pinned: true}); err != nil {
			t.Fatalf("PinFeedItem: %v", err)
		}
	}
	if caps.Has(capability.FeedArticleRead) {
		srcID := firstItemID
		srcKind := "moment"
		if srcID == "" {
			srcID = "msg-article-1"
			srcKind = "message"
		}
		art, err := port.ReadArticle(ctx, provider.ReadArticleRequest{SourceKind: srcKind, SourceID: srcID})
		if err != nil {
			t.Fatalf("ReadArticle: %v", err)
		}
		if art.Title == "" && art.Markdown == "" {
			t.Fatalf("ReadArticle returned empty article: %+v", art)
		}
	}
	var subID string
	if caps.Has(capability.SubscriptionRead) {
		res, err := port.ListSubscriptions(ctx, provider.ListSubscriptionsRequest{PageSize: 10})
		if err != nil {
			t.Fatalf("ListSubscriptions: %v", err)
		}
		if len(res.Subscriptions) > 0 {
			subID = res.Subscriptions[0].SubscriptionID
		}
	}
	if caps.Has(capability.SubscriptionWrite) && subID != "" {
		hr, err := port.HandleSubscription(ctx, provider.HandleSubscriptionRequest{
			SubscriptionID: subID,
			Action:         domain.SubscriptionActionStar,
		})
		if errors.Is(err, domain.ErrUnsupportedCapability) {
			if hr, err = port.HandleSubscription(ctx, provider.HandleSubscriptionRequest{
				SubscriptionID: subID,
				Action:         domain.SubscriptionActionFollow,
			}); err != nil || !hr.Handled {
				t.Fatalf("HandleSubscription(follow): %+v err=%v", hr, err)
			}
			if hr, err = port.HandleSubscription(ctx, provider.HandleSubscriptionRequest{
				SubscriptionID: subID,
				Action:         domain.SubscriptionActionUnfollow,
			}); err != nil || !hr.Handled {
				t.Fatalf("HandleSubscription(unfollow): %+v err=%v", hr, err)
			}
		} else if err != nil || !hr.Handled {
			t.Fatalf("HandleSubscription: %+v err=%v", hr, err)
		}
	}
}

// -----------------------------------------------------------------------------
// 13. CollectionSuite
// -----------------------------------------------------------------------------

// RunCollectionSuite validates CollectionPort CRUD and tag listing.
func RunCollectionSuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	opts = opts.normalized()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	drv, cleanup := startDriverOnline(t, ctx, opts)
	defer cleanup()

	port, ok := provider.As[provider.CollectionPort](drv)
	if !ok {
		t.Fatalf("driver does not implement CollectionPort")
	}
	caps := drv.ResolveCapabilities(ctx)

	var createdID string
	if caps.Has(capability.CollectionWrite) {
		item, err := port.SaveCollection(ctx, provider.SaveCollectionRequest{
			Kind:  "note",
			Title: "TCK Note",
			Text:  "Saved during TCK",
			Tags:  []string{"tck"},
		})
		if err != nil {
			t.Fatalf("SaveCollection: %v", err)
		}
		if item.ItemID == "" {
			t.Fatalf("SaveCollection returned empty ItemID: %+v", item)
		}
		createdID = item.ItemID
	}
	if caps.Has(capability.CollectionRead) {
		list, err := port.ListCollections(ctx, provider.ListCollectionsRequest{PageSize: 20})
		if err != nil {
			t.Fatalf("ListCollections: %v", err)
		}
		if createdID != "" {
			got, err := port.GetCollection(ctx, createdID)
			if err != nil {
				t.Fatalf("GetCollection(%s): %v", createdID, err)
			}
			if got.ItemID != createdID {
				t.Fatalf("GetCollection ID mismatch: got %q want %q", got.ItemID, createdID)
			}
		} else if len(list.Items) > 0 {
			if _, err := port.GetCollection(ctx, list.Items[0].ItemID); err != nil {
				t.Fatalf("GetCollection: %v", err)
			}
		}
		if _, err := port.ListCollectionTags(ctx); err != nil {
			t.Fatalf("ListCollectionTags: %v", err)
		}
	}
	if caps.Has(capability.CollectionWrite) && createdID != "" {
		updatedText := "Updated during TCK"
		starred := true
		if _, err := port.UpdateCollection(ctx, provider.UpdateCollectionRequest{
			ItemID:  createdID,
			Text:    &updatedText,
			AddTags: []string{"updated"},
			Starred: &starred,
		}); err != nil && !errors.Is(err, domain.ErrUnsupportedCapability) {
			t.Fatalf("UpdateCollection: %v", err)
		}
		if err := port.DeleteCollection(ctx, createdID); err != nil {
			t.Fatalf("DeleteCollection: %v", err)
		}
	}
}

// -----------------------------------------------------------------------------
// 14. PaymentSuite
// -----------------------------------------------------------------------------

// RunPaymentSuite validates PaymentPort inspection and confirmation/action validation.
func RunPaymentSuite(t *testing.T, opts TCKOptions) {
	t.Helper()
	opts = opts.normalized()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	drv, cleanup := startDriverOnline(t, ctx, opts)
	defer cleanup()

	port, ok := provider.As[provider.PaymentPort](drv)
	if !ok {
		t.Fatalf("driver does not implement PaymentPort")
	}
	caps := drv.ResolveCapabilities(ctx)

	var firstPay domain.PaymentItem
	if caps.Has(capability.PaymentRead) {
		res, err := port.ListPayments(ctx, provider.ListPaymentsRequest{PageSize: 10})
		if err != nil {
			t.Fatalf("ListPayments: %v", err)
		}
		if len(res.Items) > 0 {
			firstPay = res.Items[0]
			got, err := port.GetPayment(ctx, provider.GetPaymentRequest{
				PaymentID: firstPay.PaymentID,
				MessageID: firstPay.MessageID,
			})
			if err != nil {
				t.Fatalf("GetPayment: %v", err)
			}
			if got.PaymentID == "" && got.MessageID == "" {
				t.Fatalf("GetPayment returned empty identifiers: %+v", got)
			}
		}
	}
	if caps.Has(capability.PaymentAct) {
		if _, err := port.HandlePayment(ctx, provider.HandlePaymentRequest{
			PaymentID: firstPay.PaymentID,
			MessageID: firstPay.MessageID,
			Action:    domain.PaymentActionAcceptTransfer,
			Confirm:   false,
		}); !errors.Is(err, domain.ErrInvalidArgument) {
			t.Fatalf("HandlePayment(confirm=false) err=%v, want ErrInvalidArgument", err)
		}
		if _, err := port.HandlePayment(ctx, provider.HandlePaymentRequest{
			PaymentID: firstPay.PaymentID,
			MessageID: firstPay.MessageID,
			Action:    domain.PaymentAction("invalid_action"),
			Confirm:   true,
		}); !errors.Is(err, domain.ErrInvalidArgument) {
			t.Fatalf("HandlePayment(invalid action) err=%v, want ErrInvalidArgument", err)
		}
		if firstPay.PaymentID != "" || firstPay.MessageID != "" {
			action := domain.PaymentActionAcceptTransfer
			if firstPay.Kind == "red_packet" {
				action = domain.PaymentActionOpenRedPacket
			}
			res, err := port.HandlePayment(ctx, provider.HandlePaymentRequest{
				PaymentID: firstPay.PaymentID,
				MessageID: firstPay.MessageID,
				Action:    action,
				Confirm:   true,
			})
			if err != nil {
				t.Fatalf("HandlePayment(confirm=true): %v", err)
			}
			if res.Action != action {
				t.Fatalf("HandlePayment action mismatch: got %q want %q", res.Action, action)
			}
		}
	}
}
