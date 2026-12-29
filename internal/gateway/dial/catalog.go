package dial

import (
	"context"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	proxycfg "github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

type ProxyStore interface {
	List(context.Context) ([]*repo.Proxy, error)
}

type ProxyEntry struct {
	Config        proxycfg.Config
	DialTimeoutMS *int64
}

// ProxyCatalog is a shared view of the proxies parsed so far.
type ProxyCatalog struct {
	mu          sync.RWMutex
	entries     map[string]ProxyEntry
	parseErrors map[string]error
}

// NewProxyCatalog takes ownership of entries.
func NewProxyCatalog(entries map[string]ProxyEntry) *ProxyCatalog {
	return &ProxyCatalog{entries: entries, parseErrors: make(map[string]error)}
}

var emptyProxyCatalog = NewProxyCatalog(nil)

func (c *ProxyCatalog) Lookup(id string) (ProxyEntry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	entry, ok := c.entries[id]
	return entry, ok
}

func (c *ProxyCatalog) ParseError(id string) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.parseErrors[id]
}

func (c *ProxyCatalog) parse(row *repo.Proxy) {
	config, err := proxycfg.ParseURI(row.URL)
	if err != nil {
		c.parseErrors[row.ID] = err
		return
	}
	entry := ProxyEntry{Config: config}
	if row.DialTimeoutSeconds != nil {
		ms := int64(*row.DialTimeoutSeconds * 1000)
		entry.DialTimeoutMS = &ms
	}
	c.entries[row.ID] = entry
}

func LoadProxyCatalog(ctx context.Context, proxies ProxyStore, ids []string) (*ProxyCatalog, error) {
	if len(ids) == 0 {
		return emptyProxyCatalog, nil
	}
	rows, err := proxies.List(ctx)
	if err != nil {
		return nil, err
	}
	referenced := make(map[string]bool, len(ids))
	for _, id := range ids {
		referenced[id] = true
	}
	catalog := NewProxyCatalog(make(map[string]ProxyEntry))
	for _, row := range rows {
		if referenced[row.ID] {
			catalog.parse(row)
		}
	}
	return catalog, nil
}

// lazy shares the in-flight result, retaining it only on success.
type lazy[T any] struct {
	mu      sync.Mutex
	current *load[T]
}

type load[T any] struct {
	done       chan struct{}
	value      T
	err        error
	panicValue any
}

func (l *lazy[T]) get(ctx context.Context, build func(context.Context) (T, error)) (T, error) {
	l.mu.Lock()
	current := l.current
	if current != nil {
		l.mu.Unlock()
		<-current.done
		if current.panicValue != nil {
			panic(current.panicValue)
		}
		return current.value, current.err
	}
	current = &load[T]{done: make(chan struct{})}
	l.current = current
	l.mu.Unlock()
	// Platform accessors panic before initialization. Release all waiting callers
	// with the same failure, just as for an error returned by the store.
	defer func() {
		current.panicValue = recover()
		if current.err != nil || current.panicValue != nil {
			l.mu.Lock()
			l.current = nil
			l.mu.Unlock()
		}
		close(current.done)
		if current.panicValue != nil {
			panic(current.panicValue)
		}
	}()
	current.value, current.err = build(context.WithoutCancel(ctx))
	return current.value, current.err
}

type SharedProxyCatalog struct {
	proxies ProxyStore
	rows    lazy[map[string]*repo.Proxy]
	catalog *ProxyCatalog
}

func NewSharedProxyCatalog(proxies ProxyStore) *SharedProxyCatalog {
	return &SharedProxyCatalog{proxies: proxies, catalog: NewProxyCatalog(make(map[string]ProxyEntry))}
}

func (s *SharedProxyCatalog) list(ctx context.Context) (map[string]*repo.Proxy, error) {
	rows, err := s.proxies.List(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*repo.Proxy, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	return byID, nil
}

// EnsureProxies adds requested IDs to the same catalog on every call. All
// lookups, including misses, use the first successful listing.
func (s *SharedProxyCatalog) EnsureProxies(ctx context.Context, ids []string) (*ProxyCatalog, error) {
	if len(ids) == 0 {
		return emptyProxyCatalog, nil
	}
	rows, err := s.rows.get(ctx, s.list)
	if err != nil {
		return nil, err
	}
	c := s.catalog
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, id := range ids {
		if _, ok := c.entries[id]; ok || c.parseErrors[id] != nil {
			continue
		}
		if row := rows[id]; row != nil {
			c.parse(row)
		}
	}
	return c, nil
}
