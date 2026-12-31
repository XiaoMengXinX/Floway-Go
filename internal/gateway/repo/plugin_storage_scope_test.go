package repo

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"math"
	"testing"
)

func TestRecoveredPluginScopeLifecycle(t *testing.T) {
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
	if !must(r.Plugins.InsertWithStorageScope(ctx, p)) {
		t.Fatal("insert")
	}
	old := r.PluginStorage.Scoped(p.StorageScope())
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
	if e := old.FileStage(ctx, entry.Key, entry.StorageKey, 500); e != nil {
		t.Fatal(e)
	}
	lease := must(r.Plugins.AcquireInvocationLease(ctx, p.StorageScope()))
	if lease == nil {
		t.Fatal("lease")
	}
	next := *p
	if ok, e := remote.Plugins.UpdateWithScheduledJobs(ctx, p, &next, nil); ok || e == nil {
		t.Fatalf("active lease ignored: %v %v", ok, e)
	}
	if !must(remote.Plugins.RenewInvocationLease(ctx, *lease)) {
		t.Fatal("renew")
	}
	if e := r.Plugins.ReleaseInvocationLease(ctx, *lease); e != nil {
		t.Fatal(e)
	}
	if !must(remote.Plugins.UpdateWithScheduledJobs(ctx, p, &next, []string{"job"})) {
		t.Fatal("update")
	}
	if next.StorageGeneration() == p.StorageGeneration() {
		t.Fatal("ABA")
	}
	if _, e := old.KVSet(ctx, "number", "0", nil, 103); e == nil {
		t.Fatal("stale KV wrote")
	}
	if e := old.FileCommitStaged(ctx, entry); e == nil {
		t.Fatal("stale stage adopted")
	}
	if e := r.PluginStorage.Scoped(next.StorageScope()).FileCommitStaged(ctx, entry); e == nil {
		t.Fatal("new scope adopted old stage")
	}
	if must(r.PluginScheduledJobs.TryClaimForCurrentArchive(ctx, p, "job", "old", 100, 200, 60000)) {
		t.Fatal("stale job resurrected")
	}
	if !must(r.PluginScheduledJobs.TryClaimForCurrentArchive(ctx, &next, "job", "new", 100, 200, 60000)) {
		t.Fatal("valid claim denied")
	}
	if must(r.PluginScheduledJobs.TryClaimForCurrentArchive(ctx, &next, "job", "other", 101, 200, 60000)) {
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

func TestDeletePluginStatementAtomicallyRetiresScopedState(t *testing.T) {
	ctx := t.Context()
	db := openMigrated(t)
	r := New(db, Options{})
	active := PluginServerActive
	create := func(id string) *Plugin {
		p := &Plugin{ID: id, Name: id, Version: "1", SHA256: "same", ArchiveKey: id, ManifestJSON: `{"schemaVersion":2}`, Enabled: true, CreatedAt: "same", UpdatedAt: "same", PluginEvaluation: PluginEvaluation{ServerStatus: &active}}
		if !must(r.Plugins.InsertWithStorageScope(ctx, p)) {
			t.Fatal("insert failed")
		}
		return p
	}
	p := create("one")
	other := create("two")
	scope := r.PluginStorage.Scoped(p.StorageScope())
	if _, e := scope.KVSet(ctx, "k", "1", nil, 100); e != nil {
		t.Fatal(e)
	}
	if e := scope.FileStage(ctx, "file", "shared-file", 500); e != nil {
		t.Fatal(e)
	}
	if e := scope.FileCommitStaged(ctx, StoredPluginFile{Key: "file", StorageKey: "shared-file", ContentType: "text/plain", SizeBytes: 1, UpdatedAt: 100}); e != nil {
		t.Fatal(e)
	}
	// Simulate pre-existing shared metadata; retirement must occur only when the
	// last reference has been removed, even when deletion originates in legacy API.
	if _, e := db.Exec("INSERT INTO plugin_files(plugin_id,key,storage_key,content_type,size_bytes,updated_at) VALUES(?,?,?,?,?,?)", other.ID, "file", "shared-file", "text/plain", 1, 100); e != nil {
		t.Fatal(e)
	}
	if !must(r.PluginScheduledJobs.TryClaim(ctx, p.ID, "job", "token", 100, 200, 60000)) {
		t.Fatal("claim")
	}
	lease := must(r.Plugins.AcquireInvocationLease(ctx, p.StorageScope()))
	if lease == nil {
		t.Fatal("pin missing")
	}
	if ok, e := r.Plugins.DeleteByID(ctx, p.ID); ok || e == nil {
		t.Fatal("legacy delete bypassed active invocation")
	}
	var plugins, kv, files, jobs, retired int
	counts := func() {
		if e := db.QueryRow("SELECT (SELECT count(*) FROM plugins),(SELECT count(*) FROM plugin_kv),(SELECT count(*) FROM plugin_files),(SELECT count(*) FROM plugin_scheduled_jobs),(SELECT count(*) FROM spilled_files WHERE file_key='shared-file' AND state='retired')").Scan(&plugins, &kv, &files, &jobs, &retired); e != nil {
			t.Fatal(e)
		}
	}
	counts()
	if plugins != 2 || kv != 1 || files != 2 || jobs != 1 || retired != 0 {
		t.Fatalf("failed delete changed state: %d %d %d %d %d", plugins, kv, files, jobs, retired)
	}
	if e := r.Plugins.ReleaseInvocationLease(ctx, *lease); e != nil {
		t.Fatal(e)
	}
	if !must(r.Plugins.DeleteWithStorageScope(ctx, p)) {
		t.Fatal("scoped delete failed")
	}
	counts()
	if plugins != 1 || kv != 0 || files != 1 || jobs != 0 || retired != 0 {
		t.Fatalf("shared payload retired too early: %d %d %d %d %d", plugins, kv, files, jobs, retired)
	}
	if !must(r.Plugins.DeleteByID(ctx, other.ID)) {
		t.Fatal("legacy delete failed")
	}
	counts()
	if plugins != 0 || files != 0 || retired != 1 {
		t.Fatalf("last reference not retired: %d %d %d", plugins, files, retired)
	}
}

func TestStagedFileCannotReuseCommittedStorageKey(t *testing.T) {
	ctx := t.Context()
	db := openMigrated(t)
	r := New(db, Options{})
	active := PluginServerActive
	create := func(id string) *Plugin {
		p := &Plugin{ID: id, Name: id, Version: "1", SHA256: "same", ArchiveKey: id, ManifestJSON: `{"schemaVersion":2}`, Enabled: true, CreatedAt: "same", UpdatedAt: "same", PluginEvaluation: PluginEvaluation{ServerStatus: &active}}
		if !must(r.Plugins.InsertWithStorageScope(ctx, p)) {
			t.Fatal("insert")
		}
		return p
	}
	a, b := create("owner-a"), create("owner-b")
	x, y := r.PluginStorage.Scoped(a.StorageScope()), r.PluginStorage.Scoped(b.StorageScope())
	const physical = "committed-blob"
	entry := StoredPluginFile{Key: "original", StorageKey: physical, ContentType: "text/plain", SizeBytes: 3, UpdatedAt: 100}
	if e := x.FileStage(ctx, entry.Key, physical, 120); e != nil {
		t.Fatal(e)
	}
	if e := x.FileCommitStaged(ctx, entry); e != nil {
		t.Fatal(e)
	}
	for _, scope := range []*ScopedPluginStorage{x, y} {
		if e := scope.FileStage(ctx, "new", physical, 120); e == nil {
			t.Fatal("reused committed blob became staged")
		}
	}
	if got := must(x.FileGet(ctx, "original", 101)); got == nil || got.StorageKey != physical || got.SizeBytes != 3 {
		t.Fatal("committed metadata changed", got)
	}
	if got := must(y.FileGet(ctx, "new", 101)); got != nil {
		t.Fatal("failed stage published metadata")
	}
	if keys := must(r.SpilledFiles.ClaimCollectible(ctx, "collector", 130, 120, 10)); len(keys) != 0 {
		t.Fatal("collector saw live blob", keys)
	}
	// Historical shared rows can exist. Removed metadata keys are merely
	// accounting, not permission to delete physical payloads.
	if _, e := db.Exec("INSERT INTO plugin_files(plugin_id,key,storage_key,content_type,size_bytes,expires_at,updated_at) VALUES(?,?,?,?,?,?,?)", b.ID, "shared", physical, "text/plain", 3, 200, 100); e != nil {
		t.Fatal(e)
	}
	if deleted, e := x.FileDelete(ctx, "original", 140); e != nil || !deleted.Deleted {
		t.Fatal(deleted, e)
	}
	if keys := must(r.SpilledFiles.ClaimCollectible(ctx, "collector", 150, 140, 10)); len(keys) != 0 {
		t.Fatal("shared blob collected prematurely", keys)
	}
	if e := x.FileStage(ctx, "retry", physical, 151); e == nil {
		t.Fatal("shared live blob reused")
	}
	// Even expired, unswept metadata protects the key from re-staging.
	if e := x.FileStage(ctx, "retry", physical, 201); e == nil {
		t.Fatal("unswept shared blob reused")
	}
	if removed := must(r.PluginStorage.FileDeleteExpired(ctx, 201, 10)); len(removed) != 1 || removed[0] != physical {
		t.Fatal(removed)
	}
	if keys := must(r.SpilledFiles.ClaimCollectible(ctx, "collector", 202, 201, 10)); len(keys) != 1 || keys[0] != physical {
		t.Fatal("last reference not collectible", keys)
	}
}

func TestInvocationLeaseExpiryCannotRenewOrPinReplacement(t *testing.T) {
	ctx := t.Context()
	db := openMigrated(t)
	r := New(db, Options{})
	active := PluginServerActive
	p := &Plugin{ID: "lease-expiry", Name: "Lease", Version: "1", SHA256: "same", ArchiveKey: "same", ManifestJSON: `{"schemaVersion":2}`, Enabled: true, CreatedAt: "same", UpdatedAt: "same", PluginEvaluation: PluginEvaluation{ServerStatus: &active}}
	if !must(r.Plugins.InsertWithStorageScope(ctx, p)) {
		t.Fatal("insert")
	}
	lease := must(r.Plugins.AcquireInvocationLease(ctx, p.StorageScope()))
	if lease == nil {
		t.Fatal("lease")
	}
	// Synthetic database time boundary, no sleeping or host clock manipulation.
	if _, e := db.Exec("UPDATE plugin_invocation_leases SET expires_at=unixepoch() WHERE token=?", lease.Token); e != nil {
		t.Fatal(e)
	}
	if must(r.Plugins.RenewInvocationLease(ctx, *lease)) {
		t.Fatal("expired invocation revived")
	}
	next := *p
	if !must(r.Plugins.UpdateWithScheduledJobs(ctx, p, &next, nil)) {
		t.Fatal("expired pin blocked replacement")
	}
	if next.StorageGeneration() == p.StorageGeneration() {
		t.Fatal("generation reuse")
	}
	if must(r.Plugins.RenewInvocationLease(ctx, *lease)) {
		t.Fatal("stale invocation revived after ABA")
	}
	fresh := must(r.Plugins.AcquireInvocationLease(ctx, next.StorageScope()))
	if fresh == nil {
		t.Fatal("new lease denied")
	}
	if e := r.Plugins.ReleaseInvocationLease(ctx, *lease); e != nil {
		t.Fatal(e)
	}
	if ok, e := r.Plugins.DeleteWithStorageScope(ctx, &next); ok || e == nil {
		t.Fatal("stale release removed new pin")
	}
	if e := r.Plugins.ReleaseInvocationLease(ctx, *fresh); e != nil {
		t.Fatal(e)
	}
}
