package openairesponses

import (
	"context"
	"fmt"
	"slices"
	"time"

	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

type stateStore struct {
	key              string
	hasher           hasher
	reads, writes    []backing
	loaded           map[string]*storedItem
	byHash           map[string]*storedItem
	staged, previous []string
	committed        map[string]bool
	hashes           map[*j.Object]string
	now              func() time.Time
}

func httpSessionWritesState(retention int64, store any) bool { return retention != 0 && store != false }
func newStateStore(key string, h hasher, memory *sessionMemory, durable backing, store any) *stateStore {
	s := &stateStore{key: key, hasher: h, loaded: map[string]*storedItem{}, byHash: map[string]*storedItem{}, committed: map[string]bool{}, hashes: map[*j.Object]string{}, now: time.Now}
	if memory != nil {
		b := memory.scoped(h)
		s.reads = append(s.reads, b)
		s.writes = append(s.writes, b)
	}
	if durable != nil {
		s.reads = append(s.reads, durable)
		if store != false {
			s.writes = append(s.writes, durable)
		}
	}
	return s
}
func createStore(ctx context.Context, services *c.GatewayServices, memory *sessionMemory, store any) (*stateStore, error) {
	auth := services.Auth
	h, err := c.ResponsesContentHasherFor(auth)
	if err != nil {
		return nil, err
	}
	factory, ok := ctx.Value(backingFactoryKey{}).(func(*repo.Repo, int64, int64) (backing, error))
	if !ok {
		factory = durableBacking
	}
	b, err := factory(services.GatewayRepo, services.StartedAt.UnixMilli(), auth.ClientSettings.OpenAIResponsesRetentionSeconds.Value)
	if err != nil {
		return nil, err
	}
	return newStateStore(auth.APIKey.ID, h, memory, b, store), nil
}
func (s *stateStore) apiKeyID() string  { return s.key }
func (s *stateStore) writesState() bool { return len(s.writes) > 0 }
func (s *stateStore) writesDurableState() bool {
	return slices.ContainsFunc(s.writes, func(b backing) bool { return b.durable() })
}
func (s *stateStore) timestamp() float64 {
	v, err := repo.QuantizeOpenAIResponsesRefreshedAt(float64(s.now().UnixMilli()))
	if err != nil {
		panic(err)
	}
	return float64(v)
}
func (s *stateStore) getItemByID(id string) *j.Object {
	if row := s.loaded[id]; row != nil {
		return obj(row.Clone().Payload, "item")
	}
	return nil
}
func (s *stateStore) hashInputItem(item *j.Object) (string, error) {
	if h, ok := s.hashes[item]; ok {
		return h, nil
	}
	h, err := s.hasher.HashValue(item)
	if err == nil {
		s.hashes[item] = h
	}
	return h, err
}
func (s *stateStore) rememberItem(row storedItem) {
	if old := s.loaded[row.ID]; old != nil && old.RefreshedAt >= row.RefreshedAt {
		return
	}
	copy := row.Clone()
	s.loaded[row.ID] = &copy
	if old := s.byHash[row.ItemHash]; old == nil || repo.CompareOpenAIResponsesItemsByFreshness(row, *old) < 0 {
		s.byHash[row.ItemHash] = &copy
	}
}
func (s *stateStore) loadItems(ctx context.Context, ids, hashes []string) error {
	remaining := slices.Clone(ids)
	for _, b := range s.reads {
		remaining = slices.DeleteFunc(remaining, func(id string) bool { return s.loaded[id] != nil })
		if len(remaining) == 0 && len(hashes) == 0 {
			break
		}
		rows, err := b.lookupItems(ctx, s.key, remaining, hashes)
		if err != nil {
			return err
		}
		for _, row := range rows {
			s.rememberItem(row)
		}
	}
	return nil
}
func (s *stateStore) loadSnapshot(ctx context.Context, id string) (*snapshot, error) {
	for _, b := range s.reads {
		row, err := b.lookupSnapshot(ctx, s.key, id)
		if err != nil {
			return nil, err
		}
		if row == nil {
			continue
		}
		row = new(row.Clone())
		rawIDs, ok := row.ItemIDs.(*j.Array)
		if !ok {
			if row.ItemIDs == nil {
				return nil, j.TypeErrorf("Cannot read properties of null (reading 'filter')")
			}
			return nil, j.TypeErrorf("query.ids.filter is not a function")
		}
		ids := row.ItemIDStrings()
		if err = s.loadItems(ctx, ids, nil); err != nil {
			return nil, err
		}
		var rows []storedItem
		for _, id := range ids {
			if r := s.loaded[id]; r != nil {
				rows = append(rows, r.Clone())
			}
		}
		if len(rows) != rawIDs.Len() {
			continue
		}
		if s.writesState() {
			now := s.timestamp()
			if err = s.commitAndRefreshItems(ctx, rows, now); err != nil {
				return nil, err
			}
			renewed := *row
			renewed.RefreshedAt = now
			if err = s.writeAll(func(b backing) error { return b.insertSnapshot(ctx, renewed) }); err != nil {
				return nil, err
			}
			row.RefreshedAt = max(row.RefreshedAt, now)
		}
		s.previous = slices.Clone(ids)
		return new(row.Clone()), nil
	}
	return nil, nil
}
func (s *stateStore) loadInputItems(ctx context.Context, source, original *j.Array) error {
	var ids, hashes []string
	seenIDs, seenHashes := map[string]bool{}, map[string]bool{}
	for _, v := range source.All() {
		if id := itemID(v.(*j.Object)); id != "" && !seenIDs[id] {
			seenIDs[id] = true
			ids = append(ids, id)
		}
	}
	if s.writesState() {
		for _, v := range original.All() {
			o := v.(*j.Object)
			if itemID(o) == "" && o.Field("type") != "item_reference" && o.Field("type") != "compaction_trigger" {
				h, err := s.hashInputItem(o)
				if err != nil {
					return err
				}
				if !seenHashes[h] {
					seenHashes[h] = true
					hashes = append(hashes, h)
				}
			}
		}
	}
	return s.loadItems(ctx, ids, hashes)
}
func (s *stateStore) stageInputItems(items *j.Array) error {
	if !s.writesState() {
		return nil
	}
	for _, v := range items.All() {
		if err := s.stageInputItem(v.(*j.Object)); err != nil {
			return err
		}
	}
	return nil
}
func (s *stateStore) row(id string, item *j.Object, h string) storedItem {
	return storedItem{ID: id, APIKeyID: s.key, Payload: j.NewObject(j.M("item", item)), ItemHash: h, RefreshedAt: s.timestamp()}
}
func (s *stateStore) stageInputItem(item *j.Object) error {
	if item.Field("type") == "compaction_trigger" {
		return nil
	}
	id := itemID(item)
	if s.loaded[id] == nil {
		if item.Field("type") == "item_reference" {
			text, err := protocol.ToString(item.Field("id"))
			if err != nil {
				return err
			}
			return fmt.Errorf("Cannot stage unresolved OpenAI Responses item_reference id=%s", text)
		}
		h, err := s.hashInputItem(item)
		if err != nil {
			return err
		}
		if id == "" {
			if existing := s.byHash[h]; existing != nil {
				id = existing.ID
			} else {
				id = createStorageKey()
			}
		}
		if s.loaded[id] == nil {
			s.rememberItem(s.row(id, item, h))
		}
	}
	s.staged = append(s.staged, id)
	return nil
}
func (s *stateStore) persistOutputItem(ctx context.Context, item *j.Object) (string, error) {
	id := itemID(item)
	if id == "" {
		kind, err := protocol.ToString(item.Field("type"))
		if err != nil {
			return "", err
		}
		return "", j.TypeErrorf("OpenAI Responses %s output has no id", kind)
	}
	if !s.writesState() {
		return id, nil
	}
	h, err := s.hashInputItem(item)
	if err != nil {
		return "", err
	}
	row := s.row(id, item, h)
	if err = s.commitItems(ctx, []storedItem{row}); err != nil {
		return "", err
	}
	s.rememberItem(row)
	return id, nil
}
func (s *stateStore) commitSnapshot(ctx context.Context, id string, replace bool, output []string) error {
	if !s.writesState() {
		return nil
	}
	ids := output
	if !replace {
		ids = slices.Concat(s.previous, s.staged, output)
	}
	if len(ids) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var rows []storedItem
	for _, k := range ids {
		if seen[k] {
			continue
		}
		seen[k] = true
		r := s.loaded[k]
		if r == nil {
			return fmt.Errorf("OpenAI Responses snapshot item disappeared before commit: %s", k)
		}
		rows = append(rows, r.Clone())
	}
	if err := s.commitAndRefreshItems(ctx, rows, s.timestamp()); err != nil {
		return err
	}
	at := s.loaded[ids[0]].RefreshedAt
	for _, k := range ids {
		at = min(at, s.loaded[k].RefreshedAt)
	}
	row := snapshot{ID: id, APIKeyID: s.key, ItemIDs: snapshotItemIDs(ids), RefreshedAt: at}
	return s.writeAll(func(b backing) error { return b.insertSnapshot(ctx, row) })
}

func snapshotItemIDs(ids []string) *j.Array {
	array := j.NewArray()
	for _, id := range ids {
		array.Append(id)
	}
	return array
}
func (s *stateStore) writeAll(fn func(backing) error) error {
	_, err := concurrentMap(s.writes, func(b backing) (struct{}, error) { return struct{}{}, fn(b) })
	return err
}
func (s *stateStore) commitAndRefreshItems(ctx context.Context, rows []storedItem, now float64) error {
	if len(rows) == 0 {
		return nil
	}
	var older []storedItem
	for i, r := range rows {
		if r.RefreshedAt < now {
			if s.committed[r.ID] {
				older = append(older, r)
			}
			rows[i].RefreshedAt = now
		}
	}
	if err := s.commitItems(ctx, rows); err != nil {
		return err
	}
	if len(older) != 0 {
		if err := s.writeAll(func(b backing) error { return b.refreshItems(ctx, older, now) }); err != nil {
			return err
		}
	}
	for _, r := range rows {
		s.loaded[r.ID].RefreshedAt = r.RefreshedAt
	}
	return nil
}
func (s *stateStore) commitItems(ctx context.Context, rows []storedItem) error {
	var fresh []storedItem
	for _, r := range rows {
		if !s.committed[r.ID] {
			fresh = append(fresh, r)
			continue
		}
		old := s.loaded[r.ID]
		if old == nil {
			return fmt.Errorf("Committed OpenAI Responses item disappeared from request state: %s", r.ID)
		}
		if err := s.hasher.AssertSameItem(*old, r); err != nil {
			return err
		}
	}
	if len(fresh) == 0 {
		return nil
	}
	for _, b := range s.writes {
		if err := b.insertItems(ctx, fresh); err != nil {
			return err
		}
	}
	for _, r := range fresh {
		s.committed[r.ID] = true
	}
	return nil
}
