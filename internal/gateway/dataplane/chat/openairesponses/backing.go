package openairesponses

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

type storedItem = repo.StoredOpenAIResponsesItem
type snapshot = repo.StoredOpenAIResponsesSnapshot
type hasher = repo.OpenAIResponsesContentHasher
type backing interface {
	durable() bool
	lookupItems(context.Context, string, []string, []string) ([]storedItem, error)
	insertItems(context.Context, []storedItem) error
	refreshItems(context.Context, []storedItem, float64) error
	lookupSnapshot(context.Context, string, string) (*snapshot, error)
	insertSnapshot(context.Context, snapshot) error
}

func snapshotLookupID(raw j.Value, durable bool) (string, error) {
	// Node SQLite treats arrays and objects as named bindings. Connection
	// memory uses the string form of the ID for its scoped key.
	if durable {
		if j.IsRawJSON(raw) {
			return "", fmt.Errorf("Unknown named parameter 'rawJSON'")
		}
		switch v := raw.(type) {
		case *j.Array:
			if v.Len() > 0 {
				return "", fmt.Errorf("Unknown named parameter '0'")
			}
		case *j.Object:
			for key := range v.All() {
				return "", fmt.Errorf("Unknown named parameter '%s'", key)
			}
		}
	}
	return protocol.ToString(raw)
}

type repoBacking struct {
	db     *repo.Repo
	cutoff int64
	source platform.FileStore
}

func durableBacking(db *repo.Repo, startedAt, retention int64, source platform.FileStore) (backing, error) {
	if retention == 0 {
		return nil, nil
	}
	cutoff, err := repo.OpenAIResponsesStateCutoff(float64(startedAt), float64(retention))
	if err != nil {
		return nil, err
	}
	return &repoBacking{db, int64(cutoff), source}, nil
}
func (*repoBacking) durable() bool { return true }
func (b *repoBacking) lookupItems(ctx context.Context, key string, ids, hashes []string) ([]storedItem, error) {
	rowsByKey, err := concurrentMap([]func() ([]storedItem, error){
		func() ([]storedItem, error) { return b.db.OpenAIResponsesItems.LookupMany(ctx, key, ids, b.cutoff) },
		func() ([]storedItem, error) {
			return b.db.OpenAIResponsesItems.LookupManyByItemHash(ctx, key, hashes, b.cutoff)
		},
	}, func(query func() ([]storedItem, error)) ([]storedItem, error) { return query() })
	if err != nil {
		return nil, err
	}
	byID, byHash := rowsByKey[0], rowsByKey[1]
	index := map[string]int{}
	var rows []storedItem
	for _, r := range append(byID, byHash...) {
		k := itemKey(r)
		if i, ok := index[k]; ok {
			rows[i] = r
		} else {
			index[k] = len(rows)
			rows = append(rows, r)
		}
	}
	return rows, nil
}
func (b *repoBacking) insertItems(ctx context.Context, rows []storedItem) error {
	return b.db.OpenAIResponsesItems.InsertMany(ctx, rows, b.cutoff, b.source)
}
func (b *repoBacking) refreshItems(ctx context.Context, rows []storedItem, now float64) error {
	return b.db.OpenAIResponsesItems.RefreshMany(ctx, rows, now, b.cutoff)
}
func (b *repoBacking) lookupSnapshot(ctx context.Context, key, id string) (*snapshot, error) {
	return b.db.OpenAIResponsesSnapshots.Lookup(ctx, key, id, b.cutoff)
}
func (b *repoBacking) insertSnapshot(ctx context.Context, row snapshot) error {
	return b.db.OpenAIResponsesSnapshots.Insert(ctx, row)
}

type sessionMemory struct {
	items     map[string]storedItem
	snapshots map[string]snapshot
}

func newSessionMemory() *sessionMemory {
	return &sessionMemory{map[string]storedItem{}, map[string]snapshot{}}
}

type memoryBacking struct {
	*sessionMemory
	hash hasher
}

func (m *sessionMemory) scoped(h hasher) *memoryBacking { return &memoryBacking{m, h} }
func (*memoryBacking) durable() bool                    { return false }
func itemKey(r storedItem) string                       { return repo.ScopedOpenAIResponsesKey(r.APIKeyID, r.ID) }
func (m *memoryBacking) lookupItems(_ context.Context, key string, ids, hashes []string) ([]storedItem, error) {
	if len(ids) == 0 && len(hashes) == 0 {
		return nil, nil
	}
	var out []storedItem
	wanted := map[string]bool{}
	for _, id := range ids {
		if wanted[id] {
			continue
		}
		wanted[id] = true
		if len(hashes) == 0 {
			if row, ok := m.items[repo.ScopedOpenAIResponsesKey(key, id)]; ok {
				out = append(out, row.Clone())
			}
		}
	}
	if len(hashes) > 0 {
		byHash := map[string]bool{}
		for _, h := range hashes {
			byHash[h] = true
		}
		for _, row := range m.items {
			if row.APIKeyID == key && (wanted[row.ID] || byHash[row.ItemHash]) {
				out = append(out, row.Clone())
			}
		}
	}
	slices.SortFunc(out, func(a, b storedItem) int { return cmp.Compare(repo.CompareOpenAIResponsesItemsByFreshness(a, b), 0) })
	return out, nil
}
func (m *memoryBacking) insertItems(_ context.Context, rows []storedItem) error {
	staged := map[string]storedItem{}
	for _, row := range rows {
		k := itemKey(row)
		at, err := repo.QuantizeOpenAIResponsesRefreshedAt(row.RefreshedAt)
		if err != nil {
			return err
		}
		row.RefreshedAt = float64(at)
		old, ok := staged[k]
		if !ok {
			old, ok = m.items[k]
		}
		if ok {
			if err := m.hash.AssertSameItem(old, row); err != nil {
				return err
			}
			old.RefreshedAt = max(old.RefreshedAt, row.RefreshedAt)
			staged[k] = old
		} else {
			staged[k] = row
		}
	}
	for k, v := range staged {
		if _, exists := m.items[k]; !exists {
			v = v.Clone()
		}
		m.items[k] = v
	}
	return nil
}
func (m *memoryBacking) refreshItems(_ context.Context, rows []storedItem, now float64) error {
	for _, r := range rows {
		if _, ok := m.items[itemKey(r)]; !ok {
			return fmt.Errorf("OpenAI Responses item disappeared before retention refresh: %s", r.ID)
		}
	}
	for _, r := range rows {
		k := itemKey(r)
		old := m.items[k]
		if err := m.hash.AssertSameItem(old, r); err != nil {
			return err
		}
		old.RefreshedAt = max(old.RefreshedAt, now)
		m.items[k] = old
	}
	return nil
}
func (m *memoryBacking) lookupSnapshot(_ context.Context, key, id string) (*snapshot, error) {
	if row, ok := m.snapshots[repo.ScopedOpenAIResponsesKey(key, id)]; ok {
		return new(row.Clone()), nil
	}
	return nil, nil
}
func (m *memoryBacking) insertSnapshot(_ context.Context, row snapshot) error {
	at, err := repo.QuantizeOpenAIResponsesRefreshedAt(row.RefreshedAt)
	if err != nil {
		return err
	}
	row.RefreshedAt = float64(at)
	k := repo.ScopedOpenAIResponsesKey(row.APIKeyID, row.ID)
	if old, ok := m.snapshots[k]; ok && old.RefreshedAt >= row.RefreshedAt {
		return nil
	}
	for key, s := range m.snapshots {
		if s.APIKeyID == row.APIKeyID {
			delete(m.snapshots, key)
		}
	}
	m.snapshots[k] = row.Clone()
	m.prune()
	return nil
}
func (m *sessionMemory) evictSnapshot(key, id string) {
	delete(m.snapshots, repo.ScopedOpenAIResponsesKey(key, id))
	m.prune()
}
func (m *sessionMemory) prune() {
	keep := map[string]bool{}
	for _, s := range m.snapshots {
		for _, id := range s.ItemIDStrings() {
			keep[repo.ScopedOpenAIResponsesKey(s.APIKeyID, id)] = true
		}
	}
	for k := range m.items {
		if !keep[k] {
			delete(m.items, k)
		}
	}
}

type backingFactoryKey struct{}
