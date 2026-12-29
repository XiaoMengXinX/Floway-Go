package hosts

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

const virtualRoot = inboundPackRoot + "virtual/"

func virtualID(key string) (string, bool) {
	tail, ok := strings.CutPrefix(key, virtualRoot)
	if !ok {
		return "", false
	}
	id, _, ok := strings.Cut(tail, "/")
	return id, ok
}

type connectionPacks struct {
	base     platform.FileStore
	mu       sync.Mutex
	owners   map[string]*inboundOffload
	order    []string
	retiring map[string]bool
}

func newConnectionPacks(base platform.FileStore) *connectionPacks {
	return &connectionPacks{base: base, owners: make(map[string]*inboundOffload), retiring: make(map[string]bool)}
}
func (p *connectionPacks) register(o *inboundOffload) error {
	if o.pack == nil || o.pack.PackFileKey() == "" || o.stagedAt == nil {
		return fmt.Errorf("ConnectionInboundPackPool: cannot register uncommitted pack (%s)", o.id)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.owners[o.id] = o
	p.order = append(p.order, o.id)
	return nil
}
func (p *connectionPacks) size() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.owners)
}
func (p *connectionPacks) expired(keys map[string]bool, now int64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key := range keys {
		if id, ok := virtualID(key); ok {
			o := p.owners[id]
			if o == nil || p.retiring[id] || now >= *o.stagedAt+(3*time.Hour).Milliseconds() {
				return true
			}
		}
	}
	return false
}
func (p *connectionPacks) retire(keys map[string]bool) []string {
	keep := map[string]bool{}
	for key := range keys {
		if id, ok := virtualID(key); ok {
			keep[id] = true
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var ids []string
	for _, id := range p.order {
		if !keep[id] && !p.retiring[id] {
			p.retiring[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}
func (p *connectionPacks) remove(ids []string) ([]*inboundOffload, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var sessions []*inboundOffload
	defer func() { p.order = slices.DeleteFunc(p.order, func(id string) bool { return p.owners[id] == nil }) }()
	for _, id := range ids {
		o := p.owners[id]
		if o == nil {
			return nil, fmt.Errorf("ConnectionInboundPackPool: unknown pack id (%s)", id)
		}
		delete(p.owners, id)
		delete(p.retiring, id)
		sessions = append(sessions, o)
	}
	return sessions, nil
}
func (p *connectionPacks) discardAll(ctx context.Context) {
	p.mu.Lock()
	sessions := make([]*inboundOffload, 0, len(p.owners))
	for _, o := range p.owners {
		sessions = append(sessions, o)
	}
	clear(p.owners)
	clear(p.retiring)
	p.order = nil
	p.mu.Unlock()
	discardSessions(ctx, sessions)
}
func (p *connectionPacks) discard(ctx context.Context, ids []string) error {
	sessions, err := p.remove(ids)
	if err != nil {
		return err
	}
	discardSessions(ctx, sessions)
	return nil
}
func discardSessions(ctx context.Context, sessions []*inboundOffload) {
	var wg sync.WaitGroup
	for _, o := range sessions {
		wg.Go(func() { o.discard(ctx, nil) })
	}
	wg.Wait()
}
func (p *connectionPacks) store(key string) platform.FileStore {
	id, ok := virtualID(key)
	if !ok {
		return p.base
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if o := p.owners[id]; o != nil {
		return o.pack
	}
	return nil
}
func (p *connectionPacks) Get(ctx context.Context, key string) ([]byte, error) {
	if store := p.store(key); store != nil {
		return store.Get(ctx, key)
	}
	return nil, nil
}
func (p *connectionPacks) GetRange(ctx context.Context, key string, offset, length int64) ([]byte, error) {
	if store := p.store(key); store != nil {
		return platform.GetRange(ctx, store, key, offset, length)
	}
	return nil, nil
}
func (p *connectionPacks) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	if store := p.store(key); store != nil {
		return store.GetStream(ctx, key)
	}
	return nil, nil
}
func (p *connectionPacks) GetStreamRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if store := p.store(key); store != nil {
		return platform.GetStreamRange(ctx, store, key, offset, length)
	}
	return nil, nil
}
func readOnlyKey(key string) error {
	return fmt.Errorf("ConnectionInboundPackPool: virtual pack keys are read-only (%s)", key)
}
func (p *connectionPacks) Put(ctx context.Context, key string, data []byte) error {
	if _, ok := virtualID(key); ok {
		return readOnlyKey(key)
	}
	return p.base.Put(ctx, key, data)
}
func (p *connectionPacks) PutStream(ctx context.Context, key string, r io.Reader) error {
	if _, ok := virtualID(key); ok {
		return readOnlyKey(key)
	}
	return p.base.PutStream(ctx, key, r)
}
func (p *connectionPacks) DeleteKeys(ctx context.Context, keys []string) error {
	for _, key := range keys {
		if _, ok := virtualID(key); ok {
			return fmt.Errorf("ConnectionInboundPackPool: virtual pack keys cannot be deleted individually (%s)", key)
		}
	}
	return p.base.DeleteKeys(ctx, keys)
}
