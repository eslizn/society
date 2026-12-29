package mock

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

// -----------------------------------------------------------------------------
// 7. MediaPort
// -----------------------------------------------------------------------------

func (d *Driver) UploadMedia(ctx context.Context, req provider.UploadMediaRequest) (domain.MediaRef, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.MediaRef{}, ctx.Err()
	}
	if err := req.Ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}
	if err := req.Extras.Validate(); err != nil {
		return domain.MediaRef{}, err
	}

	d.mu.Lock()
	if err := d.requireOnlineLocked(); err != nil {
		d.mu.Unlock()
		return domain.MediaRef{}, err
	}
	d.mu.Unlock()

	var data []byte
	meta := domain.BlobMeta{
		MimeType:  req.Ref.MimeType,
		Filename:  req.Ref.Filename,
		AccountID: d.cfg.AccountID,
		CreatedAt: d.now(),
	}

	switch req.Ref.State() {
	case domain.MediaRefStateInline:
		data = slices.Clone(req.Ref.InlineBytes)
	case domain.MediaRefStateBlob:
		d.mu.RLock()
		it, ok := d.media[req.Ref.BlobSHA256]
		d.mu.RUnlock()
		if ok {
			data = slices.Clone(it.data)
			meta = it.meta
		} else if d.host.ResolveBlob != nil {
			resolvedData, resolvedMeta, err := d.host.ResolveBlob(ctx, req.Ref.BlobSHA256)
			if err != nil {
				return domain.MediaRef{}, domain.NormalizeError(err)
			}
			data = resolvedData
			meta = resolvedMeta
		} else {
			return domain.MediaRef{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("blob %q not found", req.Ref.BlobSHA256))
		}
	case domain.MediaRefStateRemoteURL:
		data = []byte("remote:" + req.Ref.RemoteURL)
		if meta.MimeType == "" {
			meta.MimeType = "application/octet-stream"
		}
	}

	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	meta.BlobSHA256 = digest
	meta.SizeBytes = int64(len(data))

	if d.host.StoreBlob != nil {
		if stored, err := d.host.StoreBlob(ctx, meta, data); err == nil {
			meta = stored
		}
	}

	d.mu.Lock()
	mediaID := d.nextID("media")
	d.media[digest] = mediaItem{meta: meta, data: data}
	d.mu.Unlock()

	extras := req.Ref.Extras.Merge(req.Extras)
	if extras == nil {
		extras = make(domain.Extras)
	}
	extras["mock.media_id"] = mediaID
	if req.Purpose != "" {
		extras["mock.purpose"] = req.Purpose
	}

	return domain.MediaRef{
		BlobSHA256: digest,
		MimeType:   meta.MimeType,
		Filename:   meta.Filename,
		SizeBytes:  meta.SizeBytes,
		Width:      req.Ref.Width,
		Height:     req.Ref.Height,
		DurationMs: req.Ref.DurationMs,
		Extras:     extras,
	}, nil
}

func (d *Driver) DownloadMedia(ctx context.Context, ref domain.MediaRef) (io.ReadCloser, domain.BlobMeta, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, domain.BlobMeta{}, ctx.Err()
	}
	if err := ref.Validate(); err != nil {
		return nil, domain.BlobMeta{}, err
	}

	d.mu.RLock()
	if err := d.requireOnlineLocked(); err != nil {
		d.mu.RUnlock()
		return nil, domain.BlobMeta{}, err
	}
	switch ref.State() {
	case domain.MediaRefStateBlob:
		it, ok := d.media[strings.ToLower(ref.BlobSHA256)]
		d.mu.RUnlock()
		if ok {
			return io.NopCloser(bytes.NewReader(it.data)), it.meta, nil
		}
		if d.host.ResolveBlob != nil {
			data, meta, err := d.host.ResolveBlob(ctx, ref.BlobSHA256)
			if err != nil {
				return nil, domain.BlobMeta{}, domain.NormalizeError(err)
			}
			return io.NopCloser(bytes.NewReader(data)), meta, nil
		}
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("media blob %q not found", ref.BlobSHA256))
	case domain.MediaRefStateInline:
		d.mu.RUnlock()
		sum := sha256.Sum256(ref.InlineBytes)
		meta := domain.BlobMeta{
			BlobSHA256: hex.EncodeToString(sum[:]),
			MimeType:   ref.MimeType,
			Filename:   ref.Filename,
			SizeBytes:  int64(len(ref.InlineBytes)),
			AccountID:  d.cfg.AccountID,
			CreatedAt:  d.now(),
		}
		return io.NopCloser(bytes.NewReader(slices.Clone(ref.InlineBytes))), meta, nil
	case domain.MediaRefStateRemoteURL:
		d.mu.RUnlock()
		data := []byte("remote:" + ref.RemoteURL)
		sum := sha256.Sum256(data)
		meta := domain.BlobMeta{
			BlobSHA256: hex.EncodeToString(sum[:]),
			MimeType:   ref.MimeType,
			Filename:   ref.Filename,
			SizeBytes:  int64(len(data)),
			AccountID:  d.cfg.AccountID,
			CreatedAt:  d.now(),
		}
		return io.NopCloser(bytes.NewReader(data)), meta, nil
	default:
		d.mu.RUnlock()
		return nil, domain.BlobMeta{}, domain.WrapError(domain.ErrInvalidArgument, "empty media_ref")
	}
}

func (d *Driver) ResolveMediaRef(ctx context.Context, ref domain.MediaRef) (domain.MediaRef, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.MediaRef{}, ctx.Err()
	}
	if err := ref.Validate(); err != nil {
		return domain.MediaRef{}, err
	}

	d.mu.RLock()
	if err := d.requireOnlineLocked(); err != nil {
		d.mu.RUnlock()
		return domain.MediaRef{}, err
	}
	if ref.State() == domain.MediaRefStateBlob {
		it, ok := d.media[strings.ToLower(ref.BlobSHA256)]
		d.mu.RUnlock()
		if ok {
			out := ref.Clone()
			out.BlobSHA256 = it.meta.BlobSHA256
			out.SizeBytes = it.meta.SizeBytes
			if out.MimeType == "" {
				out.MimeType = it.meta.MimeType
			}
			if out.Filename == "" {
				out.Filename = it.meta.Filename
			}
			return out, nil
		}
		if d.host.ResolveBlob != nil {
			_, meta, err := d.host.ResolveBlob(ctx, ref.BlobSHA256)
			if err != nil {
				return domain.MediaRef{}, domain.NormalizeError(err)
			}
			out := ref.Clone()
			out.SizeBytes = meta.SizeBytes
			if out.MimeType == "" {
				out.MimeType = meta.MimeType
			}
			if out.Filename == "" {
				out.Filename = meta.Filename
			}
			return out, nil
		}
		return domain.MediaRef{}, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("media blob %q not found", ref.BlobSHA256))
	}
	d.mu.RUnlock()
	return ref.Clone(), nil
}

// -----------------------------------------------------------------------------
// 8. AnalyticsPort
// -----------------------------------------------------------------------------

func (d *Driver) GetAccountMetrics(ctx context.Context, req provider.GetAccountMetricsRequest) (domain.MetricSnapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.MetricSnapshot{}, ctx.Err()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.MetricSnapshot{}, err
	}

	var totalMessages float64
	for _, list := range d.messages {
		totalMessages += float64(len(list))
	}
	allCounters := map[string]float64{
		"messages_total":     totalMessages,
		"targets_total":      float64(len(d.targets)),
		"contacts_total":     float64(len(d.contacts)),
		"publications_total": float64(len(d.publications)),
		"comments_total":     float64(len(d.comments)),
		"followers_total":    100 + float64(len(d.contacts)),
	}
	counters := filterCounters(allCounters, req.MetricNames)
	now := d.now()
	series := make([]domain.MetricSeries, 0, len(counters))
	keys := make([]string, 0, len(counters))
	for k := range counters {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		series = append(series, domain.MetricSeries{
			Name: k,
			Unit: "count",
			Points: []domain.MetricPoint{
				{Timestamp: now, Value: counters[k]},
			},
		})
	}
	return domain.MetricSnapshot{
		SubjectID:  d.cfg.AccountID,
		AccountID:  d.cfg.AccountID,
		Platform:   d.desc.Platform,
		CapturedAt: now,
		Counters:   counters,
		Series:     series,
	}, nil
}

func (d *Driver) GetContentMetrics(ctx context.Context, req provider.GetContentMetricsRequest) (domain.MetricSnapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return domain.MetricSnapshot{}, ctx.Err()
	}
	if req.ContentID == "" {
		return domain.MetricSnapshot{}, domain.WrapError(domain.ErrInvalidArgument, "content_id must not be empty")
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.requireOnlineLocked(); err != nil {
		return domain.MetricSnapshot{}, err
	}

	var commentsCount float64
	for _, c := range d.comments {
		if c.ContentID == req.ContentID {
			commentsCount++
		}
	}
	var reactionsCount float64
	for rk, active := range d.reactions {
		if active && rk.subjectID == req.ContentID {
			reactionsCount++
		}
	}
	allCounters := map[string]float64{
		"impressions": 250,
		"views":       120,
		"comments":    commentsCount,
		"reactions":   reactionsCount,
	}
	counters := filterCounters(allCounters, req.MetricNames)
	now := d.now()
	return domain.MetricSnapshot{
		SubjectID:  req.ContentID,
		AccountID:  d.cfg.AccountID,
		Platform:   d.desc.Platform,
		CapturedAt: now,
		Counters:   counters,
		Series: []domain.MetricSeries{
			{
				Name: "views",
				Unit: "count",
				Points: []domain.MetricPoint{
					{Timestamp: now, Value: allCounters["views"]},
				},
			},
		},
	}, nil
}

func filterCounters(all map[string]float64, names []string) map[string]float64 {
	if len(names) == 0 {
		out := make(map[string]float64, len(all))
		for k, v := range all {
			out[k] = v
		}
		return out
	}
	out := make(map[string]float64, len(names))
	for _, n := range names {
		if v, ok := all[n]; ok {
			out[n] = v
		}
	}
	return out
}
