package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type ImageCachePolicy struct{ TTLMillis, RefreshIfOlderThanMillis int64 }

type SQLiteImageCacheStore struct {
	policy *ImageCachePolicy
	db     *sql.DB
	now    func() time.Time
}

func NewSQLiteImageCacheStore(db *sql.DB) *SQLiteImageCacheStore {
	return NewSQLiteImageCacheStoreWithPolicy(db, &ImageCachePolicy{platform.ImageCacheTTL.Milliseconds(), platform.ImageCacheRefreshAge.Milliseconds()})
}

func NewSQLiteImageCacheStoreWithPolicy(db *sql.DB, policy *ImageCachePolicy) *SQLiteImageCacheStore {
	return &SQLiteImageCacheStore{db: db, now: time.Now, policy: policy}
}

func sqlNumber(v any) float64 {
	switch v := v.(type) {
	case int64:
		return float64(v)
	case float64:
		return v
	case string:
		return zodx.ToNumber(v)
	case []byte:
		if len(v) == 0 {
			return 0
		}
		if len(v) == 1 {
			return float64(v[0])
		}
		return math.NaN()
	case bool:
		if v {
			return 1
		}
		return 0
	case nil:
		return 0
	}
	return math.NaN()
}

func typedArrayLength(n float64) (int, error) {
	if math.IsNaN(n) || n == 0 {
		return 0, nil
	}
	t := math.Trunc(n)
	if t < 0 || t > 1<<53-1 || math.IsInf(t, 0) {
		return 0, jsonx.RangeErrorf("Invalid typed array length: %s", jsonx.FormatFloat(n))
	}
	return int(t), nil
}

func sqlUint8Array(v any) ([]byte, error) {
	switch v := v.(type) {
	case []byte:
		return append([]byte{}, v...), nil
	case string:
		n, err := typedArrayLength(zodx.ToNumber(v))
		if err != nil {
			return nil, err
		}
		return make([]byte, n), nil
	case int64:
		n, err := typedArrayLength(float64(v))
		if err != nil {
			return nil, err
		}
		return make([]byte, n), nil
	case float64:
		n, err := typedArrayLength(v)
		if err != nil {
			return nil, err
		}
		return make([]byte, n), nil
	case bool:
		if v {
			return []byte{0}, nil
		}
		return []byte{}, nil
	case nil:
		return []byte{}, nil
	}
	return nil, fmt.Errorf("Unsupported value type %T", v)
}

func (s *SQLiteImageCacheStore) Get(ctx context.Context, key string) ([]byte, error) {
	now := s.now().UnixMilli()
	var rawValue, rawRefreshed any
	err := s.db.QueryRowContext(ctx, "SELECT value,last_refreshed_at FROM image_cache WHERE key=? AND expires_at>?", key, now).Scan(&rawValue, &rawRefreshed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if float64(now)-sqlNumber(rawRefreshed) >= float64(s.policy.RefreshIfOlderThanMillis) {
		_, err = s.db.ExecContext(ctx, "UPDATE image_cache SET expires_at=?,last_refreshed_at=? WHERE key=?", now+s.policy.TTLMillis, now, key)
		if err != nil {
			return nil, err
		}
	}
	return sqlUint8Array(rawValue)
}

func (s *SQLiteImageCacheStore) Put(ctx context.Context, key string, data []byte) error {
	now := s.now().UnixMilli()
	_, err := s.db.ExecContext(ctx, `INSERT INTO image_cache(key,value,expires_at,last_refreshed_at) VALUES (?,?,?,?)
 ON CONFLICT(key) DO UPDATE SET value=excluded.value, expires_at=excluded.expires_at,
 last_refreshed_at=excluded.last_refreshed_at`, key, data, now+s.policy.TTLMillis, now)
	return err
}

func (s *SQLiteImageCacheStore) SweepExpired(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM image_cache WHERE expires_at<=?", now.UnixMilli())
	return err
}

type imageProcessor struct{ cache platform.ImageCacheStore }

func NewImageProcessor(cache platform.ImageCacheStore) platform.ImageProcessor {
	return imageProcessor{cache}
}

func (p imageProcessor) CompressToWebP(ctx context.Context, data []byte, target *platform.ImageSize) ([]byte, error) {
	size := "orig"
	if target != nil {
		size = jsonx.FormatFloat(target.Width) + "x" + jsonx.FormatFloat(target.Height)
	}
	key := fmt.Sprintf("imgwebp:%s:%s:webp:q%d", platform.SHA256Hex(data), size, platform.WebPQuality)
	cached, err := p.cache.Get(ctx, key)
	if err != nil || cached != nil {
		return cached, err
	}
	if len(data) == 0 {
		return nil, errors.New("Input Bit Array is empty")
	}
	if target != nil {
		for i, n := range []float64{target.Width, target.Height} {
			if n < 1 || n > 100000000 || n != math.Trunc(n) {
				return nil, fmt.Errorf("Expected positive integer between 1 and 100000000 for %s but received %s of type number", []string{"width", "height"}[i], jsonx.FormatFloat(n))
			}
		}
	}
	encoded, err := encodeWebP(ctx, data, target)
	if err != nil {
		return nil, err
	}
	if err = p.cache.Put(ctx, key, encoded); err != nil {
		return nil, err
	}
	return encoded, nil
}

func resizeDimensions(w, h int, target *platform.ImageSize) (int, int) {
	if target == nil {
		return w, h
	}
	x, y := float64(w)/target.Width, float64(h)/target.Height
	if max(x, y) <= 1 {
		return w, h
	}
	if x > y {
		return int(target.Width), max(1, int(math.Round(float64(h)/x)))
	}
	return max(1, int(math.Round(float64(w)/y))), int(target.Height)
}
