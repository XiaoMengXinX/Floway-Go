package runtime

import (
	"fmt"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const defaultMaxCachedWebAssetPlugins = 64

func cacheKeyFor(id, sha string) string { return id + ":" + sha }

type webAssets struct {
	id    string
	files *jsonx.Object
}

type PluginWebAssetCache struct {
	mu       sync.Mutex
	versions *jsonx.Object
	capacity float64
}

func NewPluginWebAssetCache(maxCachedPlugins *float64) *PluginWebAssetCache {
	capacity := float64(defaultMaxCachedWebAssetPlugins)
	if maxCachedPlugins != nil {
		capacity = *maxCachedPlugins
	}
	return &PluginWebAssetCache{versions: jsonx.NewInsertionOrderedObject(), capacity: capacity}
}

func (c *PluginWebAssetCache) Get(id, sha, path string) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := cacheKeyFor(id, sha)
	item, ok := c.versions.Get(key)
	if !ok {
		return nil
	}
	c.versions.Delete(key)
	c.versions.Set(key, item)
	data, _ := item.(webAssets).files.Field(path).([]byte)
	return data
}

func (c *PluginWebAssetCache) Populate(id, sha string, manifest, entries *jsonx.Object) (*jsonx.Object, error) {
	files := jsonx.NewInsertionOrderedObject()
	for _, path := range shared.CollectDeclaredWebAssetPaths(manifest) {
		data := entries.Field(path)
		if data == jsonx.Undefined {
			return nil, fmt.Errorf("Plugin \"%s\" archive is missing declared web asset \"%s\"", id, path)
		}
		files.Set(path, data)
	}
	if files.Len() > 0 && c.capacity > 0 {
		c.mu.Lock()
		defer c.mu.Unlock()
		key := cacheKeyFor(id, sha)
		c.versions.Delete(key)
		for float64(c.versions.Len()) >= c.capacity {
			for first := range c.versions.All() {
				c.versions.Delete(first)
				break
			}
		}
		c.versions.Set(key, webAssets{id, files})
	}
	return files, nil
}

func (c *PluginWebAssetCache) Delete(id, sha string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.versions.Delete(cacheKeyFor(id, sha))
}

func (c *PluginWebAssetCache) EvictPlugin(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, key := range c.versions.Keys() {
		if c.versions.Field(key).(webAssets).id == id {
			c.versions.Delete(key)
		}
	}
}

func (c *PluginWebAssetCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.versions = jsonx.NewInsertionOrderedObject()
}
