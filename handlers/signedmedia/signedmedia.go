package signedmedia

import (
	"net/http"
	"strconv"

	"go.laravel.com/model"
	"go.laravel.com/storage"
	"go.laravel.com/web"

	"app/models"
	"app/services"
)

// Show streams one MediaAsset over a short-lived HMAC-signed URL so external
// platforms (such as Instagram Graph API) can fetch stored media securely.
func Show(r *web.Request) *web.Response {
	assetID, err := strconv.ParseInt(r.PathValue("asset"), 10, 64)
	if err != nil || assetID <= 0 {
		return web.Abort(http.StatusNotFound)
	}
	expires, err := strconv.ParseInt(r.URL.Query().Get("expires"), 10, 64)
	if err != nil || expires <= 0 {
		return web.Abort(http.StatusForbidden)
	}
	sig := r.URL.Query().Get("sig")
	if !services.From(r).VerifyMediaSignature(r, assetID, expires, sig) {
		return web.Abort(http.StatusForbidden)
	}

	asset, err := model.Find[models.MediaAsset](r, assetID)
	if err != nil {
		return web.Abort(http.StatusNotFound)
	}

	disk := storage.From(r)
	if asset.Disk != "" {
		disk = disk.Disk(asset.Disk)
	}

	return web.DiskFile(disk, asset.Path)
}
