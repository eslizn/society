package connectrpc

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/argos-io/argos/core/message"
	"github.com/argos-io/argos/core/pipeline"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/script"
	"github.com/eslizn/society/core/seam/storage"
	societyv1 "github.com/eslizn/society/gen/go/society/v1"
)

var (
	_ societyv1.MediaServiceServer  = (*handlers)(nil)
	_ societyv1.EventServiceServer  = (*handlers)(nil)
	_ societyv1.PluginServiceServer = (*handlers)(nil)
)

// -----------------------------------------------------------------------------
// MediaService
// -----------------------------------------------------------------------------

func (h *handlers) UploadBlob(ctx context.Context, stream pipeline.Stream) error {
	var (
		meta         domain.BlobMeta
		expectedSize int64
		buf          bytes.Buffer
		gotFrame     bool
	)

	for {
		env, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		req, ok := env.Body.(*societyv1.UploadBlobRequest)
		if !ok || req == nil {
			return domain.WrapError(domain.ErrInvalidArgument, "invalid UploadBlobRequest frame")
		}
		gotFrame = true
		switch p := req.Payload.(type) {
		case *societyv1.UploadBlobRequest_Header:
			if p.Header == nil {
				continue
			}
			meta.Filename = p.Header.Filename
			meta.MimeType = p.Header.MimeType
			meta.BlobSHA256 = strings.ToLower(strings.TrimSpace(p.Header.ExpectedSha256))
			meta.AccountID = p.Header.AccountId
			meta.Extras = structPBToExtras(p.Header.Extras)
			expectedSize = p.Header.ExpectedSizeBytes
			if expectedSize > h.maxUploadBytes {
				return domain.WrapError(
					domain.ErrPayloadTooLarge,
					fmt.Sprintf("declared blob size %d exceeds maximum %d bytes", expectedSize, h.maxUploadBytes),
					domain.WithDetail("expected_size_bytes", expectedSize),
					domain.WithDetail("max_bytes", h.maxUploadBytes),
				)
			}
		case *societyv1.UploadBlobRequest_Chunk:
			if int64(buf.Len())+int64(len(p.Chunk)) > h.maxUploadBytes {
				return domain.WrapError(
					domain.ErrPayloadTooLarge,
					fmt.Sprintf("uploaded blob exceeds maximum %d bytes", h.maxUploadBytes),
					domain.WithDetail("max_bytes", h.maxUploadBytes),
				)
			}
			_, _ = buf.Write(p.Chunk)
		}
	}

	if !gotFrame {
		return domain.WrapError(domain.ErrInvalidArgument, "UploadBlob stream received no frames")
	}
	if err := meta.Extras.Validate(); err != nil {
		return err
	}
	if expectedSize > 0 && int64(buf.Len()) != expectedSize {
		return domain.WrapError(
			domain.ErrInvalidArgument,
			fmt.Sprintf("uploaded blob size %d does not match expected_size_bytes %d", buf.Len(), expectedSize),
		)
	}

	stored, dedup, err := h.eng.UploadBlob(ctx, meta, buf.Bytes())
	if err != nil {
		return err
	}
	return stream.Send(&message.Envelope{
		Body: &societyv1.UploadBlobResponse{
			Meta:         blobMetaToProto(stored),
			Deduplicated: dedup,
		},
	})
}

func (h *handlers) DownloadBlob(ctx context.Context, stream pipeline.Stream) error {
	env, err := stream.Recv()
	if err != nil {
		if err == io.EOF {
			return domain.WrapError(domain.ErrInvalidArgument, "missing DownloadBlobRequest")
		}
		return err
	}
	req, ok := env.Body.(*societyv1.DownloadBlobRequest)
	if !ok || req == nil || req.BlobSha256 == "" {
		return domain.WrapError(domain.ErrInvalidArgument, "blob_sha256 must not be empty")
	}
	if req.Offset < 0 || req.Limit < 0 {
		return domain.WrapError(domain.ErrInvalidArgument, "offset and limit must be non-negative")
	}

	rc, meta, err := h.eng.DownloadBlob(ctx, req.BlobSha256)
	if err != nil {
		return err
	}
	defer rc.Close()

	if err := stream.Send(&message.Envelope{
		Body: &societyv1.DownloadBlobResponse{
			Payload: &societyv1.DownloadBlobResponse_Meta{
				Meta: blobMetaToProto(meta),
			},
		},
	}); err != nil {
		return err
	}

	var reader io.Reader = rc
	if req.Offset > 0 {
		if _, err := io.CopyN(io.Discard, reader, req.Offset); err != nil && err != io.EOF {
			return err
		}
	}
	if req.Limit > 0 {
		reader = io.LimitReader(reader, req.Limit)
	}

	chunkSize := int(req.ChunkSize)
	if chunkSize <= 0 {
		chunkSize = h.downloadChunkSize
	}
	chunkSize = max(minDownloadChunkSize, min(chunkSize, maxDownloadChunkSize))

	buf := make([]byte, chunkSize)
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		n, readErr := reader.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			if sendErr := stream.Send(&message.Envelope{
				Body: &societyv1.DownloadBlobResponse{
					Payload: &societyv1.DownloadBlobResponse_Chunk{
						Chunk: chunk,
					},
				},
			}); sendErr != nil {
				return sendErr
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

func (h *handlers) GetBlobMeta(ctx context.Context, req *societyv1.GetBlobMetaRequest) (*societyv1.GetBlobMetaResponse, error) {
	if req.BlobSha256 == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "blob_sha256 must not be empty")
	}
	meta, err := h.eng.GetBlobMeta(ctx, req.BlobSha256)
	if err != nil {
		return nil, err
	}
	return &societyv1.GetBlobMetaResponse{
		Meta: blobMetaToProto(meta),
	}, nil
}

func (h *handlers) CreateSignedURL(ctx context.Context, req *societyv1.CreateSignedURLRequest) (*societyv1.CreateSignedURLResponse, error) {
	if req.BlobSha256 == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "blob_sha256 must not be empty")
	}
	urlStr, expiresAt, err := h.eng.CreateSignedMediaURL(ctx, req.BlobSha256, time.Duration(req.TtlSeconds)*time.Second)
	if err != nil {
		return nil, err
	}
	return &societyv1.CreateSignedURLResponse{
		Url:       urlStr,
		ExpiresAt: timeToProto(expiresAt),
	}, nil
}

// -----------------------------------------------------------------------------
// EventService
// -----------------------------------------------------------------------------

func (h *handlers) SubscribeEvents(ctx context.Context, stream pipeline.Stream) error {
	env, err := stream.Recv()
	if err != nil {
		if err == io.EOF {
			return domain.WrapError(domain.ErrInvalidArgument, "missing SubscribeEventsRequest")
		}
		return err
	}
	req, ok := env.Body.(*societyv1.SubscribeEventsRequest)
	if !ok || req == nil {
		return domain.WrapError(domain.ErrInvalidArgument, "invalid SubscribeEventsRequest")
	}

	opts := engine.SubscribeOptions{
		Cursor: req.Cursor,
		Filter: storage.EventFilter{
			AccountIDs: req.AccountIds,
			Platforms:  req.Platforms,
			Topics:     req.Topics,
		},
		HeartbeatInterval: time.Duration(req.HeartbeatIntervalMs) * time.Millisecond,
		IncludeBackfill:   req.IncludeBackfill,
	}

	ch, err := h.eng.SubscribeEvents(ctx, opts)
	if err != nil {
		return err
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case frame, ok := <-ch:
			if !ok {
				return nil
			}
			var resp *societyv1.SubscribeEventsResponse
			switch {
			case frame.Event != nil:
				resp = &societyv1.SubscribeEventsResponse{
					Frame: &societyv1.SubscribeEventsResponse_Event{
						Event: eventEnvelopeToProto(*frame.Event, h.eng.Catalog(), h.locale),
					},
				}
			case frame.Control != nil:
				resp = &societyv1.SubscribeEventsResponse{
					Frame: &societyv1.SubscribeEventsResponse_Control{
						Control: controlFrameToProto(*frame.Control),
					},
				}
			default:
				continue
			}
			if err := stream.Send(&message.Envelope{Body: resp}); err != nil {
				return err
			}
		}
	}
}

// -----------------------------------------------------------------------------
// PluginService
// -----------------------------------------------------------------------------

func (h *handlers) builtinRecord(id string) (domain.PluginRecord, bool) {
	if h.builtins == nil {
		return domain.PluginRecord{}, false
	}
	st, ok := h.builtins.State(id)
	if !ok {
		return domain.PluginRecord{}, false
	}
	var extras domain.Extras
	if len(st.Config) > 0 {
		extras = domain.Extras{"builtin.config": st.Config}
	}
	return domain.PluginRecord{
		PluginID:    st.ID,
		Name:        st.Name,
		Description: st.Description,
		Version:     st.Version,
		Kind:        domain.PluginKindBuiltin,
		Enabled:     st.Enabled,
		LastError:   st.LastError,
		UpdatedAt:   st.MountedAt,
		Extras:      extras,
	}, true
}

func (h *handlers) ListPlugins(ctx context.Context, req *societyv1.ListPluginsRequest) (*societyv1.ListPluginsResponse, error) {
	wantKind := protoToPluginKind(req.Kind)
	list, err := h.eng.Store().ListPlugins(ctx, storage.PluginFilter{
		Kind:    wantKind,
		Enabled: req.Enabled,
	})
	if err != nil {
		return nil, err
	}

	if h.builtins != nil && (wantKind == domain.PluginKindUnspecified || wantKind == domain.PluginKindBuiltin) {
		seen := make(map[string]bool, len(list))
		for _, p := range list {
			seen[p.PluginID] = true
		}
		for _, b := range h.builtins.PluginRecords() {
			if seen[b.PluginID] {
				continue
			}
			if req.Enabled != nil && b.Enabled != *req.Enabled {
				continue
			}
			list = append(list, b)
		}
		slices.SortFunc(list, func(a, b domain.PluginRecord) int {
			return strings.Compare(a.PluginID, b.PluginID)
		})
	}

	page, nextToken, err := paginateSlice(list, req.PageSize, req.PageToken)
	if err != nil {
		return nil, err
	}
	rt := h.eng.ScriptRuntime()
	out := make([]*societyv1.PluginInfo, len(page))
	for i, p := range page {
		if rt != nil && p.Kind == domain.PluginKindJS {
			if st, ok := rt.State(p.PluginID); ok && st.LastError != "" {
				p.LastError = st.LastError
			}
		}
		out[i] = pluginRecordToProto(p)
	}
	return &societyv1.ListPluginsResponse{
		Plugins:       out,
		NextPageToken: nextToken,
	}, nil
}

func (h *handlers) GetPlugin(ctx context.Context, req *societyv1.GetPluginRequest) (*societyv1.GetPluginResponse, error) {
	if req.PluginId == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "plugin_id must not be empty")
	}
	if bRec, ok := h.builtinRecord(req.PluginId); ok {
		return &societyv1.GetPluginResponse{
			Plugin: pluginRecordToProto(bRec),
		}, nil
	}
	rec, err := h.eng.Store().GetPlugin(ctx, req.PluginId)
	if err != nil {
		return nil, err
	}
	if rt := h.eng.ScriptRuntime(); rt != nil {
		if st, ok := rt.State(rec.PluginID); ok && st.LastError != "" {
			rec.LastError = st.LastError
		}
	}
	return &societyv1.GetPluginResponse{
		Plugin: pluginRecordToProto(rec),
	}, nil
}

func (h *handlers) ValidatePlugin(ctx context.Context, req *societyv1.ValidatePluginRequest) (*societyv1.ValidatePluginResponse, error) {
	perms, allowedHosts, extras := extractPluginPermissionsAndHosts(req.Permissions, req.Extras)
	if err := extras.Validate(); err != nil {
		return nil, err
	}
	rec := domain.PluginRecord{
		Name:             req.Name,
		Kind:             protoToPluginKind(req.Kind),
		SourceCode:       req.SourceCode,
		SubscribedTopics: req.SubscribedTopics,
		Permissions:      perms,
		AllowedHosts:     allowedHosts,
		Extras:           extras,
	}
	res, err := h.validatePluginRecord(ctx, rec)
	if err != nil {
		return nil, err
	}
	diags := make([]*societyv1.PluginDiagnostic, len(res.Diagnostics))
	for i, d := range res.Diagnostics {
		diags[i] = diagnosticToProto(d)
	}
	return &societyv1.ValidatePluginResponse{
		Valid:       res.Valid,
		Diagnostics: diags,
	}, nil
}

func (h *handlers) SavePlugin(ctx context.Context, req *societyv1.SavePluginRequest) (*societyv1.SavePluginResponse, error) {
	perms, allowedHosts, extras := extractPluginPermissionsAndHosts(req.Permissions, req.Extras)
	if err := extras.Validate(); err != nil {
		return nil, err
	}
	pluginID := strings.TrimSpace(req.PluginId)
	if pluginID == "" {
		pluginID = fmt.Sprintf("plg-%d", h.eng.Now().UnixNano())
	}

	kind := protoToPluginKind(req.Kind)
	if _, isBuiltin := h.builtinRecord(pluginID); isBuiltin || kind == domain.PluginKindBuiltin {
		if h.builtins == nil {
			return nil, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("built-in plugin %q not registered", pluginID))
		}
		var cfg map[string]any
		if rawCfg, ok := extras["builtin.config"]; ok && rawCfg != nil {
			m, ok := rawCfg.(map[string]any)
			if !ok {
				return nil, domain.WrapError(domain.ErrInvalidArgument, "extras[\"builtin.config\"] must be an object")
			}
			cfg = m
		} else if trimmed := strings.TrimSpace(req.SourceCode); trimmed != "" {
			if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil {
				return nil, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid built-in plugin config JSON: %v", err))
			}
		}
		if cfg != nil {
			if err := h.builtins.Configure(pluginID, cfg); err != nil {
				return nil, err
			}
		}
		if req.Enabled {
			if err := h.builtins.Enable(pluginID, cfg); err != nil {
				return nil, err
			}
		} else {
			if err := h.builtins.Disable(pluginID); err != nil {
				return nil, err
			}
		}
		updated, _ := h.builtinRecord(pluginID)
		return &societyv1.SavePluginResponse{
			Plugin: pluginRecordToProto(updated),
		}, nil
	}

	now := h.eng.Now()
	createdAt := now
	if existing, err := h.eng.Store().GetPlugin(ctx, pluginID); err == nil {
		createdAt = existing.CreatedAt
	} else if !stderrors.Is(err, domain.ErrNotFound) {
		return nil, err
	}

	if kind == domain.PluginKindUnspecified {
		kind = domain.PluginKindJS
	}

	rec := domain.PluginRecord{
		PluginID:         pluginID,
		Name:             req.Name,
		Description:      req.Description,
		Version:          req.Version,
		Kind:             kind,
		Enabled:          req.Enabled,
		SubscribedTopics: req.SubscribedTopics,
		Permissions:      perms,
		AllowedHosts:     allowedHosts,
		SourceCode:       req.SourceCode,
		CreatedAt:        createdAt,
		UpdatedAt:        now,
		Extras:           extras,
	}

	if err := script.ValidatePermissions(rec.Permissions, rec.AllowedHosts); err != nil {
		return nil, err
	}

	rt := h.eng.ScriptRuntime()
	if rec.Kind == domain.PluginKindJS && rt != nil {
		valRes, err := rt.Validate(ctx, rec)
		if err != nil {
			return nil, err
		}
		if !valRes.Valid {
			msg := "plugin validation failed"
			if len(valRes.Diagnostics) > 0 {
				msg = valRes.Diagnostics[0].Message
			}
			return nil, domain.WrapError(domain.ErrPluginValidationFailed, msg)
		}
	}

	if err := h.eng.Store().SavePlugin(ctx, rec); err != nil {
		return nil, err
	}

	if rec.Kind == domain.PluginKindJS && rt != nil {
		if rec.Enabled {
			if _, err := rt.Load(ctx, h.eng.RootScope(), rec, h.eng); err != nil {
				rec.LastError = err.Error()
				_ = h.eng.Store().SavePlugin(ctx, rec)
				return nil, err
			}
			rec.LastError = ""
		} else {
			_ = rt.Unload(ctx, rec.PluginID)
		}
	}

	return &societyv1.SavePluginResponse{
		Plugin: pluginRecordToProto(rec),
	}, nil
}

func (h *handlers) SetPluginEnabled(ctx context.Context, req *societyv1.SetPluginEnabledRequest) (*societyv1.SetPluginEnabledResponse, error) {
	if req.PluginId == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "plugin_id must not be empty")
	}
	if _, isBuiltin := h.builtinRecord(req.PluginId); isBuiltin {
		if req.Enabled {
			if err := h.builtins.Enable(req.PluginId, nil); err != nil {
				return nil, err
			}
		} else {
			if err := h.builtins.Disable(req.PluginId); err != nil {
				return nil, err
			}
		}
		updated, _ := h.builtinRecord(req.PluginId)
		return &societyv1.SetPluginEnabledResponse{
			Plugin: pluginRecordToProto(updated),
		}, nil
	}
	rec, err := h.eng.Store().GetPlugin(ctx, req.PluginId)
	if err != nil {
		return nil, err
	}
	rec.Enabled = req.Enabled
	rec.UpdatedAt = h.eng.Now()

	if rt := h.eng.ScriptRuntime(); rt != nil && rec.Kind == domain.PluginKindJS {
		if req.Enabled {
			if _, err := rt.Load(ctx, h.eng.RootScope(), rec, h.eng); err != nil {
				rec.LastError = err.Error()
				_ = h.eng.Store().SavePlugin(ctx, rec)
				return nil, err
			}
			rec.LastError = ""
		} else {
			if err := rt.Unload(ctx, rec.PluginID); err != nil && !stderrors.Is(err, domain.ErrNotFound) {
				return nil, err
			}
		}
	}

	if err := h.eng.Store().SavePlugin(ctx, rec); err != nil {
		return nil, err
	}
	return &societyv1.SetPluginEnabledResponse{
		Plugin: pluginRecordToProto(rec),
	}, nil
}

func (h *handlers) DeletePlugin(ctx context.Context, req *societyv1.DeletePluginRequest) (*societyv1.DeletePluginResponse, error) {
	if req.PluginId == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "plugin_id must not be empty")
	}
	if _, isBuiltin := h.builtinRecord(req.PluginId); isBuiltin {
		return nil, domain.WrapError(
			domain.ErrPermissionDenied,
			fmt.Sprintf("built-in plugin %q cannot be deleted; disable it instead", req.PluginId),
		)
	}
	if rt := h.eng.ScriptRuntime(); rt != nil {
		_ = rt.Unload(ctx, req.PluginId)
	}
	if err := h.eng.Store().DeletePlugin(ctx, req.PluginId); err != nil {
		return nil, err
	}
	if req.PurgeKv {
		_ = h.eng.Store().PurgePluginKV(ctx, req.PluginId)
	}
	return &societyv1.DeletePluginResponse{Deleted: true}, nil
}

func (h *handlers) GetPluginLogs(ctx context.Context, req *societyv1.GetPluginLogsRequest) (*societyv1.GetPluginLogsResponse, error) {
	if req.PluginId == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "plugin_id must not be empty")
	}
	if _, err := h.eng.Store().GetPlugin(ctx, req.PluginId); err != nil {
		return nil, err
	}
	rt := h.eng.ScriptRuntime()
	if rt == nil {
		return &societyv1.GetPluginLogsResponse{}, nil
	}
	limit := int(req.PageSize)
	if limit <= 0 {
		limit = 64
	}
	entries := rt.Logs(req.PluginId, req.Level, req.AfterSeq, limit)
	out := make([]*societyv1.PluginLogEntry, len(entries))
	for i, e := range entries {
		out[i] = logEntryToProto(e)
	}
	return &societyv1.GetPluginLogsResponse{Entries: out}, nil
}

func (h *handlers) ListPluginKV(ctx context.Context, req *societyv1.ListPluginKVRequest) (*societyv1.ListPluginKVResponse, error) {
	if req.PluginId == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "plugin_id must not be empty")
	}
	entries, err := h.eng.Store().ListPluginKV(ctx, req.PluginId, req.Prefix, 0)
	if err != nil {
		return nil, err
	}
	page, nextToken, err := paginateSlice(entries, req.PageSize, req.PageToken)
	if err != nil {
		return nil, err
	}
	out := make([]*societyv1.PluginKVEntry, len(page))
	for i, e := range page {
		out[i] = pluginKVToProto(e)
	}
	return &societyv1.ListPluginKVResponse{
		Entries:       out,
		NextPageToken: nextToken,
	}, nil
}

func (h *handlers) SetPluginKV(ctx context.Context, req *societyv1.SetPluginKVRequest) (*societyv1.SetPluginKVResponse, error) {
	if req.PluginId == "" || req.Key == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "plugin_id and key must not be empty")
	}
	entry, err := h.eng.Store().SetPluginKV(ctx, req.PluginId, req.Key, req.ValueJson, h.eng.Now())
	if err != nil {
		return nil, err
	}
	return &societyv1.SetPluginKVResponse{
		Entry: pluginKVToProto(entry),
	}, nil
}

func (h *handlers) DeletePluginKV(ctx context.Context, req *societyv1.DeletePluginKVRequest) (*societyv1.DeletePluginKVResponse, error) {
	if req.PluginId == "" || req.Key == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "plugin_id and key must not be empty")
	}
	if err := h.eng.Store().DeletePluginKV(ctx, req.PluginId, req.Key); err != nil {
		return nil, err
	}
	return &societyv1.DeletePluginKVResponse{Deleted: true}, nil
}

func (h *handlers) validatePluginRecord(ctx context.Context, rec domain.PluginRecord) (script.ValidationResult, error) {
	if err := script.ValidatePermissions(rec.Permissions, rec.AllowedHosts); err != nil {
		return script.ValidationResult{
			Valid: false,
			Diagnostics: []script.Diagnostic{
				{
					Severity: "error",
					Code:     "INVALID_PERMISSIONS",
					Message:  err.Error(),
				},
			},
		}, nil
	}
	if rt := h.eng.ScriptRuntime(); rt != nil && (rec.Kind == domain.PluginKindJS || rec.Kind == domain.PluginKindUnspecified) {
		return rt.Validate(ctx, rec)
	}
	if rec.Kind == domain.PluginKindJS && strings.TrimSpace(rec.SourceCode) == "" {
		return script.ValidationResult{
			Valid: false,
			Diagnostics: []script.Diagnostic{
				{
					Severity: "error",
					Code:     "EMPTY_SOURCE",
					Message:  "JavaScript plugin source_code must not be empty",
				},
			},
		}, nil
	}
	return script.ValidationResult{Valid: true}, nil
}
