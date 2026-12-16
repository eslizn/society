package actions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"go.laravel.com/config"
	"go.laravel.com/model"
	"go.laravel.com/storage"
	"go.laravel.com/web"

	"app/models"
)

const MaxMediaUploadBytes = 16 << 20

var ErrMediaNotFound = errors.New("media asset not found")

// StoreMediaUpload validates and persists an uploaded file to the configured
// storage disk (local, public, or s3/r2) and records a MediaAsset row.
func StoreMediaUpload(ctx context.Context, ownerID int64, upload *web.Upload) (*models.MediaAsset, error) {
	if upload == nil {
		return nil, errors.New("file is required")
	}
	if upload.Size <= 0 {
		return nil, errors.New("uploaded file is empty")
	}
	if upload.Size > MaxMediaUploadBytes {
		return nil, fmt.Errorf("file exceeds the %d MB upload limit", MaxMediaUploadBytes>>20)
	}

	f, err := upload.Open()
	if err != nil {
		return nil, fmt.Errorf("open upload: %w", err)
	}
	hasher := sha256.New()
	if _, err := io.Copy(hasher, io.LimitReader(f, MaxMediaUploadBytes+1)); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("hash upload: %w", err)
	}
	_ = f.Close()
	sum := hex.EncodeToString(hasher.Sum(nil))

	diskName := strings.TrimSpace(config.From(ctx).Filesystems.Default)
	if diskName == "" {
		diskName = "local"
	}

	dir := fmt.Sprintf("media/%d", ownerID)
	storedPath, err := upload.Store(ctx, storage.From(ctx), dir)
	if err != nil {
		return nil, fmt.Errorf("store media upload: %w", err)
	}

	mimeType := strings.TrimSpace(upload.ContentType())
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	origName := filepath.Base(strings.TrimSpace(upload.Name))
	if origName == "" || origName == "." || origName == "/" {
		ext := upload.Extension()
		if ext != "" {
			origName = "upload." + ext
		} else {
			origName = "upload.bin"
		}
	}

	asset := models.MediaAsset{
		OwnerUserID:      ownerID,
		Disk:             diskName,
		Path:             storedPath,
		OriginalName:     origName,
		MimeType:         mimeType,
		MediaKind:        models.MediaKindForMIME(mimeType),
		SizeBytes:        upload.Size,
		SHA256:           sum,
		PlatformRefsJSON: "{}",
	}
	if err := model.Create(ctx, &asset); err != nil {
		_ = storage.From(ctx).Delete(ctx, storedPath)
		return nil, err
	}

	return &asset, nil
}

// FindOwnedMediaAsset returns one MediaAsset owned by ownerID or nil if absent.
func FindOwnedMediaAsset(ctx context.Context, ownerID, assetID int64) (*models.MediaAsset, error) {
	rows, err := model.Query[models.MediaAsset]().
		WhereEq("id", assetID).
		WhereEq("owner_user_id", ownerID).
		Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}

	return &rows[0], nil
}

// DeleteMediaAsset removes the underlying file from storage and deletes the
// MediaAsset row for ownerID.
func DeleteMediaAsset(ctx context.Context, ownerID, assetID int64) error {
	asset, err := FindOwnedMediaAsset(ctx, ownerID, assetID)
	if err != nil {
		return err
	}
	if asset == nil {
		return ErrMediaNotFound
	}

	disk := storage.From(ctx)
	if asset.Disk != "" {
		disk = disk.Disk(asset.Disk)
	}
	_ = disk.Delete(ctx, asset.Path)

	return model.Delete(ctx, asset)
}
