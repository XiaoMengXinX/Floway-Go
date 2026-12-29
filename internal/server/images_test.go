package server

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func nodeVectors(t *testing.T, file string, fn func(*testvec.Case)) {
	t.Helper()
	testvec.RunFile(t, "testdata/vectors/"+file+".json", testvec.Options{}, fn)
}

func nodeObj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i < len(kv); i += 2 {
		o.Set(kv[i].(string), testvec.Normalize(kv[i+1]))
	}
	return o
}

func nodeNum(o *jsonx.Object, key string) float64 { v, _ := o.Number(key); return v.Float64() }
func nodeStr(o *jsonx.Object, key string) string  { v, _ := o.String(key); return v }

func TestImageStore(t *testing.T) {
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE image_cache (key TEXT PRIMARY KEY,value BLOB NOT NULL,expires_at INTEGER,last_refreshed_at INTEGER)"); err != nil {
		t.Fatal(err)
	}
	cache := NewSQLiteImageCacheStore(db)
	nodeVectors(t, "SqliteImageCacheStore", func(c *testvec.Case) {
		now := time.UnixMilli(int64(nodeNum(c.Raw, "now")))
		cache.now = func() time.Time { return now }
		if c.Field("name") == "row with last_refreshed_at 0" {
			if _, err := db.Exec("UPDATE image_cache SET last_refreshed_at=0"); err != nil {
				c.Fatal(err)
			}
		}
		switch c.Field("symbol") {
		case "SqliteImageCacheStore.put":
			c.Check(jsonx.Undefined, cache.Put(c.Context(), c.Arg(0).(string), c.Arg(1).([]byte)))
		case "SqliteImageCacheStore.get":
			b, e := cache.Get(c.Context(), c.Arg(0).(string))
			if b == nil {
				c.Check(nil, e)
			} else {
				c.Check(b, e)
			}
		case "SqliteImageCacheStore.sweepExpired":
			c.Check(jsonx.Undefined, cache.SweepExpired(c.Context(), now))
		}
		rows, err := db.Query("SELECT key,value,expires_at,last_refreshed_at FROM image_cache ORDER BY key")
		if err != nil {
			c.Fatal(err)
		}
		defer rows.Close()
		got := jsonx.NewArray()
		for rows.Next() {
			var k string
			var b []byte
			var e, r int64
			if err := rows.Scan(&k, &b, &e, &r); err != nil {
				c.Fatal(err)
			}
			got.Append(nodeObj("key", k, "value", b, "expires_at", e, "last_refreshed_at", r))
		}
		if err := rows.Err(); err != nil {
			c.Fatal(err)
		}
		c.Diff("rows", c.Field("rows"), got)
	})
}

func TestSQLiteImageCacheUnusualStorage(t *testing.T) {
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE image_cache (key TEXT PRIMARY KEY,value BLOB NOT NULL,expires_at INTEGER,last_refreshed_at INTEGER)"); err != nil {
		t.Fatal(err)
	}
	const now = int64(2_999_999_000_000)
	if _, err = db.Exec(`INSERT INTO image_cache VALUES ('blob', X'01', 3000000000000, 1.5), ('text', 'abc', 3000000000000, 0)`); err != nil {
		t.Fatal(err)
	}
	cache := NewSQLiteImageCacheStore(db)
	cache.now = func() time.Time { return time.UnixMilli(now) }
	for key, want := range map[string][]byte{"blob": {1}, "text": {}} {
		got, err := cache.Get(t.Context(), key)
		if err != nil {
			t.Fatal(key, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s: got %v, want %v", key, got, want)
		}
		var refreshed int64
		if err := db.QueryRow("SELECT last_refreshed_at FROM image_cache WHERE key=?", key).Scan(&refreshed); err != nil {
			t.Fatal(err)
		}
		if refreshed != now {
			t.Fatalf("%s: refreshed %d, want %d", key, refreshed, now)
		}
	}
}

type memoryImages struct {
	mu     sync.Mutex
	hit    []byte
	fail   string
	calls  [][]string
	stored [][]byte
	wait   *sync.WaitGroup
}

func (m *memoryImages) Get(ctx context.Context, k string) ([]byte, error) {
	m.mu.Lock()
	m.calls = append(m.calls, []string{"get", k})
	m.mu.Unlock()
	if m.wait != nil {
		m.wait.Done()
		m.wait.Wait()
	}
	if m.fail == "get failed" {
		return nil, errors.New("get")
	}
	return m.hit, nil
}

func (m *memoryImages) Put(ctx context.Context, k string, b []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, []string{"put", k})
	if m.fail == "put failed" {
		return errors.New("put")
	}
	m.stored = append(m.stored, b)
	return nil
}

func (m *memoryImages) SweepExpired(context.Context, time.Time) error { return nil }
func imageTarget(x any) *platform.ImageSize {
	o, _ := x.(*jsonx.Object)
	if o == nil {
		return nil
	}
	return &platform.ImageSize{Width: nodeNum(o, "width"), Height: nodeNum(o, "height")}
}

func TestImages(t *testing.T) {
	nodeVectors(t, "compressToWebp", func(c *testvec.Case) {
		m := new(memoryImages)
		b, err := NewImageProcessor(m).CompressToWebP(c.Context(), c.Arg(0).([]byte), imageTarget(c.Arg(1)))
		c.Check(b, err)
		c.Diff("cacheKey", c.Field("cacheKey"), m.calls[0][1])
		c.Diff("stored", c.Field("stored"), len(m.stored))
	})
	nodeVectors(t, "imageCache", func(c *testvec.Case) {
		name := c.Field("name").(string)
		m := &memoryImages{fail: name}
		if name == "hit" || name == "hit empty" {
			m.hit = c.Field("hit").([]byte)
		}
		n := 1
		if name == "concurrent" {
			n = 2
			m.wait = new(sync.WaitGroup)
			m.wait.Add(n)
		}
		p := NewImageProcessor(m)
		input, target := c.Arg(0).([]byte), imageTarget(c.Arg(1))
		result := make([][]byte, n)
		errs := make([]error, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() { result[i], errs[i] = p.CompressToWebP(c.Context(), input, target) })
		}
		wg.Wait()
		c.Diff("calls", c.Field("calls"), m.calls)
		got := jsonx.NewArray()
		for i, b := range result {
			if errs[i] != nil {
				c.Check(nil, errs[i])
				return
			}
			same := false
			for _, stored := range m.stored {
				if unsafe.SliceData(stored) == unsafe.SliceData(b) {
					same = true
				}
			}
			got.Append(nodeObj("value", b, "sameAsHit", unsafe.SliceData(m.hit) == unsafe.SliceData(b), "sameAsPut", same))
		}
		c.Check(got, nil)
	})
	nodeVectors(t, "resizeDimensions", func(c *testvec.Case) {
		size := imageTarget(c.Arg(0))
		img := image.NewGray(image.Rect(0, 0, int(size.Width), int(size.Height)))
		for i := range img.Pix {
			img.Pix[i] = 136
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			c.Fatal(err)
		}
		b, err := NewImageProcessor(new(memoryImages)).CompressToWebP(c.Context(), buf.Bytes(), imageTarget(c.Arg(1)))
		if err != nil {
			c.Fatal(err)
		}
		dims, ok := platform.DetectImageSize(b)
		if !ok {
			c.Fatal("invalid WebP")
		}
		c.Check(nodeObj("width", dims.Width, "height", dims.Height), nil)
	})
}

func TestSQLiteImageCachePolicy(t *testing.T) {
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE image_cache(key TEXT PRIMARY KEY,value BLOB,expires_at INTEGER,last_refreshed_at INTEGER)"); err != nil {
		t.Fatal(err)
	}
	s := NewSQLiteImageCacheStoreWithPolicy(db, &ImageCachePolicy{10, 5})
	now := int64(100)
	s.now = func() time.Time { return time.UnixMilli(now) }
	if err = s.Put(t.Context(), "k", []byte{1}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int64{100, 105} {
		now = n
		if _, err = s.Get(t.Context(), "k"); err != nil {
			t.Fatal(err)
		}
		var expiry int64
		if err = db.QueryRow("SELECT expires_at FROM image_cache").Scan(&expiry); err != nil || expiry != now+10 {
			t.Fatal(err, expiry)
		}
	}
}
