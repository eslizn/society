package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// MediaPort & Hub Blob Relay helpers
// -----------------------------------------------------------------------------

// UploadMedia uploads media to a platform via the account's MediaPort.
func (e *Engine) UploadMedia(ctx context.Context, accountID string, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if err := req.Ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	release, _, rt, err := e.beginStagingWrite(ctx, accountID)
	if err != nil {
		return domain.MediaRef{}, err
	}
	defer release()

	port, err := requirePort[provider.MediaPort](ctx, rt.driver, "MediaPort", capability.MediaUpload)
	if err != nil {
		return domain.MediaRef{}, err
	}
	if err := validateExtrasForScope(req.Extras, rt.driver.Descriptor().ExtraSchemas, "media"); err != nil {
		return domain.MediaRef{}, err
	}
	ref, err := port.UploadMedia(ctx, req)
	if err != nil {
		return domain.MediaRef{}, domain.NormalizeError(err)
	}
	return ref, nil
}

// DownloadMedia downloads media from a platform via the account's MediaPort (read-only).
func (e *Engine) DownloadMedia(ctx context.Context, accountID string, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if err := ref.Validate(); err != nil {
		return nil, domain.BlobMeta{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	defer release()

	port, err := requirePort[provider.MediaPort](ctx, rt.driver, "MediaPort", capability.MediaDownload)
	if err != nil {
		return nil, domain.BlobMeta{}, err
	}
	return checkedPair(port.DownloadMedia(ctx, ref))
}

// ResolveMediaRef resolves a platform MediaRef (read-only).
func (e *Engine) ResolveMediaRef(ctx context.Context, accountID string, ref domain.MediaRef) (domain.MediaRef, error) {
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.MediaRef{}, err
	}
	defer release()

	port, err := requirePort[provider.MediaPort](ctx, rt.driver, "MediaPort", capability.MediaDownload)
	if err != nil {
		return domain.MediaRef{}, err
	}
	return checked(port.ResolveMediaRef(ctx, ref))
}

// UploadBlob stores a content-addressed blob in the hub's BlobStore, computing
// its SHA-256 digest and verifying any caller-supplied expected digest.
func (e *Engine) UploadBlob(ctx context.Context, meta domain.BlobMeta, data []byte) (domain.BlobMeta, bool, error) {
	if err := meta.Extras.Validate(); err != nil {
		return domain.BlobMeta{}, false, err
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	if meta.BlobSHA256 != "" && meta.BlobSHA256 != digest {
		return domain.BlobMeta{}, false, domain.WrapError(
			domain.ErrInvalidArgument,
			fmt.Sprintf("blob SHA-256 mismatch: expected %s, got %s", meta.BlobSHA256, digest),
		)
	}
	meta.BlobSHA256 = digest
	meta.SizeBytes = int64(len(data))
	if meta.CreatedAt.IsZero() {
		meta.CreatedAt = e.Now()
	}
	return checkedPair(e.store.PutBlob(ctx, meta, data))
}

// DownloadBlob retrieves a stored blob stream and metadata by SHA-256 digest.
func (e *Engine) DownloadBlob(ctx context.Context, digest string) (io.ReadCloser, domain.BlobMeta, error) {
	return checkedPair(e.store.GetBlob(ctx, digest))
}

// GetBlobMeta retrieves metadata for a stored blob without reading its bytes.
func (e *Engine) GetBlobMeta(ctx context.Context, digest string) (domain.BlobMeta, error) {
	return checked(e.store.GetBlobMeta(ctx, digest))
}

// CreateSignedMediaURL verifies that the blob exists and mints an HMAC-SHA256
// signed download URL at <BaseURL>/media/signed/{token}.
func (e *Engine) CreateSignedMediaURL(ctx context.Context, digest string, ttl time.Duration) (string, time.Time, error) {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	if _, err := e.store.GetBlobMeta(ctx, digest); err != nil {
		return "", time.Time{}, domain.NormalizeError(err)
	}
	now := e.Now()
	token := e.mediaSigner.Sign(digest, ttl, now)
	expiresAt := now.Add(ttl)
	path := "/media/signed/" + token
	if e.baseURL != "" {
		return e.baseURL + path, expiresAt, nil
	}
	return path, expiresAt, nil
}

// VerifySignedMediaToken validates an HMAC-SHA256 media token using the engine's clock.
func (e *Engine) VerifySignedMediaToken(token string) (string, error) {
	digest, err := e.mediaSigner.Verify(token, e.Now())
	if err != nil {
		return "", domain.WrapError(domain.ErrPermissionDenied, "invalid or expired media token")
	}
	return digest, nil
}

// -----------------------------------------------------------------------------
// AnalyticsPort dispatch
// -----------------------------------------------------------------------------

// GetAccountMetrics retrieves account-level analytics (read-only).
func (e *Engine) GetAccountMetrics(ctx context.Context, accountID string, req provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	defer release()

	port, err := requirePort[provider.AnalyticsPort](ctx, rt.driver, "AnalyticsPort", capability.AnalyticsAccount)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	return checked(port.GetAccountMetrics(ctx, req))
}

// GetContentMetrics retrieves content-level analytics (read-only).
func (e *Engine) GetContentMetrics(ctx context.Context, accountID string, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	release, _, rt, err := e.beginOp(ctx, accountID, false)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	defer release()

	port, err := requirePort[provider.AnalyticsPort](ctx, rt.driver, "AnalyticsPort", capability.AnalyticsContent)
	if err != nil {
		return domain.MetricSnapshot{}, err
	}
	return checked(port.GetContentMetrics(ctx, req))
}

func readAllLimit(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, domain.NormalizeError(err)
	}
	if int64(len(data)) > limit {
		return nil, domain.WrapError(domain.ErrPayloadTooLarge, "blob exceeds read limit")
	}
	return data, nil
}
