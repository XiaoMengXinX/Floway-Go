package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"testing/synctest"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestStaticCache(t *testing.T) {
	testvec.RunFile(t, "testdata/vectors/staticCache.json", testvec.Options{}, func(c *testvec.Case) {
		switch c.Field("symbol") {
		case "brotliOptions":
			opts := brotliOptions(int64(testvec.IntArg(c, 0)))
			params := j.NewObject(j.M("1", opts.quality))
			if opts.sizeHint != nil {
				params.Set("5", int64(*opts.sizeHint))
			}
			c.Check(j.NewObject(j.M("params", params)), nil)
		case "etagFor":
			encoding, _ := c.Arg(2).(string)
			c.Check(etagFor(int64(testvec.IntArg(c, 0)), testvec.Arg[j.Number](c, 1).Float64(), encoding), nil)
		case "toCompactBytes":
			backing := bytes.Repeat([]byte{3}, 8)
			input := backing
			if c.Field("sliced") == true {
				input = input[1:3]
			}
			v := toCompactBytes(input, len(backing))
			c.Check(j.NewObject(j.M("shared", &v[0] == &input[0]), j.M("allocated", cap(v)), j.M("value", v)), nil)
		case "CompressedAssetCache":
			checkCacheOps(c)
		case "CompressedAssetCache.getOrCompress":
			checkConcurrentCache(c)
		default:
			c.Fatalf("unknown symbol %v", c.Field("symbol"))
		}
	})
}

func checkCacheOps(c *testvec.Case) {
	cache := newCompressedAssetCache(nil)
	steps := j.NewArray()
	for _, v := range testvec.Field[*j.Array](c, "ops").All() {
		op := v.(*j.Array)
		step := j.NewObject()
		switch op.At(0) {
		case "fill":
			n, _ := j.ReadSafeInteger(op.At(1))
			for i := range int(n) {
				cache.set(strconv.Itoa(i), []byte{1})
			}
		case "get":
			var hit any
			if data := cache.get(op.At(1).(string)); data != nil {
				hit = len(data)
			}
			step.Set("hit", hit)
		case "set":
			size, _ := j.ReadSafeInteger(op.At(2))
			cache.set(op.At(1).(string), make([]byte, size))
		default:
			c.Fatalf("unexpected cache op %v", op.At(0))
		}
		step.Set("total", cache.total)
		step.Set("count", len(cache.entries))
		step.Set("oldest", cache.recency.Front().Value.(compressedAsset).key)
		steps.Append(step)
	}
	c.Check(steps, nil)
}

func checkConcurrentCache(c *testvec.Case) {
	fail := testvec.Field[bool](c, "firstFails")
	synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
		release := make(chan struct{})
		reads := 0
		cache := newCompressedAssetCache(func(path string) ([]byte, error) {
			reads++
			<-release
			if fail && reads == 1 {
				return nil, errors.New("read")
			}
			return []byte(path), nil
		})
		var pair [2][]byte
		var errs [2]error
		for i := range pair {
			go func() { pair[i], errs[i] = cache.getOrCompress("k", "a", "gzip") }()
			synctest.Wait()
		}
		close(release)
		synctest.Wait()
		results := j.NewArray()
		for i, err := range errs {
			if err != nil {
				results.Append(j.NewObject(j.M("error", j.NewObject(j.M("name", testvec.ErrorName(err)), j.M("message", err.Error())))))
			} else {
				results.Append(j.NewObject(j.M("result", pair[i])))
			}
		}
		retry, err := cache.getOrCompress("k", "a", "gzip")
		shared := pair[0] != nil && pair[1] != nil && &pair[0][0] == &pair[1][0] && &pair[0][0] == &retry[0]
		c.Check(j.NewObject(j.M("reads", reads), j.M("pair", results), j.M("retried", retry), j.M("shared", shared)), err)
	})
}

func TestStaticStreamCancel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.js")
	data := bytes.Repeat([]byte("x"), maxCacheableFileBytes+1)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	stream, err := createCompressedFileStream(ctx, path, int64(len(data)), "gzip")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	stop := errors.New("cancel")
	cancel(stop)
	if _, err := io.Copy(io.Discard, stream); !errors.Is(err, stop) {
		t.Fatalf("stream read: %v", err)
	}
}

func TestStaticStreamChunks(t *testing.T) {
	raw := make([]byte, 3*readChunkSize+1)
	rand.NewChaCha8([32]byte{}).Read(raw)
	path := filepath.Join(t.TempDir(), "chunks.js")
	if err := os.WriteFile(path, raw, 0644); err != nil {
		t.Fatal(err)
	}
	for _, encoding := range []string{"br", "gzip"} {
		t.Run(encoding, func(t *testing.T) {
			t.Parallel()
			stream, err := createCompressedFileStream(t.Context(), path, int64(len(raw)), encoding)
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			encoded, err := io.ReadAll(stream)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(decodedStaticBody(t, encoding, encoded), raw) {
				t.Fatal("stream changed file bytes")
			}
		})
	}
}

func TestStaticCompressionDuringGC(t *testing.T) {
	generated := func(seed uint32, size int) []byte {
		data := make([]byte, size)
		for i := range data {
			seed = 1664525*seed + 1013904223
			data[i] = byte((seed >> 24) % 17)
		}
		return data
	}
	for _, c := range []struct {
		seed uint32
		size int
	}{{4066915370, 1048576}, {3745002538, 5242881}} {
		raw := generated(c.seed, c.size)
		done := make(chan struct{})
		gcDone := make(chan struct{})
		go func() {
			defer close(gcDone)
			for {
				runtime.GC()
				select {
				case <-done:
					return
				default:
				}
			}
		}()
		encoded, err := compressBuffer(raw, "gzip")
		if err != nil {
			close(done)
			<-gcDone
			t.Fatal(err)
		}
		if !bytes.Equal(decodedStaticBody(t, "gzip", encoded), raw) {
			close(done)
			<-gcDone
			t.Fatal("cached compression changed bytes")
		}
		path := filepath.Join(t.TempDir(), "large.js")
		if err := os.WriteFile(path, raw, 0644); err != nil {
			close(done)
			<-gcDone
			t.Fatal(err)
		}
		stream, err := createCompressedFileStream(t.Context(), path, int64(len(raw)), "gzip")
		if err != nil {
			close(done)
			<-gcDone
			t.Fatal(err)
		}
		encoded, err = io.ReadAll(stream)
		stream.Close()
		if err != nil {
			close(done)
			<-gcDone
			t.Fatal(err)
		}
		if !bytes.Equal(decodedStaticBody(t, "gzip", encoded), raw) {
			close(done)
			<-gcDone
			t.Fatal("stream compression changed bytes")
		}
		close(done)
		<-gcDone
	}
}
