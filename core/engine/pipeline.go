package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/event"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

type bytesSeekCloser struct {
	*bytes.Reader
}

func (bytesSeekCloser) Close() error { return nil }

func checked[T any](v T, err error) (T, error) {
	if err != nil {
		return v, domain.NormalizeError(err)
	}
	return v, nil
}

func checkedPair[A, B any](a A, b B, err error) (A, B, error) {
	if err != nil {
		return a, b, domain.NormalizeError(err)
	}
	return a, b, nil
}

type writeSpec[P any, Req any, Res any] struct {
	command    string
	portName   string
	cap        capability.Cap
	extraScope string
	idemKey    string
	purpose    string
	validate   func(Req) error
	getExtras  func(*Req) *domain.Extras
	getMedia   func(*Req) []*domain.MediaRef
	getCover   func(*Req) *domain.MediaRef
	call       func(context.Context, P, Req) (Res, error)
	onSuccess  func(context.Context, domain.Account, Req, Res)
}

func executeRead[P any, Req any, Res any](
	ctx context.Context,
	e *Engine,
	accountID string,
	portName string,
	cap capability.Cap,
	extraScope string,
	req Req,
	validate func(Req) error,
	getExtras func(*Req) *domain.Extras,
	call func(context.Context, P, Req) (Res, error),
) (Res, error) {
	var zero Res
	if validate != nil {
		if err := validate(req); err != nil {
			return zero, err
		}
	}
	if getExtras != nil {
		if ex := getExtras(&req); ex != nil {
			if err := ex.Validate(); err != nil {
				return zero, err
			}
		}
	}
	release, rt, err := e.admitRuntime(ctx, accountID)
	if err != nil {
		return zero, err
	}
	defer release()

	acc, err := e.admitAccountHealth(ctx, accountID, rt, false)
	if err != nil {
		return zero, err
	}
	port, err := requirePort[P](rt, portName)
	if err != nil {
		return zero, err
	}
	if cap == "" {
		return zero, domain.WrapError(domain.ErrUnsupportedCapability, portName+" operation is not supported for this subject")
	}
	if err := e.requireCap(ctx, acc, rt, cap); err != nil {
		return zero, err
	}
	desc := rt.driver.Descriptor()
	if getExtras != nil && extraScope != "" {
		exPtr := getExtras(&req)
		*exPtr = injectExtraDefaults(*exPtr, desc.ExtraSchemas, extraScope)
		if err := validateExtrasForScope(*exPtr, desc.ExtraSchemas, extraScope); err != nil {
			return zero, err
		}
	}
	res, err := call(ctx, port, req)
	if err != nil {
		return zero, domain.NormalizeError(err)
	}
	return res, nil
}

// executeWrite enforces the exact 7-step idempotency-first write pipeline:
//  1. Admission, atomic CapabilityReport, health/SessionTier, WriteEnabled, raw validation.
//  2. 24h IdempotencyStore lookup/CAS on raw caller input (0-lock, 0-upload replay on hit).
//  3. Bucketed TryLockWrite + CoolingDownUntil[bucket] check.
//  4. ExtraSchema.Default injection + TopicHookOutboundCommand Waterfall + revalidation.
//  5. MediaPolicy streaming pre-upload (MediaCacheStore used ONLY when ReusableMediaTTL > 0).
//  6. Domain Port execution.
//  7. Cooldown commit + IdempotencyRecord commit + standardized audit event emission.
func executeWrite[P any, Req any, Res any](
	ctx context.Context,
	e *Engine,
	accountID string,
	req Req,
	spec writeSpec[P, Req, Res],
) (Res, error) {
	var zero Res
	// Step 1: Raw input validation & admission.
	if spec.validate != nil {
		if err := spec.validate(req); err != nil {
			return zero, err
		}
	}
	if spec.getExtras != nil {
		if ex := spec.getExtras(&req); ex != nil {
			if err := ex.Validate(); err != nil {
				return zero, err
			}
		}
	}
	if spec.getMedia != nil {
		for _, m := range spec.getMedia(&req) {
			if m != nil {
				if err := m.Validate(); err != nil {
					return zero, err
				}
			}
		}
	}
	if spec.getCover != nil {
		if cov := spec.getCover(&req); cov != nil {
			if err := cov.Validate(); err != nil {
				return zero, err
			}
		}
	}

	release, rt, err := e.admitRuntime(ctx, accountID)
	if err != nil {
		return zero, err
	}
	defer release()

	acc, err := e.admitAccountHealth(ctx, accountID, rt, true)
	if err != nil {
		return zero, err
	}
	port, err := requirePort[P](rt, spec.portName)
	if err != nil {
		return zero, err
	}
	if spec.cap == "" {
		return zero, domain.WrapError(domain.ErrUnsupportedCapability, spec.command+" is not supported for this subject")
	}
	if err := e.requireCap(ctx, acc, rt, spec.cap); err != nil {
		return zero, err
	}

	bucket := capability.BucketOf(spec.cap)
	rawSnapshot := req

	// Steps 2 & 3: Idempotency CAS on raw caller input, then bucketed cooldown lock.
	return runIdempotent(ctx, e, accountID, spec.command, bucket, spec.idemKey, rawSnapshot, func() (Res, error) {
		desc := rt.driver.Descriptor()

		// Step 4: Inject ExtraSchema.Default + universal Outbound Waterfall Hook + revalidation.
		if spec.getExtras != nil && spec.extraScope != "" {
			exPtr := spec.getExtras(&req)
			*exPtr = injectExtraDefaults(*exPtr, desc.ExtraSchemas, spec.extraScope)
		}
		hookRes, hookErr := event.Waterfall(ctx, e.eventBus, TopicHookOutboundCommand, OutboundCommandHook{
			AccountID: accountID,
			Command:   spec.command,
			Cap:       spec.cap,
			Request:   &req,
		})
		if hookErr != nil {
			return zero, preDispatchError{err: domain.NormalizeError(hookErr)}
		}
		if mutated, ok := hookRes.Request.(*Req); ok && mutated != nil {
			req = *mutated
		}
		if spec.validate != nil {
			if err := spec.validate(req); err != nil {
				return zero, preDispatchError{err: err}
			}
		}
		if spec.getExtras != nil && spec.extraScope != "" {
			if err := validateExtrasForScope(*spec.getExtras(&req), desc.ExtraSchemas, spec.extraScope); err != nil {
				return zero, preDispatchError{err: err}
			}
		}
		if spec.getMedia != nil {
			for _, m := range spec.getMedia(&req) {
				if m != nil {
					if err := m.Validate(); err != nil {
						return zero, preDispatchError{err: err}
					}
				}
			}
		}
		if spec.getCover != nil {
			if cov := spec.getCover(&req); cov != nil {
				if err := cov.Validate(); err != nil {
					return zero, preDispatchError{err: err}
				}
			}
		}

		// Step 5: MediaPolicy streaming pre-upload (only when AutoPreUpload is true).
		if desc.MediaPolicy.AutoPreUpload {
			if spec.getMedia != nil {
				if err := e.preUploadMediaRefs(ctx, accountID, rt, desc.MediaPolicy, spec.purpose, spec.getMedia(&req)); err != nil {
					return zero, preDispatchError{err: err}
				}
			}
			if spec.getCover != nil {
				if cov := spec.getCover(&req); cov != nil {
					if err := e.preUploadMediaRefs(ctx, accountID, rt, desc.MediaPolicy, "thumb", []*domain.MediaRef{cov}); err != nil {
						return zero, preDispatchError{err: err}
					}
				}
			}
		}

		// Step 6: Execute driver port.
		res, callErr := spec.call(ctx, port, req)
		if callErr != nil {
			return zero, domain.NormalizeError(callErr)
		}

		// Step 7: Commit bucketed cooldown & emit audit event.
		e.recordWriteCooldown(ctx, accountID, bucket)
		if spec.onSuccess != nil {
			spec.onSuccess(ctx, acc, req, res)
		}
		return res, nil
	})
}

func (e *Engine) openMediaRef(ctx context.Context, policy provider.MediaPolicy, ref domain.MediaRef) (domain.ReadSeekCloser, domain.BlobMeta, error) {
	if err := ref.Validate(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	maxBytes := policy.MaxUploadBytes
	switch ref.State() {
	case domain.MediaRefStateInline:
		if maxBytes > 0 && int64(len(ref.InlineBytes)) > maxBytes {
			return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrPayloadTooLarge, "inline media exceeds provider max_upload_bytes")
		}
		sum := sha256.Sum256(ref.InlineBytes)
		meta := domain.BlobMeta{
			BlobSHA256: hex.EncodeToString(sum[:]),
			MimeType:   ref.MimeType,
			Filename:   ref.Filename,
			SizeBytes:  int64(len(ref.InlineBytes)),
		}
		return bytesSeekCloser{bytes.NewReader(ref.InlineBytes)}, meta, nil
	case domain.MediaRefStateBlob:
		rc, meta, err := e.store.OpenBlob(ctx, ref.BlobSHA256)
		if err != nil {
			return nil, domain.BlobMeta{}, domain.NormalizeError(err)
		}
		if maxBytes > 0 && meta.SizeBytes > maxBytes {
			_ = rc.Close()
			return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrPayloadTooLarge, "blob media exceeds provider max_upload_bytes")
		}
		if meta.Filename == "" {
			meta.Filename = ref.Filename
		}
		if meta.MimeType == "" {
			meta.MimeType = ref.MimeType
		}
		return rc, meta, nil
	case domain.MediaRefStateRemoteURL:
		data, meta, err := providerkit.FetchSafeURL(ctx, nil, ref.RemoteURL, maxBytes)
		if err != nil {
			return nil, domain.BlobMeta{}, err
		}
		sum := sha256.Sum256(data)
		meta.BlobSHA256 = hex.EncodeToString(sum[:])
		if ref.Filename != "" {
			meta.Filename = ref.Filename
		}
		if ref.MimeType != "" {
			meta.MimeType = ref.MimeType
		}
		return bytesSeekCloser{bytes.NewReader(data)}, meta, nil
	default:
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "media_ref cannot be opened as stream: "+string(ref.State()))
	}
}

func (e *Engine) preUploadMediaRefs(ctx context.Context, accountID string, rt *accountRuntime, policy provider.MediaPolicy, purpose string, refs []*domain.MediaRef) error {
	if len(refs) == 0 {
		return nil
	}
	mediaPort, hasMedia := provider.As[provider.MediaPort](rt.driver)
	if !hasMedia {
		return nil
	}
	e.pruneMediaCache(ctx, e.Now())
	for _, refPtr := range refs {
		if refPtr == nil {
			continue
		}
		ref := *refPtr
		needsUpload := ref.NeedsUpload() || (policy.FetchRemoteURL && ref.State() == domain.MediaRefStateRemoteURL)
		if !needsUpload {
			continue
		}
		digest := ref.BlobSHA256
		if digest == "" && ref.State() == domain.MediaRefStateInline {
			sum := sha256.Sum256(ref.InlineBytes)
			digest = hex.EncodeToString(sum[:])
		}
		if policy.ReusableMediaTTL > 0 && digest != "" {
			if cached, ok, err := e.store.GetCachedMedia(ctx, accountID, purpose, digest, e.Now()); err == nil && ok {
				*refPtr = cached
				continue
			}
		}
		rc, meta, err := e.openMediaRef(ctx, policy, ref)
		if err != nil {
			return err
		}
		uploaded, upErr := mediaPort.UploadMedia(ctx, provider.UploadMediaRequest{
			Reader:  rc,
			Meta:    meta,
			Purpose: purpose,
			Extras:  ref.Extras,
		})
		_ = rc.Close()
		if upErr != nil {
			return domain.NormalizeError(upErr)
		}
		if vErr := uploaded.Validate(); vErr != nil {
			return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("provider %q UploadMedia returned invalid MediaRef: %v", rt.providerType, vErr))
		}
		if len(ref.Extras) > 0 {
			uploaded.Extras = ref.Extras.Merge(uploaded.Extras)
		}
		if uploaded.MimeType == "" {
			uploaded.MimeType = meta.MimeType
		}
		if uploaded.Filename == "" {
			uploaded.Filename = meta.Filename
		}
		if uploaded.Width == 0 {
			uploaded.Width = ref.Width
		}
		if uploaded.Height == 0 {
			uploaded.Height = ref.Height
		}
		if uploaded.DurationMs == 0 {
			uploaded.DurationMs = ref.DurationMs
		}
		if policy.ReusableMediaTTL > 0 && meta.BlobSHA256 != "" {
			_ = e.store.PutCachedMedia(ctx, accountID, purpose, meta.BlobSHA256, uploaded, e.Now().Add(policy.ReusableMediaTTL))
		}
		*refPtr = uploaded
	}
	return nil
}

func (e *Engine) pruneMediaCache(ctx context.Context, now time.Time) {
	due := e.nextCachePrune.Load()
	if due != 0 && now.Unix() < due {
		return
	}
	if e.nextCachePrune.CompareAndSwap(due, now.Add(time.Hour).Unix()) {
		if _, err := e.store.PruneExpiredMediaCache(ctx, now); err != nil {
			e.logger.Warn("media cache pruning failed")
		}
	}
}
