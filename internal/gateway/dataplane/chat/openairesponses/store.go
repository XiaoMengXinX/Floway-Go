package openairesponses

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

type persistedItem struct {
	row *storedItem
	day float64
}

type stateStore struct {
	key              string
	hasher           hasher
	reads, writes    []backing
	loaded           map[string]*storedItem
	byHash           map[string]*storedItem
	staged, previous []string
	committed        map[backing]map[string]persistedItem
	hashes           map[*j.Object]string
	now              func() time.Time
	hasExpiredBlobs  func(j.Value) bool
}

func httpSessionWritesState(retention int64, store any) bool { return retention != 0 && store != false }
func newStateStore(key string, h hasher, memory *sessionMemory, durable backing, store any) *stateStore {
	s := &stateStore{key: key, hasher: h, loaded: map[string]*storedItem{}, byHash: map[string]*storedItem{}, committed: map[backing]map[string]persistedItem{}, hashes: map[*j.Object]string{}, now: time.Now}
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
	for _, b := range s.reads {
		s.committed[b] = map[string]persistedItem{}
	}
	return s
}
func createStore(ctx context.Context, services *c.GatewayServices, memory *sessionMemory, store any) (*stateStore, error) {
	auth := services.Auth
	h, err := c.ResponsesContentHasherFor(auth)
	if err != nil {
		return nil, err
	}
	factory, ok := ctx.Value(backingFactoryKey{}).(func(*repo.Repo, int64, int64, platform.FileStore) (backing, error))
	if !ok {
		factory = durableBacking
	}
	b, err := factory(services.GatewayRepo, services.StartedAt.UnixMilli(), auth.ClientSettings.OpenAIResponsesRetentionSeconds.Value, services.FileStore)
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
func (s *stateStore) rememberItem(row *storedItem) {
	s.loaded[row.ID] = row
	if old := s.byHash[row.ItemHash]; old == nil || repo.CompareOpenAIResponsesItemsByFreshness(*row, *old) < 0 {
		s.byHash[row.ItemHash] = row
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
			if old := s.loaded[row.ID]; old != nil && old.RefreshedAt >= row.RefreshedAt {
				continue
			}
			owned := row.Clone()
			s.rememberItem(&owned)
			s.committed[b][row.ID] = persistedItem{&owned, row.RefreshedAt}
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
		rows, err := s.resolveItems(ids)
		if len(ids) != rawIDs.Len() || err != nil {
			continue
		}
		result := row.Clone()
		if s.writesState() && !s.expiredSnapshot(rows) {
			now := s.timestamp()
			if err := s.commitAndRefreshItems(ctx, rows, now); err != nil {
				return nil, err
			}
			renewed := *row
			renewed.RefreshedAt = now
			if err := s.writeAll(func(dest backing) error {
				if dest == b && row.RefreshedAt >= now {
					return nil
				}
				return dest.insertSnapshot(ctx, renewed)
			}); err != nil {
				return nil, err
			}
			result.RefreshedAt = max(row.RefreshedAt, now)
		}
		s.previous = ids
		return &result, nil
	}
	return nil, nil
}

// Backfill can read virtual blobs. Leave rejection to the hydrated input
// check so a missing item still takes precedence over connection expiry.
func (s *stateStore) expiredSnapshot(rows []*storedItem) bool {
	if s.hasExpiredBlobs == nil {
		return false
	}
	items := j.NewArray()
	for _, row := range rows {
		items.Append(row.Payload.Field("item"))
	}
	return s.hasExpiredBlobs(items)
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
			row := s.row(id, item, h).Clone()
			s.rememberItem(&row)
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
	item = j.Clone(item).(*j.Object)
	h, err := s.hasher.HashValue(item)
	if err != nil {
		return "", err
	}
	candidate := s.row(id, item, h)
	row := s.loaded[id]
	if row != nil {
		if err := s.hasher.AssertSameItem(*row, candidate); err != nil {
			return "", err
		}
	} else {
		row = &candidate
	}
	if err := s.commitAndRefreshItems(ctx, []*storedItem{row}, candidate.RefreshedAt); err != nil {
		return "", err
	}
	if row == &candidate {
		s.rememberItem(row)
	}
	return id, nil
}

func (s *stateStore) resolveItems(ids []string) ([]*storedItem, error) {
	seen := map[string]bool{}
	var rows []*storedItem
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		r := s.loaded[id]
		if r == nil {
			return nil, fmt.Errorf("OpenAI Responses snapshot item disappeared before commit: %s", id)
		}
		rows = append(rows, r)
	}
	return rows, nil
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
	rows, err := s.resolveItems(ids)
	if err != nil {
		return err
	}
	if err := s.commitAndRefreshItems(ctx, rows, s.timestamp()); err != nil {
		return err
	}
	at := rows[0].RefreshedAt
	for _, item := range rows[1:] {
		at = min(at, item.RefreshedAt)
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

type itemPlan struct {
	backing            backing
	saved              map[string]persistedItem
	inserts, refreshes []storedItem
	inserted           []*storedItem
}

func (s *stateStore) commitAndRefreshItems(ctx context.Context, rows []*storedItem, now float64) error {
	plans := make([]itemPlan, len(s.writes))
	for i, b := range s.writes {
		plan := &plans[i]
		plan.backing = b
		plan.saved = s.committed[b]
		for _, row := range rows {
			old, ok := plan.saved[row.ID]
			if !ok {
				insert := *row
				insert.RefreshedAt = max(insert.RefreshedAt, now)
				plan.inserts = append(plan.inserts, insert)
				plan.inserted = append(plan.inserted, row)
				continue
			}
			if old.row != row {
				if err := s.hasher.AssertSameItem(*old.row, *row); err != nil {
					return err
				}
			}
			if old.day < now {
				plan.refreshes = append(plan.refreshes, row.Clone())
			}
		}
	}
	for _, plan := range plans {
		if len(plan.inserts) == 0 {
			continue
		}
		if err := plan.backing.insertItems(ctx, plan.inserts); err != nil {
			return err
		}
		for i, r := range plan.inserts {
			row := plan.inserted[i]
			plan.saved[r.ID] = persistedItem{row, r.RefreshedAt}
		}
	}
	var wg sync.WaitGroup
	errs := make([]error, len(plans))
	for i, plan := range plans {
		if len(plan.refreshes) == 0 {
			continue
		}
		wg.Go(func() {
			if err := plan.backing.refreshItems(ctx, plan.refreshes, now); err != nil {
				errs[i] = err
				return
			}
			for _, r := range plan.refreshes {
				plan.saved[r.ID] = persistedItem{s.loaded[r.ID], now}
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	for _, row := range rows {
		row.RefreshedAt = max(row.RefreshedAt, now)
	}
	return nil
}
