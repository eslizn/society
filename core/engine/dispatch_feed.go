package engine

import (
	"context"
	"fmt"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// FeedPort dispatch
// -----------------------------------------------------------------------------

// ListFeed lists social feed posts, author albums, or article feeds (read-only).
func (e *Engine) ListFeed(ctx context.Context, accountID string, req provider.ListFeedRequest) (provider.ListFeedResult, error) {
	if err := req.Extras.Validate(); err != nil {
		return provider.ListFeedResult{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return provider.ListFeedResult{}, err
	}
	defer release()

	port, err := requirePort[provider.FeedPort](ctx, rt.driver, "FeedPort", capability.FeedRead)
	if err != nil {
		return provider.ListFeedResult{}, err
	}
	return checked(port.ListFeed(ctx, req))
}

// GetFeedItem retrieves a single feed post by ID (read-only).
func (e *Engine) GetFeedItem(ctx context.Context, accountID string, req provider.GetFeedItemRequest) (domain.Publication, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.Publication{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.Publication{}, err
	}
	defer release()

	port, err := requirePort[provider.FeedPort](ctx, rt.driver, "FeedPort", capability.FeedRead)
	if err != nil {
		return domain.Publication{}, err
	}
	return checked(port.GetFeedItem(ctx, req))
}

// PinFeedItem pins or unpins one of the account's own feed posts.
func (e *Engine) PinFeedItem(ctx context.Context, accountID string, req provider.PinFeedItemRequest) (domain.Publication, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.Publication{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return domain.Publication{}, err
	}
	defer release()

	port, err := requirePort[provider.FeedPort](ctx, rt.driver, "FeedPort", capability.FeedPin)
	if err != nil {
		return domain.Publication{}, err
	}
	pub, err := port.PinFeedItem(ctx, req)
	if err != nil {
		return domain.Publication{}, domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return pub, nil
}

// ReadArticle extracts a linked article as Markdown (read-only).
func (e *Engine) ReadArticle(ctx context.Context, accountID string, req provider.ReadArticleRequest) (domain.ArticleContent, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.ArticleContent{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.ArticleContent{}, err
	}
	defer release()

	port, err := requirePort[provider.FeedPort](ctx, rt.driver, "FeedPort", capability.FeedArticleRead)
	if err != nil {
		return domain.ArticleContent{}, err
	}
	return checked(port.ReadArticle(ctx, req))
}

// ListSubscriptions lists or searches followed subscriptions/official accounts (read-only).
func (e *Engine) ListSubscriptions(ctx context.Context, accountID string, req provider.ListSubscriptionsRequest) (provider.ListSubscriptionsResult, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return provider.ListSubscriptionsResult{}, err
	}
	defer release()

	port, err := requirePort[provider.FeedPort](ctx, rt.driver, "FeedPort", capability.SubscriptionRead)
	if err != nil {
		return provider.ListSubscriptionsResult{}, err
	}
	return checked(port.ListSubscriptions(ctx, req))
}

// HandleSubscription follows, unfollows, stars/unstars, or clicks a menu button with idempotency protection.
func (e *Engine) HandleSubscription(ctx context.Context, accountID string, req provider.HandleSubscriptionRequest) (provider.HandleSubscriptionResult, error) {
	if err := req.Extras.Validate(); err != nil {
		return provider.HandleSubscriptionResult{}, err
	}
	if !req.Action.Valid() {
		return provider.HandleSubscriptionResult{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid subscription action %q", req.Action))
	}
	release, _, rt, err := e.beginKeyedWrite(ctx, accountID)
	if err != nil {
		return provider.HandleSubscriptionResult{}, err
	}
	defer release()

	port, err := requirePort[provider.FeedPort](ctx, rt.driver, "FeedPort", capability.SubscriptionWrite)
	if err != nil {
		return provider.HandleSubscriptionResult{}, err
	}
	return runIdempotent(ctx, e, accountID, "HandleSubscription", req.IdempotencyKey, req, func() (provider.HandleSubscriptionResult, error) {
		res, err := port.HandleSubscription(ctx, req)
		if err != nil {
			return provider.HandleSubscriptionResult{}, domain.NormalizeError(err)
		}
		e.recordWriteCooldown(ctx, accountID)
		return res, nil
	})
}

// -----------------------------------------------------------------------------
// CollectionPort dispatch
// -----------------------------------------------------------------------------

// ListCollections lists or searches saved favorites/bookmarks/notes (read-only).
func (e *Engine) ListCollections(ctx context.Context, accountID string, req provider.ListCollectionsRequest) (provider.ListCollectionsResult, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return provider.ListCollectionsResult{}, err
	}
	defer release()

	port, err := requirePort[provider.CollectionPort](ctx, rt.driver, "CollectionPort", capability.CollectionRead)
	if err != nil {
		return provider.ListCollectionsResult{}, err
	}
	return checked(port.ListCollections(ctx, req))
}

// GetCollection retrieves a single collection item by ID (read-only).
func (e *Engine) GetCollection(ctx context.Context, accountID, itemID string) (domain.CollectionItem, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	defer release()

	port, err := requirePort[provider.CollectionPort](ctx, rt.driver, "CollectionPort", capability.CollectionRead)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	return checked(port.GetCollection(ctx, itemID))
}

// SaveCollection saves a message, text snippet, or rich note with idempotency protection.
func (e *Engine) SaveCollection(ctx context.Context, accountID string, req provider.SaveCollectionRequest) (domain.CollectionItem, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.CollectionItem{}, err
	}
	if err := validateMediaRefs(req.Media, nil); err != nil {
		return domain.CollectionItem{}, err
	}
	release, _, rt, err := e.beginKeyedWrite(ctx, accountID)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	defer release()

	port, err := requirePort[provider.CollectionPort](ctx, rt.driver, "CollectionPort", capability.CollectionWrite)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "collection"); err != nil {
		return domain.CollectionItem{}, err
	}
	return runIdempotent(ctx, e, accountID, "SaveCollection", req.IdempotencyKey, req, func() (domain.CollectionItem, error) {
		item, err := port.SaveCollection(ctx, req)
		if err != nil {
			return domain.CollectionItem{}, domain.NormalizeError(err)
		}
		e.recordWriteCooldown(ctx, accountID)
		return item, nil
	})
}

// UpdateCollection updates a note body, tags, or star state on a collection item.
func (e *Engine) UpdateCollection(ctx context.Context, accountID string, req provider.UpdateCollectionRequest) (domain.CollectionItem, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.CollectionItem{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	defer release()

	port, err := requirePort[provider.CollectionPort](ctx, rt.driver, "CollectionPort", capability.CollectionWrite)
	if err != nil {
		return domain.CollectionItem{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "collection"); err != nil {
		return domain.CollectionItem{}, err
	}
	item, err := port.UpdateCollection(ctx, req)
	if err != nil {
		return domain.CollectionItem{}, domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return item, nil
}

// DeleteCollection removes a saved collection item.
func (e *Engine) DeleteCollection(ctx context.Context, accountID, itemID string) error {
	release, _, rt, err := e.beginOp(ctx, accountID, true)
	if err != nil {
		return err
	}
	defer release()

	port, err := requirePort[provider.CollectionPort](ctx, rt.driver, "CollectionPort", capability.CollectionWrite)
	if err != nil {
		return err
	}
	if err := port.DeleteCollection(ctx, itemID); err != nil {
		return domain.NormalizeError(err)
	}
	e.recordWriteCooldown(ctx, accountID)
	return nil
}

// ListCollectionTags lists tags applied to collection items (read-only).
func (e *Engine) ListCollectionTags(ctx context.Context, accountID string) ([]domain.CollectionTag, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return nil, err
	}
	defer release()

	port, err := requirePort[provider.CollectionPort](ctx, rt.driver, "CollectionPort", capability.CollectionRead)
	if err != nil {
		return nil, err
	}
	return checked(port.ListCollectionTags(ctx))
}

// -----------------------------------------------------------------------------
// PaymentPort dispatch
// -----------------------------------------------------------------------------

// ListPayments lists pending transfers or payment records (read-only).
func (e *Engine) ListPayments(ctx context.Context, accountID string, req provider.ListPaymentsRequest) (provider.ListPaymentsResult, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return provider.ListPaymentsResult{}, err
	}
	defer release()

	port, err := requirePort[provider.PaymentPort](ctx, rt.driver, "PaymentPort", capability.PaymentRead)
	if err != nil {
		return provider.ListPaymentsResult{}, err
	}
	return checked(port.ListPayments(ctx, req))
}

// GetPayment inspects a transfer or red-packet status without moving funds (read-only).
func (e *Engine) GetPayment(ctx context.Context, accountID string, req provider.GetPaymentRequest) (domain.PaymentItem, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.PaymentItem{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.PaymentItem{}, err
	}
	defer release()

	port, err := requirePort[provider.PaymentPort](ctx, rt.driver, "PaymentPort", capability.PaymentRead)
	if err != nil {
		return domain.PaymentItem{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "payment"); err != nil {
		return domain.PaymentItem{}, err
	}
	return checked(port.GetPayment(ctx, req))
}

// HandlePayment executes a financial action with explicit confirmation, WriteEnabled,
// PaymentAct capability, and 24h idempotency protection.
func (e *Engine) HandlePayment(ctx context.Context, accountID string, req provider.HandlePaymentRequest) (domain.PaymentActionResult, error) {
	if err := req.Extras.Validate(); err != nil {
		return domain.PaymentActionResult{}, err
	}
	if !req.Action.Valid() {
		return domain.PaymentActionResult{}, domain.WrapError(
			domain.ErrInvalidArgument,
			fmt.Sprintf("invalid payment action %q", req.Action),
		)
	}
	if !req.Confirm {
		return domain.PaymentActionResult{}, domain.WrapError(
			domain.ErrInvalidArgument,
			"HandlePayment requires confirm=true before executing financial actions",
			domain.WithRemediation("Set confirm=true explicitly after user/policy approval before invoking HandlePayment."),
		)
	}
	release, _, rt, err := e.beginKeyedWrite(ctx, accountID)
	if err != nil {
		return domain.PaymentActionResult{}, err
	}
	defer release()

	port, err := requirePort[provider.PaymentPort](ctx, rt.driver, "PaymentPort", capability.PaymentAct)
	if err != nil {
		return domain.PaymentActionResult{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "payment"); err != nil {
		return domain.PaymentActionResult{}, err
	}
	return runIdempotent(ctx, e, accountID, "HandlePayment", req.IdempotencyKey, req, func() (domain.PaymentActionResult, error) {
		res, err := port.HandlePayment(ctx, req)
		if err != nil {
			return domain.PaymentActionResult{}, domain.NormalizeError(err)
		}
		e.recordWriteCooldown(ctx, accountID)
		return res, nil
	})
}
