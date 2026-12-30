package repo

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// StoredUpstream is an upstream in the database.
type StoredUpstream struct {
	shared.UpstreamRecord
	// Version is a random number that changes with everything but the state and
	// failures to refresh the models.
	Version     int64
	ModelsCache UpstreamModelsCacheState
}

// UpstreamMeta is what a list of upstreams shows.
type UpstreamMeta struct {
	ID        string
	Kind      string
	Name      string
	Enabled   bool
	SortOrder float64
	Hue       float64
}

// UpstreamModelsCacheState tells how current the stored models of an upstream
// are. Times are Unix milliseconds.
type UpstreamModelsCacheState struct {
	Revision  *int64 // nil if the models have to be fetched
	FetchedAt *int64 // nil if they have never been fetched
	LastError *UpstreamModelsCacheError
}

// UpstreamModelsCacheError is the last of a sequence of failures.
type UpstreamModelsCacheError struct {
	Message      string
	At           int64
	FailureCount int64
}

// EnabledUpstreamModelsCache is what refreshing the models of an upstream needs.
type EnabledUpstreamModelsCache struct {
	ID          string
	Version     int64
	Kind        string
	Config      jsonx.Value
	ModelsCache UpstreamModelsCacheState
}

// ModelSource is where a model of an upstream comes from.
type ModelSource string

const (
	ManualModel ModelSource = "manual"
	AutoModel   ModelSource = "auto"
)

// UpstreamModelEntry is a model of an upstream.
type UpstreamModelEntry struct {
	Source ModelSource
	Model  shared.Model
}

// UpstreamModelsCacheActionKind is what a write does to the cache state.
type UpstreamModelsCacheActionKind string

const (
	PreserveModelsCache  UpstreamModelsCacheActionKind = "preserve"
	MarkModelsCacheStale UpstreamModelsCacheActionKind = "mark-stale"
	ClearModelsCache     UpstreamModelsCacheActionKind = "clear-cache"
	SetModelsCacheFresh  UpstreamModelsCacheActionKind = "set-fresh"
)

// UpstreamModelsCacheAction is a change of the cache state. The numbers belong to
// [SetModelsCacheFresh].
type UpstreamModelsCacheAction struct {
	Kind      UpstreamModelsCacheActionKind
	Revision  int64
	FetchedAt int64
}

// UpstreamModelsWrite replaces the models of an upstream, unless Models is nil,
// and changes the cache state.
type UpstreamModelsWrite struct {
	Models      []UpstreamModelEntry
	CacheAction UpstreamModelsCacheAction
}

// UpstreamInsertion describes a new upstream.
type UpstreamInsertion struct {
	Upstream     shared.UpstreamRecord
	ManualModels []ManualModelRow
	ModelsWrite  *UpstreamModelsWrite // may be nil
}

// UpstreamReplacement changes an upstream that is still at the version of
// Previous.
type UpstreamReplacement struct {
	Previous *StoredUpstream
	Upstream shared.UpstreamRecord
	// ReplaceState tells whether to write the state. If nil, it is written if it
	// differs from that of Previous.
	ReplaceState *bool
	ManualModels []ManualModelRow     // nil to keep them
	ModelsWrite  *UpstreamModelsWrite // nil to keep models and cache state
}

// UpstreamOrder gives an upstream its SortOrder.
type UpstreamOrder struct {
	ID        string
	SortOrder float64
}

// UpstreamModelsRefresh is the result of fetching the models of a version of an
// upstream.
type UpstreamModelsRefresh struct {
	ID        string
	Version   int64
	Revision  int64
	FetchedAt int64
	Models    []UpstreamModelEntry
}

// UpstreamModelsRefreshFailure is why fetching them failed.
type UpstreamModelsRefreshFailure struct {
	ID      string
	Version int64
	Error   UpstreamModelsRefreshError
}

// UpstreamModelsRefreshError is an error at a time in Unix milliseconds.
type UpstreamModelsRefreshError struct {
	Message string
	At      int64
}

const (
	upstreamStateWriteAttempts = 4
	upstreamOrder              = "sort_order, created_at, id"
	upstreamMetaColumns        = "id, kind, name, enabled, sort_order, hue"
	upstreamColumns            = "id, kind, name, enabled, usage_refresh_interval_minutes, sort_order, created_at, updated_at, version, " +
		"config_json, state_json, option_overrides, disabled_public_model_ids, proxy_fallback_list_json, " +
		"model_prefix, model_prefix_addressable, model_prefix_listed, " + modelsCacheColumns + ", hue"
	modelsCacheColumns = "models_cache_revision, models_cache_fetched_at, models_cache_error_message, models_cache_error_at, models_cache_failure_count"
)

var upstreamColumnsAliased = "u." + strings.ReplaceAll(upstreamColumns, ", ", ", u.")

type modelsCacheRow struct {
	revision, fetchedAt *int64
	errorMessage        *string
	errorAt             *int64
	failureCount        int64
}

func (r *modelsCacheRow) targets() []any {
	return []any{&r.revision, &r.fetchedAt, &r.errorMessage, &r.errorAt, &r.failureCount}
}

func (r *modelsCacheRow) parse(id string) (UpstreamModelsCacheState, error) {
	state := UpstreamModelsCacheState{Revision: r.revision, FetchedAt: r.fetchedAt}
	if r.errorMessage != nil {
		if r.errorAt == nil || r.failureCount < 1 {
			return state, errors.New("Invalid upstream models cache error state for " + id)
		}
		state.LastError = &UpstreamModelsCacheError{*r.errorMessage, *r.errorAt, r.failureCount}
	}
	return state, nil
}

func readUpstreamMeta(scan scanFunc) (*UpstreamMeta, error) {
	var meta UpstreamMeta
	var kind string
	var enabled int64
	err := scan(&meta.ID, &kind, &meta.Name, &enabled, &meta.SortOrder, &meta.Hue)
	if err != nil {
		return nil, err
	}
	meta.Enabled = enabled != 0
	if meta.Kind, err = parseUpstreamKind(meta.ID, kind); err != nil {
		return nil, err
	}
	if _, err := parseUpstreamHue(meta.ID, jsonx.Float(meta.Hue)); err != nil {
		return nil, err
	}
	return &meta, nil
}

// upstreamRow is a row of upstreamColumns.
type upstreamRow struct {
	record                                     StoredUpstream
	kind                                       string
	enabled                                    int64
	config                                     string
	state                                      *string
	optionOverrides, disabledIDs, fallbackList string
	prefix                                     modelPrefixColumns
	cache                                      modelsCacheRow
}

func (r *upstreamRow) targets(extra ...any) []any {
	u := &r.record
	return slices.Concat([]any{
		&u.ID, &r.kind, &u.Name, &r.enabled, &u.UsageRefreshIntervalMinutes, &u.SortOrder, &u.CreatedAt, &u.UpdatedAt, &u.Version,
		&r.config, &r.state, &r.optionOverrides, &r.disabledIDs, &r.fallbackList,
	}, r.prefix.targets(), r.cache.targets(), []any{&u.Hue}, extra)
}

func (r *upstreamRow) parse() (*StoredUpstream, error) {
	u := &r.record
	u.Enabled = r.enabled != 0
	var err error
	if u.Config, err = decodeUpstreamConfig(r.config, u.ID); err != nil {
		return nil, err
	}
	if r.state != nil {
		if u.State, err = decodeUpstreamState(*r.state, u.ID); err != nil {
			return nil, err
		}
	}
	if u.Version < 1 {
		return nil, errors.New("Invalid upstream version for " + u.ID)
	}
	if u.Kind, err = parseUpstreamKind(u.ID, r.kind); err != nil {
		return nil, err
	}
	overrides, err := decodeUpstreamOptionOverrides(r.optionOverrides, u.ID)
	if err != nil {
		return nil, err
	}
	if u.OptionOverrides, err = shared.NormalizeOptionOverrides(overrides); err != nil {
		return nil, err
	}
	disabled, err := decodeDisabledPublicModelIDs(r.disabledIDs, u.ID)
	if err != nil {
		return nil, err
	}
	if u.DisabledPublicModelIDs, err = shared.NormalizeDisabledPublicModelIDs(disabled); err != nil {
		return nil, err
	}
	fallback, err := decodeProxyFallbackList(r.fallbackList, u.ID)
	if err != nil {
		return nil, err
	}
	if u.ProxyFallbackList, err = shared.ParseProxyFallbackList(fallback); err != nil {
		return nil, err
	}
	if u.ModelPrefix, err = r.prefix.parse(u.ID); err != nil {
		return nil, err
	}
	if u.Hue, err = parseUpstreamHue(u.ID, jsonx.Float(u.Hue)); err != nil {
		return nil, err
	}
	if u.ModelsCache, err = r.cache.parse(u.ID); err != nil {
		return nil, err
	}
	return u, nil
}

func readUpstream(scan scanFunc) (*StoredUpstream, error) {
	var row upstreamRow
	if err := scan(row.targets()...); err != nil {
		return nil, err
	}
	return row.parse()
}

// upstreamFields are the serialized fields that inserting and replacing share.
type upstreamFields struct {
	config, optionOverrides, disabledIDs, fallbackList string
	state                                              *string
	prefix                                             modelPrefixColumns
}

func serializeUpstream(upstream *shared.UpstreamRecord) (upstreamFields, error) {
	var fields upstreamFields
	var err error
	if fields.config, err = serializeStoredConfig(upstream.Config); err != nil {
		return fields, err
	}
	if fields.state, err = serializeStoredState(upstream.State); err != nil {
		return fields, err
	}
	fields.fallbackList = encodeProxyFallbackList(shared.NormalizeProxyFallbackList(upstream.ProxyFallbackList))
	if fields.prefix, err = encodeModelPrefixColumns(upstream.ModelPrefix); err != nil {
		return fields, err
	}
	overrides, err := shared.NormalizeOptionOverrides(upstream.OptionOverrides)
	if err != nil {
		return fields, err
	}
	fields.optionOverrides = encodeJSON(canonicalizeStoredJSON(overrides))
	fields.disabledIDs, err = serializeDisabledIDs(upstream.DisabledPublicModelIDs)
	return fields, err
}

func serializeDisabledIDs(ids []string) (string, error) {
	array := jsonx.NewArray()
	for _, id := range ids {
		array.Append(id)
	}
	normalized, err := shared.NormalizeDisabledPublicModelIDs(array)
	return jsonArray(normalized), err
}

// nextRowVersion returns a random version other than previous, which is 0 if
// there is none.
func (d *database) nextRowVersion(previous int64) (int64, error) {
	for {
		data, err := d.randomBytes(8)
		if err != nil {
			return 0, err
		}
		high, low := binary.LittleEndian.Uint32(data), binary.LittleEndian.Uint32(data[4:])
		if version := int64(high&0xFFFF)<<32 + int64(low); version != 0 && version != previous {
			return version, nil
		}
	}
}

// cacheAssignments returns what a statement on upstreams sets for an action. It
// is empty for [PreserveModelsCache].
func cacheAssignments(action UpstreamModelsCacheAction) (assignments string, args []any) {
	const clearError = ", models_cache_error_message = NULL, models_cache_error_at = NULL, models_cache_failure_count = 0"
	switch action.Kind {
	case MarkModelsCacheStale:
		return ", models_cache_revision = NULL" + clearError, nil
	case ClearModelsCache:
		return ", models_cache_revision = NULL, models_cache_fetched_at = NULL" + clearError, nil
	case SetModelsCacheFresh:
		return ", models_cache_revision = ?, models_cache_fetched_at = ?" + clearError, []any{action.Revision, action.FetchedAt}
	}
	return "", nil
}

// UpstreamStore stores upstreams. Lists are in the order of SortOrder, CreatedAt
// and id.
type UpstreamStore struct{ *database }

// List returns all upstreams.
func (s *UpstreamStore) List(ctx context.Context) ([]*StoredUpstream, error) {
	return queryAll(ctx, s.database, readUpstream, "SELECT "+upstreamColumns+" FROM upstreams ORDER BY "+upstreamOrder)
}

// ListIDs returns the ids of all upstreams, even of malformed ones.
func (s *UpstreamStore) ListIDs(ctx context.Context) ([]string, error) {
	return queryAll(ctx, s.database, readColumn[string], "SELECT id FROM upstreams ORDER BY "+upstreamOrder)
}

// ListMeta returns an excerpt of all upstreams.
func (s *UpstreamStore) ListMeta(ctx context.Context) ([]*UpstreamMeta, error) {
	return queryAll(ctx, s.database, readUpstreamMeta, "SELECT "+upstreamMetaColumns+" FROM upstreams ORDER BY "+upstreamOrder)
}

// GetMetaByIDs returns an excerpt of those of the upstreams that exist.
func (s *UpstreamStore) GetMetaByIDs(ctx context.Context, ids []string) ([]*UpstreamMeta, error) {
	if len(ids) == 0 {
		return []*UpstreamMeta{}, nil
	}
	return queryAll(ctx, s.database, readUpstreamMeta, "SELECT "+upstreamMetaColumns+
		" FROM upstreams WHERE id IN (SELECT value FROM json_each(?)) ORDER BY "+upstreamOrder, jsonArray(ids))
}

// GetByID returns an upstream or nil.
func (s *UpstreamStore) GetByID(ctx context.Context, id string) (*StoredUpstream, error) {
	return first(queryAll(ctx, s.database, readUpstream, "SELECT "+upstreamColumns+" FROM upstreams WHERE id = ?", id))
}

// ListEnabledModelsCacheRows returns an excerpt of the enabled upstreams.
func (s *UpstreamStore) ListEnabledModelsCacheRows(ctx context.Context) ([]*EnabledUpstreamModelsCache, error) {
	return queryAll(ctx, s.database, func(scan scanFunc) (*EnabledUpstreamModelsCache, error) {
		var row EnabledUpstreamModelsCache
		var kind, config string
		var cache modelsCacheRow
		err := scan(append([]any{&row.ID, &row.Version, &kind, &config}, cache.targets()...)...)
		if err != nil {
			return nil, err
		}
		if row.Kind, err = parseUpstreamKind(row.ID, kind); err != nil {
			return nil, err
		}
		if row.Config, err = decodeUpstreamConfig(config, row.ID); err != nil {
			return nil, err
		}
		if row.ModelsCache, err = cache.parse(row.ID); err != nil {
			return nil, err
		}
		return &row, nil
	}, "SELECT id, version, kind, config_json, "+modelsCacheColumns+" FROM upstreams WHERE enabled = 1 ORDER BY "+upstreamOrder)
}

// Reorder gives some of the upstreams a new order and returns them in that of
// assignments. It returns nil, and changes nothing, if the ids of all upstreams
// in their current order are not expectedIDs, or assignments repeat an id or
// contain another one.
func (s *UpstreamStore) Reorder(ctx context.Context, expectedIDs []string, assignments []UpstreamOrder) ([]*UpstreamMeta, error) {
	if err := s.before(ctx, "upstreams.reorder"); err != nil {
		return nil, err
	}
	expected := make(map[string]bool, len(expectedIDs))
	for _, id := range expectedIDs {
		expected[id] = true
	}
	positions := make(map[string]int, len(assignments))
	encoded := jsonx.NewArray()
	for i, assignment := range assignments {
		if _, repeated := positions[assignment.ID]; repeated || !expected[assignment.ID] {
			return nil, nil
		}
		positions[assignment.ID] = i
		encoded.Append(jsonx.NewArray(assignment.ID, jsonx.Float(assignment.SortOrder)))
	}
	version, err := s.nextRowVersion(0)
	if err != nil {
		return nil, err
	}
	updated, err := queryAll(ctx, s.database, readUpstreamMeta, `WITH assigned AS MATERIALIZED (
			SELECT json_extract(value, '$[0]') AS assigned_id, CAST(json_extract(value, '$[1]') AS INTEGER) AS assigned_order FROM json_each(?)
		)
		UPDATE upstreams SET sort_order = (SELECT assigned_order FROM assigned WHERE assigned_id = upstreams.id), updated_at = ?, version = ?
		WHERE id IN (SELECT assigned_id FROM assigned)
			AND (SELECT json_group_array(id) FROM (SELECT id FROM upstreams ORDER BY `+upstreamOrder+`))
				= (SELECT json_group_array(value) FROM (SELECT value FROM json_each(?) ORDER BY key))
		RETURNING `+upstreamMetaColumns,
		encodeJSON(encoded), s.isoNow(), version, jsonArray(expectedIDs))
	if err != nil || len(updated) != len(assignments) {
		return nil, err
	}
	metas := make([]*UpstreamMeta, len(updated))
	for _, meta := range updated {
		metas[positions[meta.ID]] = meta
	}
	return metas, nil
}

func (s *UpstreamStore) batchHit(ctx context.Context, method, id string, statements []Statement) (bool, error) {
	changes, err := s.runBatch(ctx, statements, func(i int, _ jsonx.Value) error {
		if i == 0 {
			return omittedChanges("upstreams." + method + "(" + id + ")")
		}
		return nil
	})
	return err == nil && changes[0] != 0, err
}

// Insert adds an upstream with its models and returns it, or nil if the id
// exists.
func (s *UpstreamStore) Insert(ctx context.Context, insertion UpstreamInsertion) (*StoredUpstream, error) {
	if err := s.before(ctx, "upstreams.insert"); err != nil {
		return nil, err
	}
	return s.insert(ctx, "insert", "?", []any{insertion.Upstream.SortOrder}, insertion)
}

// InsertAtEnd is Insert with a SortOrder above all others.
func (s *UpstreamStore) InsertAtEnd(ctx context.Context, insertion UpstreamInsertion) (*StoredUpstream, error) {
	return s.insert(ctx, "insertAtEnd", "(SELECT COALESCE(MAX(sort_order) + 1, 0) FROM upstreams)", nil, insertion)
}

func (s *UpstreamStore) insert(ctx context.Context, method, sortOrder string, sortOrderArgs []any, insertion UpstreamInsertion) (*StoredUpstream, error) {
	version, err := s.nextRowVersion(0)
	if err != nil {
		return nil, err
	}
	upstream := &insertion.Upstream
	fields, err := serializeUpstream(upstream)
	if err != nil {
		return nil, err
	}
	var revision, fetchedAt *int64
	if write := insertion.ModelsWrite; write != nil && write.CacheAction.Kind == SetModelsCacheFresh {
		revision, fetchedAt = &write.CacheAction.Revision, &write.CacheAction.FetchedAt
	}
	args := slices.Concat([]any{upstream.ID, upstream.Kind, upstream.Name, upstream.Enabled, upstream.UsageRefreshIntervalMinutes}, sortOrderArgs, []any{
		upstream.CreatedAt, upstream.UpdatedAt, version, fields.config, fields.state, fields.optionOverrides, fields.disabledIDs,
		fields.fallbackList, fields.prefix.prefix, fields.prefix.addressable, fields.prefix.listed, revision, fetchedAt, upstream.Hue,
	})
	statements := []Statement{statement("INSERT INTO upstreams ("+upstreamColumns+") VALUES (?, ?, ?, ?, ?, "+sortOrder+
		", ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, 0, ?) ON CONFLICT (id) DO NOTHING", args...)}
	statements = append(statements, childWriteStatements(upstream.ID, version, insertion.ManualModels, insertion.ModelsWrite, "")...)
	hit, err := s.batchHit(ctx, method, upstream.ID, statements)
	if err != nil || !hit {
		return nil, err
	}
	return s.GetByID(ctx, upstream.ID)
}

// Replace writes everything but id and CreatedAt and returns the upstream, or
// nil if it has another version or does not exist.
func (s *UpstreamStore) Replace(ctx context.Context, replacement UpstreamReplacement) (*StoredUpstream, error) {
	if err := s.before(ctx, "upstreams.replace"); err != nil {
		return nil, err
	}
	previous, upstream := replacement.Previous, &replacement.Upstream
	version, err := s.nextRowVersion(previous.Version)
	if err != nil {
		return nil, err
	}
	fields, err := serializeUpstream(upstream)
	if err != nil {
		return nil, err
	}
	query := `UPDATE upstreams SET kind = ?, name = ?, enabled = ?, usage_refresh_interval_minutes = ?, sort_order = ?, updated_at = ?,
		version = ?, config_json = ?, option_overrides = ?, disabled_public_model_ids = ?, proxy_fallback_list_json = ?,
		model_prefix = ?, model_prefix_addressable = ?, model_prefix_listed = ?, hue = ?`
	args := []any{
		upstream.Kind, upstream.Name, upstream.Enabled, upstream.UsageRefreshIntervalMinutes, upstream.SortOrder, upstream.UpdatedAt,
		version, fields.config, fields.optionOverrides, fields.disabledIDs, fields.fallbackList,
		fields.prefix.prefix, fields.prefix.addressable, fields.prefix.listed, upstream.Hue,
	}
	oldState, err := serializeStoredState(previous.State)
	if err != nil {
		return nil, err
	}
	replaceState := !equalText(oldState, fields.state)
	if replacement.ReplaceState != nil {
		replaceState = *replacement.ReplaceState
	}
	if replaceState {
		query += ", state_json = ?"
		args = append(args, fields.state)
	}
	if replacement.ModelsWrite != nil {
		assignments, cacheArgs := cacheAssignments(replacement.ModelsWrite.CacheAction)
		query += assignments
		args = append(args, cacheArgs...)
	}
	previousDisabledIDs, err := serializeDisabledIDs(previous.DisabledPublicModelIDs)
	if err != nil {
		return nil, err
	}
	syncDisabledIDs := ""
	if fields.disabledIDs != previousDisabledIDs {
		syncDisabledIDs = fields.disabledIDs
	}
	statements := []Statement{statement(query+" WHERE id = ? AND version = ?", append(args, upstream.ID, previous.Version)...)}
	statements = append(statements,
		childWriteStatements(upstream.ID, version, replacement.ManualModels, replacement.ModelsWrite, syncDisabledIDs)...)
	hit, err := s.batchHit(ctx, "replace", upstream.ID, statements)
	if err != nil || !hit {
		return nil, err
	}
	return s.GetByID(ctx, upstream.ID)
}

func equalText(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// Delete removes an upstream with its models and backoffs and reports whether it
// existed.
func (s *UpstreamStore) Delete(ctx context.Context, id string) (bool, error) {
	return s.requireHit(ctx, "upstreams.delete("+id+")", "DELETE FROM upstreams WHERE id = ?", id)
}

// DeleteAll removes all upstreams.
func (s *UpstreamStore) DeleteAll(ctx context.Context) error {
	_, err := s.exec(ctx, "DELETE FROM upstreams")
	return err
}

// PublishModelsRefresh replaces the models of an upstream and returns its new
// version, or nil if it is not at the given version anymore.
func (s *UpstreamStore) PublishModelsRefresh(ctx context.Context, refresh UpstreamModelsRefresh) (*int64, error) {
	if err := s.before(ctx, "upstreams.publishModelsRefresh"); err != nil {
		return nil, err
	}
	version, err := s.nextRowVersion(refresh.Version)
	if err != nil {
		return nil, err
	}
	for _, entry := range refresh.Models {
		if entry.Model == nil {
			return nil, jsonx.TypeErrorf("Cannot read properties of null (reading 'id')")
		}
	}
	assignments, args := cacheAssignments(UpstreamModelsCacheAction{SetModelsCacheFresh, refresh.Revision, refresh.FetchedAt})
	args = append([]any{version}, args...)
	statements := []Statement{statement("UPDATE upstreams SET version = ?"+assignments+" WHERE id = ? AND version = ?",
		append(args, refresh.ID, refresh.Version)...)}
	hit, err := s.batchHit(ctx, "publishModelsRefresh", refresh.ID, append(statements, modelsReplacementStatements(refresh.ID, version, refresh.Models)...))
	if err != nil || !hit {
		return nil, err
	}
	return &version, nil
}

// RecordModelsRefreshFailure reports whether the upstream is still at the given
// version, which remains the same.
func (s *UpstreamStore) RecordModelsRefreshFailure(ctx context.Context, failure UpstreamModelsRefreshFailure) (bool, error) {
	return s.requireHit(ctx, "upstreams.recordModelsRefreshFailure("+failure.ID+")", `UPDATE upstreams SET models_cache_error_message = ?, models_cache_error_at = ?,
			models_cache_failure_count = models_cache_failure_count + 1
		WHERE id = ? AND version = ?`, failure.Error.Message, failure.Error.At, failure.ID, failure.Version)
}

// SaveState replaces the state of an upstream by what mutate makes of it, unless
// that is the same. mutate is called again if the state or version has changed
// meanwhile. The error for an upstream that does not exist is a
// [*shared.UpstreamGoneError].
func (s *UpstreamStore) SaveState(ctx context.Context, id string, mutate func(state jsonx.Value, version int64) (jsonx.Value, error)) error {
	type storedState struct {
		state   *string
		version int64
	}
	for range upstreamStateWriteAttempts {
		rows, err := queryAll(ctx, s.database, func(scan scanFunc) (storedState, error) {
			var row storedState
			err := scan(&row.state, &row.version)
			return row, err
		}, "SELECT state_json, version FROM upstreams WHERE id = ?", id)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return &shared.UpstreamGoneError{UpstreamID: id}
		}
		stored := rows[0]
		var state jsonx.Value
		if stored.state != nil {
			if state, err = decodeUpstreamState(*stored.state, id); err != nil {
				return err
			}
		}
		if state, err = mutate(state, stored.version); err != nil {
			return err
		}
		next, err := serializeStoredState(state)
		if err != nil {
			return err
		}
		if equalText(next, stored.state) {
			return nil
		}
		saved, err := s.requireHit(ctx, "upstreams.saveState("+id+")", "UPDATE upstreams SET state_json = ? WHERE id = ? AND state_json IS ? AND version = ?",
			next, id, stored.state, stored.version)
		if err != nil || saved {
			return err
		}
	}
	return fmt.Errorf("Upstream %s state write lost %d consecutive races", id, upstreamStateWriteAttempts)
}
