package repo

import (
	"math"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
)

func TestPluginStorageAcrossArchiveUpdates(t *testing.T) {
	ctx := t.Context()
	db := openMigrated(t)
	r := New(db, Options{})
	var path string
	if e := db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); e != nil {
		t.Fatal(e)
	}
	other, e := sqldb.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { other.Close() })
	remote := New(other, Options{})
	active := PluginServerActive
	p := &Plugin{ID: "test", Name: "name", Version: "1", SHA256: "same", ArchiveKey: "same", ManifestJSON: `{"schemaVersion":2,"contributions":{"scheduledJobs":[{"id":"job","intervalMs":60000}]}}`, Enabled: true, CreatedAt: "same", UpdatedAt: "same", PluginEvaluation: PluginEvaluation{ServerStatus: &active}}
	if !must(r.Plugins.Insert(ctx, p)) {
		t.Fatal("insert")
	}
	old := r.PluginStorage.ForPlugin(p.ID)
	if must(old.KVSet(ctx, "number", "9007199254740992", nil, 100)) != 1 {
		t.Fatal("set")
	}
	if v := must(old.KVIncrement(ctx, "number", 1, nil, 101)); v != 9007199254740992 {
		t.Fatal(v)
	}
	if _, e := old.KVIncrement(ctx, "number", math.Inf(1), nil, 102); e == nil {
		t.Fatal("overflow accepted")
	}
	entry := StoredPluginFile{Key: "file", StorageKey: "synthetic/file", ContentType: "text/plain", SizeBytes: 1, UpdatedAt: 100}
	next := *p
	next.SHA256 = "updated"
	if !must(remote.Plugins.Update(ctx, &next)) || !must(remote.Plugins.SetEnabled(ctx, p.ID, false, "later")) {
		t.Fatal("update")
	}
	if must(old.KVSet(ctx, "number", "0", nil, 103)) != 3 {
		t.Fatal("version after update")
	}
	if err := old.FilePut(ctx, entry); err != nil {
		t.Fatal(err)
	}
	if !must(remote.PluginScheduledJobs.TryClaim(ctx, p.ID, "job", "old", 0, 100, 60000)) {
		t.Fatal("initial claim")
	}
	if !must(r.PluginScheduledJobs.TryClaim(ctx, next.ID, "job", "new", 100, 200, 60000)) {
		t.Fatal("valid claim denied")
	}
	if must(r.PluginScheduledJobs.TryClaim(ctx, next.ID, "job", "other", 101, 200, 60000)) {
		t.Fatal("duplicate claim")
	}
	if e := r.PluginScheduledJobs.MarkFinished(ctx, "test", "job", "old", 105, nil); e != nil {
		t.Fatal(e)
	}
	jobs := must(r.PluginScheduledJobs.ListAll(ctx))
	if len(jobs) != 1 || jobs[0].LockedUntil == nil {
		t.Fatal("stale completion unlocked")
	}
}

func TestPluginUninstallSteps(t *testing.T) {
	ctx := t.Context()
	db := openMigrated(t)
	r := New(db, Options{})
	active := PluginServerActive
	create := func(id string) *Plugin {
		p := &Plugin{ID: id, Name: id, Version: "1", SHA256: "same", ArchiveKey: id, ManifestJSON: `{"schemaVersion":2}`, Enabled: true, CreatedAt: "same", UpdatedAt: "same", PluginEvaluation: PluginEvaluation{ServerStatus: &active}}
		if !must(r.Plugins.Insert(ctx, p)) {
			t.Fatal("insert failed")
		}
		return p
	}
	p := create("one")
	other := create("two")
	scope := r.PluginStorage.ForPlugin(p.ID)
	if _, e := scope.KVSet(ctx, "k", "1", nil, 100); e != nil {
		t.Fatal(e)
	}
	if e := scope.FilePut(ctx, StoredPluginFile{Key: "file", StorageKey: "one-file", ContentType: "text/plain", SizeBytes: 1, UpdatedAt: 100}); e != nil {
		t.Fatal(e)
	}
	if err := r.PluginStorage.ForPlugin(other.ID).FilePut(ctx, StoredPluginFile{Key: "file", StorageKey: "other-file", ContentType: "text/plain", SizeBytes: 1, UpdatedAt: 100}); err != nil {
		t.Fatal(err)
	}
	if !must(r.PluginScheduledJobs.TryClaim(ctx, p.ID, "job", "token", 100, 200, 60000)) {
		t.Fatal("claim")
	}
	if !must(r.Plugins.DeleteByID(ctx, p.ID)) {
		t.Fatal("delete")
	}
	var plugins, kv, files, jobs, retired int
	counts := func() {
		if e := db.QueryRow("SELECT (SELECT count(*) FROM plugins),(SELECT count(*) FROM plugin_kv),(SELECT count(*) FROM plugin_files),(SELECT count(*) FROM plugin_scheduled_jobs),(SELECT count(*) FROM spilled_files WHERE state='retired')").Scan(&plugins, &kv, &files, &jobs, &retired); e != nil {
			t.Fatal(e)
		}
	}
	counts()
	if plugins != 1 || kv != 1 || files != 2 || jobs != 1 || retired != 0 {
		t.Fatalf("after plugin deletion: %d %d %d %d %d", plugins, kv, files, jobs, retired)
	}
	if err := r.PluginScheduledJobs.DeleteAllForPlugin(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := scope.KVDeleteAll(ctx); err != nil {
		t.Fatal(err)
	}
	if keys := must(scope.FileDeleteAll(ctx)); len(keys) != 1 || keys[0] != "one-file" {
		t.Fatal(keys)
	}
	counts()
	if plugins != 1 || kv != 0 || files != 1 || jobs != 0 || retired != 1 {
		t.Fatalf("after storage deletion: %d %d %d %d %d", plugins, kv, files, jobs, retired)
	}
	if !must(r.Plugins.DeleteByID(ctx, other.ID)) {
		t.Fatal("delete failed")
	}
	if keys := must(r.PluginStorage.ForPlugin(other.ID).FileDeleteAll(ctx)); len(keys) != 1 || keys[0] != "other-file" {
		t.Fatal(keys)
	}
	counts()
	if plugins != 0 || files != 0 || retired != 2 {
		t.Fatalf("last reference not retired: %d %d %d", plugins, files, retired)
	}
}

func TestPluginFileExpiry(t *testing.T) {
	ctx := t.Context()
	r := New(openMigrated(t), Options{})
	x, y := r.PluginStorage.ForPlugin("x"), r.PluginStorage.ForPlugin("y")
	expiry := int64(200)
	entry := StoredPluginFile{Key: "original", StorageKey: "first", ContentType: "text/plain", SizeBytes: 3, UpdatedAt: 100, ExpiresAt: &expiry}
	if err := x.FilePut(ctx, entry); err != nil {
		t.Fatal(err)
	}
	if got := must(x.FileGet(ctx, "original", 101)); got == nil || got.StorageKey != "first" || got.SizeBytes != 3 {
		t.Fatal(got)
	}
	if got := must(y.FileGet(ctx, "original", 101)); got != nil {
		t.Fatal(got)
	}
	if keys := must(r.SpilledFiles.ClaimCollectible(ctx, "collector", 130, 120, 10)); len(keys) != 0 {
		t.Fatal(keys)
	}
	if got := must(x.FileDelete(ctx, "original", 140)); !got.Deleted || got.StorageKey == nil || *got.StorageKey != "first" {
		t.Fatal(got)
	}
	entry.StorageKey = "second"
	if err := y.FilePut(ctx, entry); err != nil {
		t.Fatal(err)
	}
	if keys := must(r.PluginStorage.FileDeleteExpired(ctx, 199, 10)); len(keys) != 0 {
		t.Fatal(keys)
	}
	if keys := must(r.PluginStorage.FileDeleteExpired(ctx, 200, 10)); len(keys) != 1 || keys[0] != "second" {
		t.Fatal(keys)
	}
	if keys := must(r.SpilledFiles.ClaimCollectible(ctx, "collector", 202, 201, 10)); len(keys) != 2 || keys[0] != "first" || keys[1] != "second" {
		t.Fatal(keys)
	}
}

func TestPluginWritesAfterUninstall(t *testing.T) {
	ctx := t.Context()
	r := New(openMigrated(t), Options{})
	p := &Plugin{ID: "late", Name: "Late", Version: "1", SHA256: "hash", ArchiveKey: "archive", ManifestJSON: `{"schemaVersion":1}`, CreatedAt: "now", UpdatedAt: "now"}
	if !must(r.Plugins.Insert(ctx, p)) {
		t.Fatal("insert")
	}
	handle := r.PluginStorage.ForPlugin(p.ID)
	if !must(r.Plugins.DeleteByID(ctx, p.ID)) {
		t.Fatal("delete")
	}
	if must(handle.KVSet(ctx, "k", "1", nil, 100)) != 1 {
		t.Fatal("late write")
	}
	if !must(r.Plugins.Insert(ctx, p)) {
		t.Fatal("reinstall")
	}
	if v := must(r.PluginStorage.ForPlugin(p.ID).KVGet(ctx, "k", 101)); v == nil || v.ValueJSON != "1" {
		t.Fatal(v)
	}
}

func TestPluginJobIntervalAndPruning(t *testing.T) {
	ctx := t.Context()
	jobs := New(openMigrated(t), Options{}).PluginScheduledJobs
	for _, pair := range [][2]string{{"a", "keep"}, {"a", "stale"}, {"b", "stale"}} {
		if !must(jobs.TryClaim(ctx, pair[0], pair[1], "first", 100, 200, 60)) {
			t.Fatal(pair)
		}
	}
	message := "failed"
	if err := jobs.MarkFinished(ctx, "a", "keep", "first", 120, &message); err != nil {
		t.Fatal(err)
	}
	if err := jobs.DeleteStaleJobs(ctx, "a", []string{"keep"}); err != nil {
		t.Fatal(err)
	}
	rows := must(jobs.ListAll(ctx))
	if len(rows) != 2 || rows[0].JobID != "keep" || rows[0].LastError == nil || *rows[0].LastError != message || rows[0].LockedUntil != nil || rows[1].PluginID != "b" {
		t.Fatal(rows)
	}
	if must(jobs.TryClaim(ctx, "a", "keep", "early", 179, 300, 60)) || !must(jobs.TryClaim(ctx, "a", "keep", "due", 180, 300, 60)) {
		t.Fatal("interval boundary")
	}
	if err := jobs.DeleteStaleJobs(ctx, "a", nil); err != nil {
		t.Fatal(err)
	}
	if rows := must(jobs.ListAll(ctx)); len(rows) != 1 || rows[0].PluginID != "b" {
		t.Fatal(rows)
	}
}

func TestPluginFileReplacement(t *testing.T) {
	ctx := t.Context()
	r := New(openMigrated(t), Options{})
	files := r.PluginStorage.ForPlugin("a")
	v := StoredPluginFile{Key: "item", StorageKey: "first", ContentType: "text/plain", SizeBytes: 3, UpdatedAt: 1}
	if err := files.FilePut(ctx, v); err != nil {
		t.Fatal(err)
	}
	v.StorageKey = "second"
	v.UpdatedAt = 2
	if err := files.FilePut(ctx, v); err != nil {
		t.Fatal(err)
	}
	if got := must(files.FileGet(ctx, v.Key, 3)); got == nil || *got != v {
		t.Fatal(got)
	}
	if retired := must(r.SpilledFiles.ClaimCollectible(ctx, "collector", 3, 0, 10)); len(retired) != 1 || retired[0] != "first" {
		t.Fatal(retired)
	}
}

func TestPluginKVExpiryAndConditionalWrites(t *testing.T) {
	ctx := t.Context()
	kv := New(openMigrated(t), Options{}).PluginStorage.ForPlugin("kv")
	expiry := int64(200)
	if got := must(kv.KVSetIfAbsent(ctx, "a", "1", &expiry, 100)); !got.OK || got.Version != 1 {
		t.Fatal(got)
	}
	if got := must(kv.KVSetIfAbsent(ctx, "a", "2", nil, 110)); got.OK {
		t.Fatal(got)
	}
	if got := must(kv.KVCompareAndSet(ctx, "a", 1, "3", Optional[*int64]{}, 120)); !got.OK || got.Version != 2 {
		t.Fatal(got)
	}
	if got := must(kv.KVCompareAndSet(ctx, "a", 1, "4", Optional[*int64]{Set: true}, 130)); got.OK {
		t.Fatal(got)
	}
	later := int64(300)
	if got := must(kv.KVIncrement(ctx, "a", -0.5, &PluginKVIncrementTTL{ExpiresAt: &later, Mode: "create-only"}, 150)); got != 2.5 {
		t.Fatal(got)
	}
	if got := must(kv.KVGet(ctx, "a", 199)); got == nil || got.Version != 3 || got.ExpiresAt == nil || *got.ExpiresAt != expiry {
		t.Fatal(got)
	}
	if got := must(kv.KVGet(ctx, "a", 200)); got != nil {
		t.Fatal(got)
	}
	if got := must(kv.KVSetIfAbsent(ctx, "a", "true", &later, 200)); !got.OK || got.Version != 1 {
		t.Fatal(got)
	}
	if _, err := kv.KVIncrement(ctx, "a", 1, nil, 210); err != ErrPluginKVNotNumeric {
		t.Fatal(err)
	}
	if got := must(kv.KVGet(ctx, "a", 211)); got == nil || got.Version != 1 || got.ValueJSON != "true" {
		t.Fatal(got)
	}
	if must(kv.KVDelete(ctx, "a", 300)) || must(kv.KVGet(ctx, "a", 299)) != nil {
		t.Fatal("expired delete")
	}
}

func TestPluginKVIncrementSQLiteNumbers(t *testing.T) {
	ctx := t.Context()
	kv := New(openMigrated(t), Options{}).PluginStorage.ForPlugin("math")
	for _, tc := range []struct {
		initial string
		delta   float64
		want    string
	}{
		{"9007199254740992", 1, "9007199254740993"},
		{"0.1", 0.2, "0.30000000000000004"},
		{"2.5", 0.5, "3.0"},
		{"1e21", 1, "1.0e+21"},
		{"9223372036854774784", 1024, "9.2233720368547758e+18"},
	} {
		must(kv.KVSet(ctx, "n", tc.initial, nil, 1))
		got := must(kv.KVIncrement(ctx, "n", tc.delta, nil, 2))
		if row := must(kv.KVGet(ctx, "n", 3)); row.ValueJSON != tc.want {
			t.Errorf("%s + %v = %v stored %s, want %s", tc.initial, tc.delta, got, row.ValueJSON, tc.want)
		}
	}
}

func TestPluginKVIncrementRejectedValues(t *testing.T) {
	ctx := t.Context()
	kv := New(openMigrated(t), Options{}).PluginStorage.ForPlugin("invalid")
	for _, input := range []string{"1e308", "true", "0x10", "1_0"} {
		version := must(kv.KVSet(ctx, "n", input, nil, 1))
		_, err := kv.KVIncrement(ctx, "n", 1e308, nil, 2)
		if input == "0x10" || input == "1_0" {
			if err == nil || err.Error() != "malformed JSON" {
				t.Fatalf("%s: %v", input, err)
			}
		} else if err != ErrPluginKVNotNumeric {
			t.Fatalf("%s: %v", input, err)
		}
		if row := must(kv.KVGet(ctx, "n", 3)); row.ValueJSON != input || row.Version != version {
			t.Fatal(row)
		}
	}
}

func TestPluginFileRetirementConflict(t *testing.T) {
	ctx := t.Context()
	db := openMigrated(t)
	store := New(db, Options{}).PluginStorage
	x, y := store.ForPlugin(`p"é`), store.ForPlugin("other")
	v := StoredPluginFile{Key: `a\b`, StorageKey: "shared", ContentType: "text/plain"}
	for _, s := range []*ScopedPluginStorage{x, y} {
		if err := s.FilePut(ctx, v); err != nil {
			t.Fatal(err)
		}
	}
	if result := must(x.FileDelete(ctx, v.Key, 1)); !result.Deleted {
		t.Fatal(result)
	}
	var owner string
	if err := db.QueryRow("SELECT owner_key FROM spilled_files WHERE file_key='shared' AND owner_kind='plugin-file' AND state='retired' AND collect_after=0 AND claim_token IS NULL AND claimed_at IS NULL").Scan(&owner); err != nil || owner != `["p\"é","a\\b"]` {
		t.Fatal(owner, err)
	}
	if _, err := y.FileDeleteAll(ctx); err == nil || err.Error() != "UNIQUE constraint failed: spilled_files.file_key" {
		t.Fatal(err)
	}
	if got := must(y.FileGet(ctx, v.Key, 2)); got == nil || *got != v {
		t.Fatal(got)
	}
}
