package server

import (
	"container/list"
	"sync"
)

const (
	maxCompressedCacheBytes   = 32 << 20
	maxCompressedCacheEntries = 512
)

type compressedAsset struct {
	key  string
	data []byte
}

type assetCompression struct {
	done chan struct{}
	data []byte
	err  error
}

type compressedAssetCache struct {
	brotli   *staticBrotliStore
	mu       sync.Mutex
	entries  map[string]*list.Element
	recency  list.List
	total    int
	pending  map[string]*assetCompression
	readFile func(string) ([]byte, error)
}

func newCompressedAssetCache(readFile func(string) ([]byte, error)) *compressedAssetCache {
	return &compressedAssetCache{entries: make(map[string]*list.Element), pending: make(map[string]*assetCompression), readFile: readFile}
}

// get and set run under the same lock as the pending lookup.
func (c *compressedAssetCache) get(key string) []byte {
	e := c.entries[key]
	if e == nil {
		return nil
	}
	c.recency.MoveToBack(e)
	return e.Value.(compressedAsset).data
}

func (c *compressedAssetCache) remove(e *list.Element) {
	item := c.recency.Remove(e).(compressedAsset)
	delete(c.entries, item.key)
	c.total -= len(item.data)
}

func (c *compressedAssetCache) set(key string, data []byte) {
	if len(data) > maxCompressedCacheBytes {
		return
	}
	if e := c.entries[key]; e != nil {
		c.remove(e)
	}
	for len(c.entries) >= maxCompressedCacheEntries || c.total+len(data) > maxCompressedCacheBytes {
		c.remove(c.recency.Front())
	}
	c.entries[key] = c.recency.PushBack(compressedAsset{key, data})
	c.total += len(data)
}

func (c *compressedAssetCache) getOrCompress(key, path, encoding string) ([]byte, error) {
	c.mu.Lock()
	if data := c.get(key); data != nil {
		c.mu.Unlock()
		return data, nil
	}
	if p := c.pending[key]; p != nil {
		c.mu.Unlock()
		<-p.done
		return p.data, p.err
	}
	p := &assetCompression{done: make(chan struct{})}
	c.pending[key] = p
	c.mu.Unlock()

	raw, err := c.readFile(path)
	if err == nil && encoding == "br" && c.brotli != nil {
		p.data = c.brotli.lookup(raw)
	}
	if err == nil && p.data == nil {
		p.data, err = compressBuffer(raw, encoding)
	}
	p.err = err
	c.mu.Lock()
	if err == nil {
		c.set(key, p.data)
	}
	delete(c.pending, key)
	close(p.done)
	c.mu.Unlock()
	return p.data, err
}
