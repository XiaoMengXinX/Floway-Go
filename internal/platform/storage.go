package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// FileStore keeps blobs by key.
type FileStore interface {
	jsonx.BlobStore
	// Put creates or replaces a blob.
	Put(ctx context.Context, key string, data []byte) error
	// PutStream is Put for the content of a stream, which it does not close.
	PutStream(ctx context.Context, key string, content io.Reader) error
	DeleteKeys(ctx context.Context, keys []string) error
}

var fileStore = capability[FileStore]{missing: "FileStore not initialized - call initFileStore() first"}

func InitFileStore(store FileStore) { fileStore.init(store) }

func GetFileStore() FileStore { return fileStore.get() }

// An entry of the [ImageCacheStore] expires after ImageCacheTTL. Reading it
// extends its life, but only once it is older than ImageCacheRefreshAge, so that
// not every hit causes a write.
const (
	ImageCacheTTL        = 24 * time.Hour
	ImageCacheRefreshAge = 18 * time.Hour
)

// ImageCacheStore keeps converted images.
type ImageCacheStore interface {
	// Get returns nil if there is no entry.
	Get(ctx context.Context, key string) ([]byte, error)
	Put(ctx context.Context, key string, data []byte) error
	// SweepExpired deletes the entries that have expired at now.
	SweepExpired(ctx context.Context, now time.Time) error
}

var imageCacheStore = capability[ImageCacheStore]{missing: "ImageCacheStore not initialized - call initImageCacheStore() first"}

func InitImageCacheStore(store ImageCacheStore) { imageCacheStore.init(store) }

func GetImageCacheStore() ImageCacheStore { return imageCacheStore.get() }

// SHA256Hex returns the digest of data in lowercase hex.
func SHA256Hex(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}
