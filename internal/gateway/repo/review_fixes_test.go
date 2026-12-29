package repo

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func reviewUpstream(t *testing.T, r *Repo, id string) {
	t.Helper()
	got, err := r.Upstreams.Insert(t.Context(), UpstreamInsertion{Upstream: shared.UpstreamRecord{
		ID: id, Kind: "custom", Name: id, Enabled: true,
		CreatedAt: "2026-01-01T00:00:00.000Z", UpdatedAt: "2026-01-01T00:00:00.000Z",
		Config: jsonx.NewObject(), OptionOverrides: jsonx.NewObject(),
	}})
	if err != nil || got == nil {
		t.Fatalf("insert upstream %s: got %v, err %v", id, got, err)
	}
}

func reviewAPIKey(t *testing.T, r *Repo, id string) {
	t.Helper()
	err := r.APIKeys.Save(t.Context(), &APIKey{ID: id, Name: id, Key: "key-" + id, UserID: 1,
		ServerSecret: GenerateServerSecret(), Enabled: true, CreatedAt: isoTime(time.UnixMilli(0))})
	if err != nil {
		t.Fatal(err)
	}
}

func reviewPayload(value string) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("item", jsonx.NewObject(jsonx.M("value", value))))
}

func TestReviewCollationOrders(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	bucket := newUsageBucket("2026-01-01T00")
	for _, group := range []string{"\uFFFD", "$"} {
		bucket.groups["none"][group] = &contracts.UsageOverviewRecord{Group: group}
	}
	usage := bucket.finish()
	if rows := usage.Axes["none"]; len(rows) != 2 || rows[0].Group != "$" || rows[1].Group != "\uFFFD" {
		t.Fatalf("usage group order: %+v", rows)
	}

	if CompareOpenAIResponsesItemsByFreshness(
		StoredOpenAIResponsesItem{ID: "$"}, StoredOpenAIResponsesItem{ID: "\uFFFD"}) >= 0 {
		t.Fatal("responses freshness order does not use the default collation")
	}

	r := New(openMigrated(t), Options{})
	for _, model := range []string{"\uFFFD", "$"} {
		dims := contracts.PerformanceDimensions{Hour: "2026-01-01T00", PerformanceMetricsContext: contracts.PerformanceMetricsContext{
			KeyID: "k", Model: model, Upstream: "u", Operation: "chat", RuntimeLocation: "HKG",
		}}
		if err := r.Performance.RecordNeutral(ctx, dims); err != nil {
			t.Fatal(err)
		}
	}
	result, err := r.Performance.QueryOverview(ctx, PerformanceOverviewQuery{
		OverviewScope: OverviewScope{Start: "2026-01-01T00", End: "2026-01-01T01", IsAdmin: true},
		GroupBy:       "model",
		BucketForHour: func(string) (string, error) { return "all", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if rows := result.Axes["model"]; len(rows) != 2 || rows[0].Group != "$" || rows[1].Group != "\uFFFD" {
		t.Fatalf("performance group order: %+v", rows)
	}
}

func TestReviewReorderCastsSortOrderToInteger(t *testing.T) {
	t.Parallel()
	db := openMigrated(t)
	r := New(db, Options{})
	reviewUpstream(t, r, "u1")
	metas, err := r.Upstreams.Reorder(t.Context(), []string{"u1"}, []UpstreamOrder{{ID: "u1", SortOrder: 1.5}})
	if err != nil {
		t.Fatal(err)
	}
	if len(metas) != 1 || metas[0].SortOrder != 1 {
		t.Fatalf("reordered: %+v", metas)
	}
	var kind string
	var order int64
	if err := db.QueryRow("SELECT typeof(sort_order), sort_order FROM upstreams WHERE id='u1'").Scan(&kind, &order); err != nil {
		t.Fatal(err)
	}
	if kind != "integer" || order != 1 {
		t.Fatalf("stored sort_order: %s %d", kind, order)
	}
}

func TestReviewSnapshotPreservesItemIDsJSON(t *testing.T) {
	t.Parallel()
	db := openMigrated(t)
	r := New(db, Options{})
	ctx := t.Context()
	for i, raw := range []string{`{"a":1}`, `[1,"x",null]`} {
		id := "s" + string(rune('1'+i))
		if _, err := db.Exec(`INSERT INTO responses_snapshots(id,api_key_id,item_ids_json,refreshed_at) VALUES(?,?,?,0)`, id, "k1", raw); err != nil {
			t.Fatal(err)
		}
		got, err := r.OpenAIResponsesSnapshots.Lookup(ctx, "k1", id, 0)
		if err != nil {
			t.Fatal(err)
		}
		if encoded := encodeJSON(got.ItemIDs); encoded != raw {
			t.Fatalf("snapshot %s item ids: got %s, want %s", id, encoded, raw)
		}
	}
	raw := `[1,"x",null]`
	err := r.OpenAIResponsesSnapshots.Insert(ctx, StoredOpenAIResponsesSnapshot{
		ID: "s3", APIKeyID: "k1", ItemIDs: jsonx.NewArray(jsonx.Int(1), "x", nil), RefreshedAt: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.OpenAIResponsesSnapshots.Lookup(ctx, "k1", "s3", 0)
	if err != nil {
		t.Fatal(err)
	}
	if encoded := encodeJSON(got.ItemIDs); encoded != raw {
		t.Fatalf("inserted snapshot item ids: got %s, want %s", encoded, raw)
	}
	if ids := got.ItemIDStrings(); !slices.Equal(ids, []string{"x"}) {
		t.Fatalf("item id strings: %q", ids)
	}
}

func TestReviewMalformedUpstreamFields(t *testing.T) {
	t.Parallel()
	db := openMigrated(t)
	r := New(db, Options{})
	reviewUpstream(t, r, "u1")
	ctx := t.Context()

	disabledCases := []struct {
		name, raw string
		want      []string
		wantErr   string
		typeErr   bool
	}{
		{"string iterates characters", `"abc"`, []string{"a", "b", "c"}, "", false},
		{"object is not iterable", `{}`, nil, "ids is not iterable", true},
		{"number element", `[1,"x",null]`, nil, "disabledPublicModelIds entries must be strings, got number", false},
	}
	for _, c := range disabledCases {
		t.Run("disabled/"+c.name, func(t *testing.T) {
			if _, err := db.Exec("UPDATE upstreams SET disabled_public_model_ids=? WHERE id='u1'", c.raw); err != nil {
				t.Fatal(err)
			}
			got, err := r.Upstreams.GetByID(ctx, "u1")
			if c.wantErr != "" {
				if err == nil || err.Error() != c.wantErr {
					t.Fatalf("got error %v, want %s", err, c.wantErr)
				}
				var typeErr *jsonx.TypeError
				if errors.As(err, &typeErr) != c.typeErr {
					t.Fatalf("error %T, want TypeError=%v", err, c.typeErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got == nil || !slices.Equal(got.DisabledPublicModelIDs, c.want) {
				t.Fatalf("got %+v, want %q", got, c.want)
			}
		})
	}

	if _, err := db.Exec("UPDATE upstreams SET disabled_public_model_ids='[]' WHERE id='u1'"); err != nil {
		t.Fatal(err)
	}
	fallbackCases := []struct {
		name, raw string
		want      []shared.ProxyFallbackEntry
		wantErr   string
		typeErr   bool
	}{
		{"object is not iterable", `{"id":"x"}`, nil, "entries is not iterable", true},
		{"null is not iterable", `null`, nil, "entries is not iterable", true},
		{"nonempty string", `"abc"`, nil, "Cannot read properties of undefined (reading 'trim')", true},
		{"number id", `[{"id":5}]`, nil, "raw.id.trim is not a function", true},
		{"number colos", `[{"id":"p","colos":5}]`, nil, "colos is not iterable", true},
		{"colos entry trim", `[{"id":"p","colos":[null]}]`, nil, "Cannot read properties of null (reading 'trim')", true},
		{"colos entry type", `[{"id":"p","colos":[1]}]`, nil, "raw.trim is not a function", true},
		{"string colos", `[{"id":" p ","colos":"ab"}]`, []shared.ProxyFallbackEntry{{ID: "p", Colos: []string{"A", "B"}}}, "", false},
		{"duplicates skip colos", `[{"id":" ","colos":5},{"id":"p","colos":"ab"},{"id":"p","colos":5}]`,
			[]shared.ProxyFallbackEntry{{ID: "p", Colos: []string{"A", "B"}}}, "", false},
		{"missing colos", `[{"id":"q"}]`,
			[]shared.ProxyFallbackEntry{{ID: "q", Colos: nil}}, "", false},
		{"null colos", `[{"id":"p","colos":null}]`, nil, "colos is not iterable", true},
	}
	for _, c := range fallbackCases {
		t.Run("fallback/"+c.name, func(t *testing.T) {
			if _, err := db.Exec("UPDATE upstreams SET proxy_fallback_list_json=? WHERE id='u1'", c.raw); err != nil {
				t.Fatal(err)
			}
			got, err := r.Upstreams.GetByID(ctx, "u1")
			if c.wantErr != "" {
				if err == nil || err.Error() != c.wantErr {
					t.Fatalf("got error %v, want %s", err, c.wantErr)
				}
				var typeErr *jsonx.TypeError
				if errors.As(err, &typeErr) != c.typeErr {
					t.Fatalf("error %T, want TypeError=%v", err, c.typeErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got == nil || !slices.EqualFunc(got.ProxyFallbackList, c.want, func(a, b shared.ProxyFallbackEntry) bool {
				return a.ID == b.ID && slices.Equal(a.Colos, b.Colos)
			}) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestReviewAddressableSQLWithMalformedPrefix(t *testing.T) {
	t.Parallel()
	db := openMigrated(t)
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA ignore_check_constraints=ON"); err != nil {
		t.Fatal(err)
	}
	r := New(db, Options{})
	reviewUpstream(t, r, "u1")
	ctx := t.Context()
	if _, err := db.Exec(`INSERT INTO upstream_models(upstream_id,model_id,upstream_model_id,kind,source,disabled,model_json)
		VALUES('u1','m','m','chat','auto',0,'{}')`); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, update string
		want         []AddressableModel
	}{
		{"null prefix with prefixed addressable", "model_prefix=NULL, model_prefix_addressable='prefixed', model_prefix_listed='prefixed'",
			[]AddressableModel{{"u1", "m", "m"}}},
		{"prefixed prefix with none addressable", "model_prefix='p', model_prefix_addressable='none', model_prefix_listed='none'",
			[]AddressableModel{}},
		{"prefixed prefix with prefixed addressable", "model_prefix='p', model_prefix_addressable='prefixed', model_prefix_listed='prefixed'",
			[]AddressableModel{{"u1", "m", "pm"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := db.Exec("UPDATE upstreams SET " + c.update + " WHERE id='u1'"); err != nil {
				t.Fatal(err)
			}
			got, err := r.UpstreamModels.ListAddressableIDsForUpstreams(ctx, []string{"u1"})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, c.want) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestReviewBackfillValidatesBeforeWriting(t *testing.T) {
	t.Parallel()
	db := openMigrated(t)
	r := New(db, Options{})
	ctx := t.Context()
	for _, trigger := range []string{"dump_records_validate_spilled_files", "dump_records_adopt_spilled_files", "dump_records_schedule_expiration"} {
		if _, err := db.Exec("DROP TRIGGER IF EXISTS " + trigger); err != nil {
			t.Fatal(err)
		}
	}
	const insert = `INSERT INTO dump_records(key_id,id,created_at,meta_json,request_headers_json,request_body_descriptor)
		VALUES('k',?,0,'{}','{}',?)`
	if _, err := db.Exec(insert, "r1", `{"key":"k1","type":"bytes"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(insert, "r2", `{`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE cleanup_backfills SET complete=1 WHERE source <> 'dump_records'"); err != nil {
		t.Fatal(err)
	}
	if err := r.ExpirationSweeps.BackfillCleanupTracking(ctx, 10); err == nil {
		t.Fatal("expected the malformed second descriptor to fail the backfill")
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM spilled_files").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("wrote %d spilled files before validating all descriptors", count)
	}
	if _, err := db.Exec("UPDATE dump_records SET request_body_descriptor=? WHERE id='r2'", `{"key":"k2","type":"bytes"}`); err != nil {
		t.Fatal(err)
	}
	if err := r.ExpirationSweeps.BackfillCleanupTracking(ctx, 10); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query("SELECT file_key,owner_kind,owner_key FROM spilled_files ORDER BY file_key")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var owners []string
	for rows.Next() {
		var fileKey, kind, owner string
		if err := rows.Scan(&fileKey, &kind, &owner); err != nil {
			t.Fatal(err)
		}
		owners = append(owners, fileKey+"/"+kind+"/"+owner)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{`k1/dump-request/["k","r1"]`, `k2/dump-request/["k","r2"]`}
	if !slices.Equal(owners, want) {
		t.Fatalf("registered files: got %q, want %q", owners, want)
	}
}

func TestReviewServerSecretErrorField(t *testing.T) {
	t.Parallel()
	db := openMigrated(t)
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA ignore_check_constraints=ON"); err != nil {
		t.Fatal(err)
	}
	r := New(db, Options{FileStore: &memoryFiles{files: map[string][]byte{}}})
	ctx := t.Context()
	reviewAPIKey(t, r, "k")
	item := StoredOpenAIResponsesItem{ID: "i1", APIKeyID: "k", ItemHash: "h", Payload: reviewPayload("a"), RefreshedAt: 86400000}
	if err := r.OpenAIResponsesItems.InsertMany(ctx, []StoredOpenAIResponsesItem{item}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE api_keys SET server_secret='bad' WHERE id='k'"); err != nil {
		t.Fatal(err)
	}
	const want = "api_keys.server_secret for id=k must be exactly 64 lowercase hexadecimal characters"
	for name, call := range map[string]func() error{
		"InsertMany": func() error {
			next := item
			next.ID = "i2"
			return r.OpenAIResponsesItems.InsertMany(ctx, []StoredOpenAIResponsesItem{next}, 0)
		},
		"RefreshMany": func() error {
			return r.OpenAIResponsesItems.RefreshMany(ctx, []StoredOpenAIResponsesItem{item}, 172800000, 0)
		},
	} {
		err := call()
		var typeErr *jsonx.TypeError
		if err == nil || err.Error() != want || !errors.As(err, &typeErr) {
			t.Fatalf("%s: got %v (%T), want TypeError %q", name, err, err, want)
		}
	}
}

func TestReviewRefreshManyDuplicateCollision(t *testing.T) {
	t.Parallel()
	db := openMigrated(t)
	r := New(db, Options{FileStore: &memoryFiles{files: map[string][]byte{}}})
	ctx := t.Context()
	reviewAPIKey(t, r, "k")
	stored := StoredOpenAIResponsesItem{ID: "i1", APIKeyID: "k", ItemHash: "h", Payload: reviewPayload("b"), RefreshedAt: 86400000}
	if err := r.OpenAIResponsesItems.InsertMany(ctx, []StoredOpenAIResponsesItem{stored}, 0); err != nil {
		t.Fatal(err)
	}
	other := stored
	other.Payload = reviewPayload("a")
	err := r.OpenAIResponsesItems.RefreshMany(ctx, []StoredOpenAIResponsesItem{other, stored}, 172800000, 0)
	const want = "OpenAI Responses item id collision: i1"
	if err == nil || err.Error() != want {
		t.Fatalf("got error %v, want %s", err, want)
	}
}

func TestReviewExpirationCompleteUnknownKind(t *testing.T) {
	t.Parallel()
	db := openMigrated(t)
	r := New(db, Options{})
	ctx := t.Context()
	if _, err := db.Exec(`INSERT INTO expiration_sweeps(domain,key_id,due_at,revision,claim_token,claimed_at)
		VALUES('dumps','k',0,5,'tok',10)`); err != nil {
		t.Fatal(err)
	}
	err := r.ExpirationSweeps.Complete(ctx, "tok", 5, ExpirationSweepCompletion{Kind: "bogus"})
	const want = "expiration sweep completion is missing its next due time"
	if err == nil || err.Error() != want {
		t.Fatalf("got error %v, want %s", err, want)
	}
	var token sql.NullString
	var claimedAt, revision, dueAt sql.NullInt64
	if err := db.QueryRow(`SELECT claim_token,claimed_at,revision,due_at FROM expiration_sweeps WHERE domain='dumps' AND key_id='k'`).
		Scan(&token, &claimedAt, &revision, &dueAt); err != nil {
		t.Fatal(err)
	}
	if token.String != "tok" || claimedAt.Int64 != 10 || revision.Int64 != 5 || dueAt.Int64 != 0 {
		t.Fatalf("row changed: token=%v claimedAt=%v revision=%v dueAt=%v", token, claimedAt, revision, dueAt)
	}
	if err := r.ExpirationSweeps.Complete(ctx, "tok", 5, ExpirationSweepCompletion{Kind: "drained"}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM expiration_sweeps").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("drained sweep left %d rows", count)
	}
}

func TestReviewNegativeRetention(t *testing.T) {
	ctx := t.Context()
	db := openMigrated(t)
	r := New(db, Options{FileStore: &memoryFiles{files: map[string][]byte{}}})
	reviewAPIKey(t, r, "k")
	if _, err := db.Exec("INSERT INTO client_settings(scope,scope_id,settings_json,updated_at) VALUES('key','k','{\"openaiResponsesRetentionSeconds\":-1}','now')"); err != nil {
		t.Fatal(err)
	}
	if err := r.OpenAIResponsesSnapshots.Insert(ctx, StoredOpenAIResponsesSnapshot{ID: "s", APIKeyID: "k", ItemIDs: jsonx.NewArray()}); err != nil {
		t.Fatal(err)
	}
	if err := r.OpenAIResponsesItems.InsertMany(ctx, []StoredOpenAIResponsesItem{{ID: "a", APIKeyID: "k", ItemHash: "h", Payload: reviewPayload("x")}}, 0); err != nil {
		t.Fatal(err)
	}
	for _, store := range []responsesTable{r.OpenAIResponsesSnapshots.responsesTable, r.OpenAIResponsesItems.responsesTable} {
		if n, err := store.DeleteExpiredBatch(ctx, "k", 1, 10); n != 1 || err != nil {
			t.Fatalf("%s deleted %d: %v", store.table, n, err)
		}
	}
}
func TestReviewRepeatClaim(t *testing.T) {
	ctx := t.Context()
	r := New(openMigrated(t), Options{})
	if err := r.ExpirationSweeps.Schedule(ctx, "dumps", "k", 0); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		c, err := r.ExpirationSweeps.Claim(ctx, "tok", 1, 0)
		if err != nil || c == nil || c.Domain != "dumps" || c.KeyID != "k" || c.Revision != 0 {
			t.Fatalf("claim: %+v %v", c, err)
		}
	}
}

func TestReviewBatchValidation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if changes, err := RunStatements(ctx, nil, nil); err != nil || changes == nil || len(changes) != 0 {
		t.Fatalf("empty batch: %v %v", changes, err)
	}
	r := New(openMigrated(t), Options{})
	reviewAPIKey(t, r, "k")
	err := r.OpenAIResponsesItems.InsertMany(t.Context(), []StoredOpenAIResponsesItem{{ID: "a", APIKeyID: "k", Payload: reviewPayload("x")}, {ID: "b", APIKeyID: "k", RefreshedAt: -1}}, 0)
	if err == nil || err.Error() != "OpenAI Responses refresh timestamp must be a non-negative safe integer" {
		t.Fatal(err)
	}
	price := "bad"
	err = parseStoredMetric(contracts.UsageMetricRecord{Metric: "input_tokens", Quantity: "1.0", UnitPrice: &price})
	if err == nil || !strings.Contains(err.Error(), "unit price") {
		t.Fatal(err)
	}
}

func TestReviewPayloadProperties(t *testing.T) {
	item := jsonx.NewObject(jsonx.M("__proto__", jsonx.Int(1)), jsonx.M("x", jsonx.Int(2)))
	encoded, err := new(payloadEncoder).encodeItemValue(t.Context(), item, nil)
	if err != nil || encodeJSON(encoded) != "{\"x\":2}" {
		t.Fatalf("encode: %v %v", encoded, err)
	}
	decoded, err := parseSkeletonPayload("i", "{\"item\":{\"__proto__\":1,\"x\":2}}")
	if err != nil || encodeJSON(decoded) != "{\"item\":{\"x\":2}}" {
		t.Fatalf("decode: %v %v", decoded, err)
	}
	raw := "{"
	_, a := parseDescriptor("i", raw)
	_, b := parseSkeletonPayload("i", raw)
	_, c := parseUpstreamIDs(&raw, "k")
	if errors.Unwrap(a) == nil || errors.Unwrap(b) == nil || c == nil || errors.Unwrap(c) != nil {
		t.Fatalf("causes: %v %v %v", a, b, c)
	}
}

func TestReviewSnapshotSpread(t *testing.T) {
	s := StoredOpenAIResponsesSnapshot{ItemIDs: "a😃b"}
	if ids := s.Clone().ItemIDStrings(); !slices.Equal(ids, []string{"a", "😃", "b"}) {
		t.Fatal(ids)
	}
	defer func() {
		err, ok := recover().(*jsonx.TypeError)
		if !ok || err.Error() != "snapshot.itemIds is not iterable" {
			t.Errorf("unexpected error: %v", err)
		}
	}()
	s.ItemIDs = jsonx.NewObject()
	s.Clone()
}

func TestReviewPerformanceKeyCollision(t *testing.T) {
	r := New(openMigrated(t), Options{})
	for _, pair := range [][2]string{{"a", "b\x00c"}, {"a\x00b", "c"}} {
		dims := contracts.PerformanceDimensions{Hour: "2026-01-01T00", PerformanceMetricsContext: contracts.PerformanceMetricsContext{KeyID: pair[0], Model: pair[1], Upstream: "u", Operation: "chat", RuntimeLocation: "HKG"}}
		if err := r.Performance.RecordNeutral(t.Context(), dims); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := r.Performance.ListAll(t.Context())
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows: %d %v", len(rows), err)
	}
}

func TestReviewStageDeadline(t *testing.T) {
	db := openMigrated(t)
	var tick int64
	r := New(db, Options{Now: func() time.Time { tick++; return time.UnixMilli(tick) }})
	var writes []itemWrite
	for _, id := range []string{"a", "b"} {
		writes = append(writes, itemWrite{item: StoredOpenAIResponsesItem{ID: id, APIKeyID: "k"}, preparedPayload: preparedPayload{file: &payloadFile{Key: id}}})
	}
	if err := r.OpenAIResponsesItems.stageFiles(t.Context(), writes); err != nil {
		t.Fatal(err)
	}
	var n, deadlines int
	if err := db.QueryRow("SELECT count(*),count(DISTINCT collect_after) FROM spilled_files").Scan(&n, &deadlines); err != nil || n != 2 || deadlines != 1 {
		t.Fatalf("staged %d with %d deadlines: %v", n, deadlines, err)
	}
}

func TestReviewPrefixLength(t *testing.T) {
	id := strings.Repeat("/", shared.ModelPrefixMaxLength+10000)
	if pairs := extractPrefixPairs([]string{id}); len(pairs) != shared.ModelPrefixMaxLength {
		t.Fatalf("got %d prefixes", len(pairs))
	}
}
