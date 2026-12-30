package repo

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const jsonInsertChunkSize = 100

// ifVersion makes a statement on the rows of an upstream depend on the statement
// before it, which gives the upstream a new version if it is allowed to.
const ifVersion = "EXISTS (SELECT 1 FROM upstreams WHERE id = ? AND version = ?)"

var projectedJSON jsonx.Symbol

// ProjectedModel keeps the serialized payload independent of the fields used
// for deduplication and indexing.
func ProjectedModel(fields *jsonx.Object, payload jsonx.Value) (shared.Model, error) {
	if text, ok := payload.(string); ok {
		value, err := jsonx.Parse(text)
		if err != nil {
			return nil, err
		}
		if model, ok := value.(*jsonx.Object); ok {
			model.Assign(fields)
			fields = model
		}
	}
	fields.SetSymbol(&projectedJSON, payload)
	return fields, nil
}

// dedupeModelsForStorage drops models without an id and, of models with the same
// id and kind, all but the first.
func dedupeModelsForStorage(entries []UpstreamModelEntry) []UpstreamModelEntry {
	seen := map[[2]string]bool{}
	kept := make([]UpstreamModelEntry, 0, len(entries))
	for _, entry := range entries {
		id, _ := entry.Model.String("id")
		kind, _ := entry.Model.String("kind")
		if key := [2]string{id, kind}; id != "" && !seen[key] {
			seen[key] = true
			kept = append(kept, entry)
		}
	}
	return kept
}

func modelsReplacementStatements(id string, version int64, models []UpstreamModelEntry) []Statement {
	models = dedupeModelsForStorage(models)
	if len(models) == 0 {
		return []Statement{statement("DELETE FROM upstream_models WHERE upstream_id = ? AND "+ifVersion, id, id, version)}
	}
	keys, rows := jsonx.NewArray(), make([]jsonx.Value, len(models))
	for i, entry := range models {
		modelID, kind := entry.Model.Field("id"), entry.Model.Field("kind")
		keys.Append(jsonx.NewArray(modelID, kind))
		payload, ok := entry.Model.Symbol(&projectedJSON)
		if !ok {
			payload = encodeUpstreamModel(entry.Model)
		}
		rows[i] = jsonx.NewArray(modelID, entry.Model.Field("upstreamModelId"), kind, string(entry.Source), payload)
	}
	statements := []Statement{statement(`DELETE FROM upstream_models WHERE upstream_id = ? AND `+ifVersion+`
		AND (model_id, kind) NOT IN (SELECT json_extract(value, '$[0]'), json_extract(value, '$[1]') FROM json_each(?))`,
		id, id, version, encodeJSON(keys))}
	for chunk := range slices.Chunk(rows, jsonInsertChunkSize) {
		statements = append(statements, statement(`INSERT INTO upstream_models
				(upstream_id, model_id, upstream_model_id, kind, source, disabled, model_json)
			SELECT u.id, json_extract(entry.value, '$[0]'), json_extract(entry.value, '$[1]'), json_extract(entry.value, '$[2]'),
				json_extract(entry.value, '$[3]'),
				EXISTS (SELECT 1 FROM json_each(u.disabled_public_model_ids) WHERE value = json_extract(entry.value, '$[0]')),
				json_extract(entry.value, '$[4]')
			FROM upstreams AS u, json_each(?) AS entry WHERE u.id = ? AND u.version = ?
			ON CONFLICT (upstream_id, model_id, kind) DO UPDATE SET upstream_model_id = excluded.upstream_model_id,
				source = excluded.source, disabled = excluded.disabled, model_json = excluded.model_json
			WHERE upstream_model_id IS NOT excluded.upstream_model_id OR source IS NOT excluded.source
				OR disabled IS NOT excluded.disabled OR model_json IS NOT excluded.model_json`,
			encodeJSON(jsonx.NewArray(chunk...)), id, version))
	}
	return statements
}

// ManualModelRow keeps the indexed columns separate from the stored JSON.
// A plugin's toJSON can change the serialized fields without changing its IDs.
type ManualModelRow struct {
	UpstreamModelID, PublicModelID, Kind, ConfigJSON jsonx.Value
}

func ManualModelRows(models []shared.ModelConfig) []ManualModelRow {
	if models == nil {
		return nil
	}
	rows := make([]ManualModelRow, len(models))
	for i, model := range models {
		rows[i] = ManualModelRow{
			UpstreamModelID: model.Field("upstreamModelId"), PublicModelID: shared.PublicModelID(model),
			Kind: model.Field("kind"), ConfigJSON: encodeUpstreamModel(model),
		}
	}
	return rows
}

func manualModelsReplacementStatements(id string, version int64, models []ManualModelRow) []Statement {
	statements := []Statement{statement("DELETE FROM upstream_manual_models WHERE upstream_id = ? AND "+ifVersion, id, id, version)}
	rows := make([]jsonx.Value, len(models))
	for i, model := range models {
		rows[i] = jsonx.NewArray(jsonx.Int(int64(i)), model.UpstreamModelID, model.PublicModelID, model.Kind, model.ConfigJSON)
	}
	for chunk := range slices.Chunk(rows, jsonInsertChunkSize) {
		statements = append(statements, statement(`INSERT INTO upstream_manual_models
				(upstream_id, position, upstream_model_id, public_model_id, kind, config_json)
			SELECT u.id, json_extract(entry.value, '$[0]'), json_extract(entry.value, '$[1]'), json_extract(entry.value, '$[2]'),
				json_extract(entry.value, '$[3]'), json_extract(entry.value, '$[4]')
			FROM upstreams AS u, json_each(?) AS entry WHERE u.id = ? AND u.version = ?`,
			encodeJSON(jsonx.NewArray(chunk...)), id, version))
	}
	return statements
}

func syncDisabledStatement(id string, version int64, disabledIDs string) Statement {
	const disabled = "(model_id IN (SELECT value FROM json_each(?)))"
	return statement("UPDATE upstream_models SET disabled = "+disabled+" WHERE upstream_id = ? AND disabled <> "+disabled+" AND "+ifVersion,
		disabledIDs, id, disabledIDs, id, version)
}

// childWriteStatements write the models of an upstream if it has the given
// version. If manualModels or the models of write are nil, those stored stay, but
// the latter are disabled according to syncDisabledIDs unless that is empty.
func childWriteStatements(id string, version int64, manualModels []ManualModelRow, write *UpstreamModelsWrite, syncDisabledIDs string) []Statement {
	var statements []Statement
	if manualModels != nil {
		statements = manualModelsReplacementStatements(id, version, manualModels)
	}
	if write != nil && write.Models != nil {
		statements = append(statements, modelsReplacementStatements(id, version, write.Models)...)
	} else if syncDisabledIDs != "" {
		statements = append(statements, syncDisabledStatement(id, version, syncDisabledIDs))
	}
	return statements
}

// ModelResolution asks for models by the ids that clients use.
type ModelResolution struct {
	ModelIDs    []string
	UpstreamIDs []string // in the order of preference; nil for all
}

// ResolvedModel is a model that a requested id stands for.
type ResolvedModel struct {
	MatchedInputID string
	MatchedForm    shared.ModelForm
	Upstream       *StoredUpstream // the same for all models of an upstream
	Model          jsonx.Value
}

// CatalogUpstream is what a list of models shows of an upstream.
type CatalogUpstream struct {
	ID          string
	Kind        string
	Name        string
	Hue         float64
	ModelPrefix *shared.ModelPrefixConfig
}

// CatalogFilter selects upstreams.
type CatalogFilter struct {
	Include              []string // nil for all
	Exclude              []string
	PreserveIncludeOrder bool // list the upstreams in the order of Include
}

// UpstreamCatalog is the models that are not disabled of enabled upstreams.
type UpstreamCatalog struct {
	Upstreams        []*CatalogUpstream
	ModelsByUpstream map[string][]jsonx.Value // without upstreams that have none
}

// AddressableModel is an id under which clients can use a model.
type AddressableModel struct {
	UpstreamID    string
	ModelID       string
	AddressableID string // may have the prefix of the upstream
}

// UpstreamModelStore reads the models of upstreams, which [UpstreamStore] writes.
type UpstreamModelStore struct{ *database }

type prefixPair struct{ inputID, prefix, rest string }

// extractPrefixPairs splits ids after every slash that may end a prefix.
func extractPrefixPairs(modelIDs []string) []prefixPair {
	var pairs []prefixPair
	for _, id := range modelIDs {
		head, _ := jsonx.CutUTF16(id, shared.ModelPrefixMaxLength)
		for i := 0; i < len(head) && i < len(id)-1; i++ {
			if id[i] == '/' {
				pairs = append(pairs, prefixPair{id, id[:i+1], id[i+1:]})
			}
		}
	}
	return pairs
}

// lastPositions maps each id to its last index.
func lastPositions(ids []string) map[string]int {
	positions := make(map[string]int, len(ids))
	for i, id := range ids {
		positions[id] = i
	}
	return positions
}

var (
	singleModelSQL = modelResolutionSQL(`SELECT `+upstreamColumnsAliased+`, ?1 AS input_id, 0 AS prefixed, m.model_json
		FROM upstream_models AS m `+activeUpstreamJoin+`
		WHERE m.model_id = (SELECT ?1) AND m.disabled = 0 AND (`+unprefixedCondition+`)`, "m.kind")
	batchModelsSQL = modelResolutionSQL(`WITH requested AS MATERIALIZED (
			SELECT json_extract(value, '$[0]') AS input_id, json_extract(value, '$[1]') AS prefix, json_extract(value, '$[2]') AS wanted_id
			FROM json_each(?)
		)
		SELECT `+upstreamColumnsAliased+`, input_id, prefix IS NOT NULL AS prefixed, m.model_json
		FROM requested CROSS JOIN upstream_models AS m ON m.model_id = wanted_id AND m.disabled = 0
		`+activeUpstreamJoin+`
		WHERE CASE WHEN prefix IS NULL THEN `+unprefixedCondition+`
			ELSE u.model_prefix = prefix AND u.model_prefix_addressable IN ('prefixed', 'both') END`, "m.kind, prefixed, m.model_id")
)

const activeUpstreamJoin = "JOIN upstreams AS u ON u.id = m.upstream_id AND u.enabled = 1"
const unprefixedCondition = "u.model_prefix IS NULL OR u.model_prefix_addressable IN ('unprefixed', 'both')"

type resolutionQueries struct{ all, one, restricted string }

func modelResolutionSQL(query, modelOrder string) resolutionQueries {
	order := " ORDER BY u.sort_order, u.created_at, u.id, " + modelOrder
	// The scalar subquery keeps the upstream parameter out of the join planner,
	// avoiding a recompile on each bind with SQLite STAT4.
	return resolutionQueries{
		all:        query + order,
		one:        query + " AND u.id = (SELECT ?) ORDER BY " + modelOrder,
		restricted: query + " AND u.id IN (SELECT value FROM json_each(?))" + order,
	}
}

func requestedModels(ids []string) (resolutionQueries, string) {
	pairs := extractPrefixPairs(ids)
	// Binding text directly replaces lone surrogates. Keep those IDs on the JSON path.
	if len(ids) == 1 && len(pairs) == 0 && utf8.ValidString(ids[0]) {
		return singleModelSQL, ids[0]
	}
	requests := make([]jsonx.Value, 0, len(ids)+len(pairs))
	for _, id := range ids {
		requests = append(requests, jsonx.NewArray(id, nil, id))
	}
	for _, pair := range pairs {
		requests = append(requests, jsonx.NewArray(pair.inputID, pair.prefix, pair.rest))
	}
	return batchModelsSQL, encodeJSON(jsonx.NewArray(requests...))
}

// Resolve returns all models that the requested ids stand for, in the order of
// the upstreams. A model whose upstream accepts both forms can match twice.
func (s *UpstreamModelStore) Resolve(ctx context.Context, resolution ModelResolution) ([]*ResolvedModel, error) {
	modelIDs := resolution.ModelIDs
	if len(modelIDs) > 1 {
		modelIDs = slices.DeleteFunc(uniqueValues(modelIDs), func(id string) bool { return id == "" })
	}
	if len(modelIDs) == 0 || modelIDs[0] == "" || resolution.UpstreamIDs != nil && len(resolution.UpstreamIDs) == 0 {
		return []*ResolvedModel{}, nil
	}
	queries, input := requestedModels(modelIDs)
	query := queries.all
	args := []any{input}
	// Keep escaped NULs and lone surrogates on the existing JSON path.
	if ids := resolution.UpstreamIDs; len(ids) == 1 && utf8.ValidString(ids[0]) && !strings.ContainsRune(ids[0], 0) {
		query = queries.one
		args = append(args, ids[0])
	} else if ids != nil {
		query = queries.restricted
		args = append(args, jsonArray(ids))
	}
	// SQL groups matches by upstream before the optional preference sort.
	var upstream *StoredUpstream
	matches, err := queryAll(ctx, s.database, func(scan scanFunc) (*ResolvedModel, error) {
		var match ResolvedModel
		var row upstreamRow
		var prefixed int64
		var modelJSON string
		err := scan(row.targets(&match.MatchedInputID, &prefixed, &modelJSON)...)
		if err != nil {
			return nil, err
		}
		match.MatchedForm = shared.Unprefixed
		if prefixed == 1 {
			match.MatchedForm = shared.Prefixed
		}
		id := row.record.ID
		if upstream == nil || upstream.ID != id {
			if upstream, err = row.parse(); err != nil {
				return nil, err
			}
		}
		match.Upstream = upstream
		match.Model, err = decodeUpstreamModel(modelJSON, id)
		return &match, err
	}, query, args...)
	if err != nil {
		return nil, err
	}
	if resolution.UpstreamIDs != nil && len(matches) > 1 {
		positions := lastPositions(resolution.UpstreamIDs)
		slices.SortStableFunc(matches, func(a, b *ResolvedModel) int {
			return cmp.Or(cmp.Compare(positions[a.Upstream.ID], positions[b.Upstream.ID]), -strings.Compare(string(a.MatchedForm), string(b.MatchedForm)))
		})
	}
	return matches, nil
}

type catalogModelRow struct {
	upstreamID, kind string
	modelID          jsonx.Value
	model            jsonx.Value
}

func (s *UpstreamModelStore) readCatalog(ctx context.Context, filter CatalogFilter) ([]*CatalogUpstream, []catalogModelRow, error) {
	condition := "u.enabled = 1"
	var args []any
	if filter.Include != nil {
		condition += " AND u.id IN (SELECT value FROM json_each(?))"
		args = append(args, jsonArray(filter.Include))
	}
	if len(filter.Exclude) > 0 {
		condition += " AND u.id NOT IN (SELECT value FROM json_each(?))"
		args = append(args, jsonArray(filter.Exclude))
	}
	var q queryer = s.db
	if _, custom := s.db.Driver().(pairDriver); !custom {
		// Hold SQLite's only connection so Replace cannot run between the two reads.
		conn, err := s.db.Conn(ctx)
		if err != nil {
			return nil, nil, sqldb.AsError(err)
		}
		defer conn.Close()
		q = conn
	}
	readUpstream := func(scan scanFunc) (*CatalogUpstream, error) {
		var upstream CatalogUpstream
		var kind string
		var prefix modelPrefixColumns
		err := scan(append([]any{&upstream.ID, &kind, &upstream.Name, &upstream.Hue}, prefix.targets()...)...)
		if err != nil {
			return nil, err
		}
		if upstream.Kind, err = parseUpstreamKind(upstream.ID, kind); err != nil {
			return nil, err
		}
		if upstream.Hue, err = parseUpstreamHue(upstream.ID, jsonx.Float(upstream.Hue)); err != nil {
			return nil, err
		}
		upstream.ModelPrefix, err = prefix.parse(upstream.ID)
		return &upstream, err
	}

	order := "m.upstream_id, m.rowid"
	if filter.Include != nil {
		order = "m.upstream_id, m.model_id, m.rowid"
	}
	readModel := func(scan scanFunc) (catalogModelRow, error) {
		var row catalogModelRow
		var modelJSON string
		err := scan(&row.upstreamID, &modelJSON)
		if err == nil {
			row.model, err = decodeUpstreamModel(modelJSON, row.upstreamID)
			if err == nil && row.model == nil {
				return row, jsonx.TypeErrorf("Cannot read properties of null (reading 'id')")
			}
			obj, _ := row.model.(*jsonx.Object)
			row.modelID = obj.Field("id")
			row.kind, _ = obj.String("kind")
		}
		return row, err
	}
	return queryPair(ctx, q,
		"SELECT id, kind, name, hue, model_prefix, model_prefix_addressable, model_prefix_listed FROM upstreams AS u WHERE "+
			condition+" ORDER BY "+upstreamOrder, readUpstream,
		`SELECT m.upstream_id, m.model_json FROM upstreams AS u CROSS JOIN upstream_models AS m ON m.upstream_id = u.id
		WHERE m.disabled = 0 AND `+condition+" ORDER BY "+order, readModel, args...)
}

// ListCatalog returns the models of the selected upstreams, in scan order.
// An inclusion list uses the model ID index. Repeated IDs group models by kind.
func (s *UpstreamModelStore) ListCatalog(ctx context.Context, filter CatalogFilter) (*UpstreamCatalog, error) {
	catalog := &UpstreamCatalog{Upstreams: []*CatalogUpstream{}, ModelsByUpstream: map[string][]jsonx.Value{}}
	if filter.Include != nil && len(filter.Include) == 0 {
		return catalog, nil
	}
	upstreams, rows, err := s.readCatalog(ctx, filter)
	if err != nil {
		return nil, err
	}
	catalog.Upstreams = upstreams
	if filter.PreserveIncludeOrder && filter.Include != nil {
		positions := lastPositions(filter.Include)
		slices.SortStableFunc(catalog.Upstreams, func(a, b *CatalogUpstream) int { return cmp.Compare(positions[a.ID], positions[b.ID]) })
	}
	for len(rows) > 0 {
		id := rows[0].upstreamID
		n := slices.IndexFunc(rows, func(row catalogModelRow) bool { return row.upstreamID != id })
		if n < 0 {
			n = len(rows)
		}
		group := rows[:n]
		rows = rows[n:]
		seen := map[jsonx.Value]bool{}
		for _, row := range group {
			if seen[row.modelID] {
				slices.SortStableFunc(group, func(a, b catalogModelRow) int { return jsonx.Compare(a.kind, b.kind) })
				break
			}
			seen[row.modelID] = true
		}
		models := make([]jsonx.Value, n)
		for i, row := range group {
			models[i] = row.model
		}
		catalog.ModelsByUpstream[id] = models
	}
	return catalog, nil
}

// ListAddressableIDsForUpstreams returns the ids under which clients can use the
// models of the enabled ones of the upstreams.
func (s *UpstreamModelStore) ListAddressableIDsForUpstreams(ctx context.Context, upstreamIDs []string) ([]AddressableModel, error) {
	if len(upstreamIDs) == 0 {
		return []AddressableModel{}, nil
	}
	return queryAll(ctx, s.database, func(scan scanFunc) (AddressableModel, error) {
		var model AddressableModel
		err := scan(&model.UpstreamID, &model.ModelID, &model.AddressableID)
		return model, err
	}, `WITH active AS (
			SELECT DISTINCT u.id AS upstream_id, m.model_id, u.model_prefix AS prefix, u.model_prefix_addressable AS addressable
			FROM upstreams AS u JOIN upstream_models AS m ON m.upstream_id = u.id AND m.disabled = 0
			WHERE u.enabled = 1 AND u.id IN (SELECT value FROM json_each(?))
		)
		SELECT upstream_id, model_id, addressable_id FROM (
			SELECT upstream_id, model_id, 0 AS form, model_id AS addressable_id FROM active WHERE prefix IS NULL OR addressable IN ('unprefixed', 'both')
			UNION ALL
			SELECT upstream_id, model_id, 1, prefix || model_id FROM active WHERE prefix IS NOT NULL AND addressable IN ('prefixed', 'both')
		) ORDER BY upstream_id, model_id, form`, jsonArray(upstreamIDs))
}

// CountActiveByUpstream returns the number of different ids of the models that
// are not disabled for the upstreams that exist, or for all if upstreamIDs is
// nil. It is nil for an upstream whose models have never been fetched.
func (s *UpstreamModelStore) CountActiveByUpstream(ctx context.Context, upstreamIDs []string) (map[string]*int64, error) {
	if err := s.before(ctx, "upstreamModels.countActiveByUpstream"); err != nil {
		return nil, err
	}
	counts := map[string]*int64{}
	if upstreamIDs != nil && len(upstreamIDs) == 0 {
		return counts, nil
	}
	query := `SELECT id, (SELECT COUNT(DISTINCT model_id) FROM upstream_models WHERE upstream_id = upstreams.id AND disabled = 0),
		models_cache_fetched_at IS NOT NULL FROM upstreams`
	var args []any
	if upstreamIDs != nil {
		query += " WHERE id IN (SELECT value FROM json_each(?))"
		args = append(args, jsonArray(upstreamIDs))
	}
	_, err := queryAll(ctx, s.database, func(scan scanFunc) (struct{}, error) {
		var id string
		var count, fetched int64
		err := scan(&id, &count, &fetched)
		counts[id] = nil
		if count > 0 || fetched == 1 {
			counts[id] = &count
		}
		return struct{}{}, err
	}, query, args...)
	if err != nil {
		return nil, err
	}
	return counts, nil
}

type StoredModelEntry struct {
	Source ModelSource
	Model  jsonx.Value
}

// ListByUpstream returns the models of an upstream, even disabled ones, in the
// order of kind and id. source is empty for all.
func (s *UpstreamModelStore) ListByUpstream(ctx context.Context, upstreamID string, source ModelSource) ([]StoredModelEntry, error) {
	query, args := "SELECT source, model_json FROM upstream_models WHERE upstream_id = ?", []any{upstreamID}
	if source != "" {
		query += " AND source = ?"
		args = append(args, string(source))
	}
	return queryAll(ctx, s.database, func(scan scanFunc) (StoredModelEntry, error) {
		var entry StoredModelEntry
		var modelJSON string
		err := scan(&entry.Source, &modelJSON)
		if err == nil {
			entry.Model, err = decodeUpstreamModel(modelJSON, upstreamID)
		}
		return entry, err
	}, query+" ORDER BY kind, model_id", args...)
}

// GetByKey returns a model, which may be disabled, or nil.
func (s *UpstreamModelStore) GetByKey(ctx context.Context, upstreamID, modelID string, kind shared.ModelKind) (jsonx.Value, error) {
	return first(queryAll(ctx, s.database, func(scan scanFunc) (jsonx.Value, error) {
		modelJSON, err := readColumn[string](scan)
		if err != nil {
			return nil, err
		}
		return decodeUpstreamModel(modelJSON, upstreamID)
	}, "SELECT model_json FROM upstream_models WHERE upstream_id = ? AND model_id = ? AND kind = ?", upstreamID, modelID, string(kind)))
}

type ManualModelValues []jsonx.Value

// Configs exposes object fields to model projection and discovery.
func (values ManualModelValues) Configs() []shared.ModelConfig {
	configs := make([]shared.ModelConfig, len(values))
	for i, v := range values {
		configs[i], _ = v.(*jsonx.Object)
	}
	return configs
}

// ListManualModels returns the configured models of an upstream in their order.
func (s *UpstreamModelStore) ListManualModels(ctx context.Context, upstreamID string) (ManualModelValues, error) {
	models, err := s.ListManualModelsByUpstreams(ctx, []string{upstreamID})
	return models[upstreamID], err
}

// ListManualModelsByUpstreams is ListManualModels for several upstreams. The
// result has an entry for each.
func (s *UpstreamModelStore) ListManualModelsByUpstreams(ctx context.Context, upstreamIDs []string) (map[string]ManualModelValues, error) {
	if err := s.before(ctx, "upstreamModels.listManualModelsByUpstreams"); err != nil {
		return nil, err
	}
	models := make(map[string]ManualModelValues, len(upstreamIDs))
	if len(upstreamIDs) == 0 {
		return models, nil
	}
	for _, id := range upstreamIDs {
		models[id] = ManualModelValues{}
	}
	_, err := queryAll(ctx, s.database, func(scan scanFunc) (struct{}, error) {
		var id, configJSON string
		if err := scan(&id, &configJSON); err != nil {
			return struct{}{}, err
		}
		value, err := decodeUpstreamManualModel(configJSON, id)
		models[id] = append(models[id], value)
		return struct{}{}, err
	}, `SELECT upstream_id, config_json FROM upstream_manual_models WHERE upstream_id IN (SELECT value FROM json_each(?))
		ORDER BY upstream_id, position`, jsonArray(upstreamIDs))
	if err != nil {
		return nil, err
	}
	return models, nil
}
