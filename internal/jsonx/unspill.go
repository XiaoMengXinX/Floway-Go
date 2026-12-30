package jsonx

import (
	"context"
	"encoding/base64"
	"io"
	"sync"
)

// BlobStore reads the blobs that LazyText refers to. A missing key is reported
// as a nil result without an error, so an empty blob must be a non-nil slice.
type BlobStore interface {
	Get(ctx context.Context, key string) ([]byte, error)
	// GetStream returns a stream that the caller closes, possibly while a Read
	// is in progress. ctx covers the stream's lifetime.
	GetStream(ctx context.Context, key string) (io.ReadCloser, error)
}

// maxRecursiveDepth bounds recursion. The reference runs out of stack with this
// error at a comparable depth.
const maxRecursiveDepth = 10000

func errNestingTooDeep() error { return RangeErrorf("Maximum call stack size exceeded") }

// BlobCache lets unspill calls share blob reads, including failed ones. The
// zero value is ready to use, and it is safe for concurrent use.
type BlobCache struct {
	mu    sync.Mutex
	reads map[blobIdentity]*blobRead
}

// blobIdentity holds the fields that determine the outcome of a read.
type blobIdentity struct {
	fileKey  string
	encoding BlobEncoding
}

type blobRead struct {
	started chan struct{}
	done    bool
	waiters []*readBatch
	text    string
	err     error
}

// The cache lock orders completions and protects each batch.
type readBatch struct {
	pending int
	err     error
	ready   *sync.Cond
	reads   map[blobIdentity]*blobRead
}

func (b *readBatch) wait() error {
	b.ready.L.Lock()
	defer b.ready.L.Unlock()
	for b.pending != 0 && b.err == nil {
		b.ready.Wait()
	}
	return b.err
}

// startedStore reports when a read has entered the store, so all requests are
// issued in document order before any result is awaited.
type startedStore struct {
	BlobStore
	started chan struct{}
}

func (s startedStore) Get(ctx context.Context, key string) ([]byte, error) {
	close(s.started)
	return s.BlobStore.Get(ctx, key)
}

// start returns the read of blob, beginning it unless it is already cached.
func (c *BlobCache) start(ctx context.Context, blob *BlobRef, store BlobStore, batch *readBatch) *blobRead {
	id := blobIdentity{blob.FileKey, blob.Encoding}
	if read := batch.reads[id]; read != nil {
		return read
	}
	c.mu.Lock()
	if read, ok := c.reads[id]; ok {
		batch.reads[id] = read
		if !read.done {
			batch.pending++
			read.waiters = append(read.waiters, batch)
		} else if batch.err == nil {
			batch.err = read.err
		}
		c.mu.Unlock()
		return read
	}
	if store == nil {
		if batch.err == nil {
			batch.err = missingStore()
		}
		c.mu.Unlock()
		return nil
	}
	batch.pending++
	read := &blobRead{started: make(chan struct{}), waiters: []*readBatch{batch}}
	batch.reads[id] = read
	if c.reads == nil {
		c.reads = map[blobIdentity]*blobRead{}
	}
	c.reads[id] = read
	c.mu.Unlock()
	go func() {
		text, err := readBlobString(ctx, blob, startedStore{store, read.started})
		c.mu.Lock()
		defer c.mu.Unlock()
		read.text, read.err, read.done = text, err, true
		for _, b := range read.waiters {
			b.pending--
			if b.err == nil {
				b.err = err
			}
			if b.pending == 0 || err != nil {
				b.ready.Signal()
			}
		}
		read.waiters = nil
	}()
	<-read.started
	return read
}

func readBlobString(ctx context.Context, blob *BlobRef, store BlobStore) (string, error) {
	data, err := readBlobBytes(ctx, blob, store, -1)
	if err != nil {
		return "", err
	}
	return blobString(blob, data)
}

func blobString(blob *BlobRef, data []byte) (string, error) {
	if blob.Encoding == BlobBase64Binary {
		return base64.StdEncoding.EncodeToString(data), nil
	}
	return DecodeUTF8(data)
}

// UnspillText returns a text value as a string, reading its blobs concurrently.
// cache may be nil. store may be nil if nothing has to be read.
func UnspillText(ctx context.Context, text Value, store BlobStore, cache *BlobCache) (string, error) {
	value, err := UnspillAll(ctx, text, store, cache)
	if err != nil {
		return "", err
	}
	return value.(string), nil
}

// UnspillAll replaces every LazyText in v by its string. v is not modified:
// containers that change are copied and all others are shared, so a value
// without LazyText is returned as is. cache may be nil. Like Promise.all, a
// failed read rejects at once without waiting for the others.
func UnspillAll(ctx context.Context, v Value, store BlobStore, cache *BlobCache) (Value, error) {
	return unspill(ctx, v, store, cache, true, nil)
}

// UnspillFields is [UnspillAll] restricted to the members for which match
// returns true, each with everything below it. match is called in document
// order with the original parent, and only for members whose value is an array,
// an object or LazyText.
func UnspillFields(ctx context.Context, v Value, store BlobStore, match func(parent *Object, key string) bool) (Value, error) {
	if !ContainsLazyText(v) {
		return v, nil
	}
	return unspill(ctx, v, store, nil, false, match)
}

func unspill(ctx context.Context, v Value, store BlobStore, cache *BlobCache, all bool, match func(*Object, string) bool) (Value, error) {
	if cache == nil {
		cache = &BlobCache{}
	}
	batch := &readBatch{ready: sync.NewCond(&cache.mu), reads: make(map[blobIdentity]*blobRead)}
	var reads []*blobRead
	u := unspiller{match: match, start: func(blob *BlobRef) {
		reads = append(reads, cache.start(ctx, blob, store, batch))
	}}
	var result Value
	result, _, err := u.visit(v, all, 0, func(text Value) { result = text })
	if err != nil {
		return nil, err
	}
	if err := batch.wait(); err != nil {
		return nil, err
	}
	for _, slot := range u.slots {
		parts := make([]string, 0, len(slot.text.chunkList()))
		for _, chunk := range slot.text.chunkList() {
			if chunk.Blob == nil {
				parts = append(parts, chunk.Text)
				continue
			}
			parts = append(parts, reads[0].text)
			reads = reads[1:]
		}
		slot.fill(Concat(parts...))
	}
	return result, nil
}

// unspiller copies the containers on the way to each LazyText that is to be
// replaced and records where its string belongs.
type unspiller struct {
	start func(*BlobRef)
	match func(parent *Object, key string) bool
	slots []unspillSlot
}

type unspillSlot struct {
	text LazyText
	fill func(Value)
}

// visit returns the value to use in place of v, which is v itself unless
// changed is set. A LazyText to be replaced is delivered through fill once its
// string is known. all is set inside a matched member.
func (u *unspiller) visit(v Value, all bool, depth int, fill func(text Value)) (replacement Value, changed bool, err error) {
	if depth > maxRecursiveDepth {
		return nil, false, errNestingTooDeep()
	}
	switch v := v.(type) {
	case LazyText:
		if all {
			for blob := range v.blobs {
				u.start(blob)
			}
			u.slots = append(u.slots, unspillSlot{v, fill})
		}
		return v, all, nil
	case *Array:
		copied := v
		for i, item := range v.All() {
			item, changed, err := u.visit(item, all, depth+1, func(text Value) { copied.items[i] = text })
			if err != nil {
				return nil, false, err
			}
			if changed {
				if copied == v {
					copied = v.ShallowCopy()
				}
				copied.items[i] = item
			}
		}
		return copied, copied != v, nil
	case *Object:
		if v == nil {
			break
		}
		copied := v
		for i, member := range v.members {
			switch member.Value.(type) {
			case LazyText, *Array, *Object:
			default:
				continue
			}
			item, changed, err := u.visit(member.Value, all || u.match(v, member.Key), depth+1, func(text Value) { copied.members[i].Value = text })
			if err != nil {
				return nil, false, err
			}
			if changed {
				if copied == v {
					copied = v.ShallowCopy()
				}
				copied.members[i].Value = item
			}
		}
		return copied, copied != v, nil
	}
	return v, false, nil
}

// LazyTextBlobError identifies a missing store, failed read or unavailable blob.
type LazyTextBlobError struct {
	Message string
	Cause   error
}

func (e *LazyTextBlobError) Error() string     { return e.Message }
func (e *LazyTextBlobError) ErrorName() string { return "LazyTextBlobError" }
func (e *LazyTextBlobError) Unwrap() error     { return e.Cause }

func missingStore() error {
	return &LazyTextBlobError{Message: "Cannot unspill LazyText without a fileStore"}
}

type rangeGetter interface {
	GetRange(context.Context, string, int64, int64) ([]byte, error)
}

// A negative length requests the whole blob.
func readBlobBytes(ctx context.Context, blob *BlobRef, store BlobStore, length int64) ([]byte, error) {
	if store == nil {
		return nil, missingStore()
	}
	var data []byte
	var err error
	if ranged, ok := store.(rangeGetter); ok && length >= 0 {
		data, err = ranged.GetRange(ctx, blob.FileKey, 0, length)
	} else {
		data, err = store.Get(ctx, blob.FileKey)
		if length >= 0 && int64(len(data)) > length {
			data = data[:length]
		}
	}
	if err != nil {
		return nil, &LazyTextBlobError{"Failed to read external lazy-text blob: " + blob.FileKey, err}
	}
	if data == nil {
		return nil, &LazyTextBlobError{Message: "External lazy-text blob missing: " + blob.FileKey}
	}
	return data, nil
}
