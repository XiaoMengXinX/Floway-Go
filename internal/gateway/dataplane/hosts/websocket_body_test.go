package hosts

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

func TestWebSocketUTF8(t *testing.T) {
	for _, s := range []string{"", "abc", "中文", "a😀bc", jsonx.FromUTF16([]uint16{0xd800, 'a', 0xdc00})} {
		m := httpx.Message{Text: s}
		want := common.WebSocketMessageBytes(m)
		if !webSocketMessageUTF8ReachesThreshold(m, len(want)) || webSocketMessageUTF8ReachesThreshold(m, len(want)+1) {
			t.Fatal(s)
		}
		var chunks [][]byte
		for b, err := range webSocketMessageUTF8Chunks(m, 4) {
			if err != nil || len(b) == 0 || len(b) > 4 || !utf8.Valid(b) {
				t.Fatal(b, err)
			}
			chunks = append(chunks, b)
		}
		if !bytes.Equal(bytes.Join(chunks, nil), want) {
			t.Fatal(chunks, want)
		}
	}
	m := httpx.Message{Binary: true, Data: []byte("123456789")}
	var sizes []int
	for b, err := range webSocketMessageUTF8Chunks(m, 4) {
		if err != nil {
			t.Fatal(err)
		}
		sizes = append(sizes, len(b))
		b[0] = 'x'
	}
	if !slices.Equal(sizes, []int{4, 4, 1}) || string(m.Data) != "x234x678x" || !webSocketMessageUTF8ReachesThreshold(m, 9) || webSocketMessageUTF8ReachesThreshold(m, 10) {
		t.Fatal(sizes, m)
	}
	for _, err := range webSocketMessageUTF8Chunks(m, 3) {
		if err == nil || err.Error() != "chunkBytes must be a safe integer >= 4 (got 3)" {
			t.Fatal(err)
		}
		return
	}
	t.Fatal("missing range error")
}

func TestWebSocketInboundPacks(t *testing.T) {
	ctx := t.Context()
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	check(migrations.Apply(ctx, db, migrations.Files))
	files := &inboundPackFiles{data: map[string][]byte{"ordinary": []byte("durable")}}
	storage := repo.New(db, repo.Options{FileStore: files})
	check(storage.SiteSettings.Save(ctx, repo.SiteSettings{OffloadLargeRequestFields: new(true)}))
	r := mockRequest(ctx, "GET")
	auth, err := requestAuth(r.Context())
	check(err)
	auth.APIKey = &repo.APIKey{ID: "key", Name: "key", Key: "test-key", UserID: 1, CreatedAt: "2026-01-01T00:00:00.000Z", ServerSecret: repo.GenerateServerSecret()}
	check(storage.APIKeys.Save(ctx, auth.APIKey))
	var a archive
	opts := a.options()
	start := time.UnixMilli(1800000000000)
	now := start
	opts.Now = func() time.Time { return now }
	b := opts.Resolvers.Bindings(r)
	b.FileStore, b.Repo = files, storage
	host := pipeline.NewHost(ctx, pipeline.HostOptions{})
	defer host.Close()
	writes := &turnDumps{ctx: ctx, host: host}
	ws := (&connection{ctx: ctx}).services(r, b, opts, "", writes)
	pool := writes.packs
	begin := func(raw string) common.JSONTurn {
		turn, e := ws.BeginJSONTurn(common.TurnOptions{Message: httpx.Message{Text: raw}, Auth: auth, StartedAt: now, Schema: openairesponses.PayloadSpillSchema})
		check(e)
		return turn
	}
	pad := func(raw string) string { return raw + strings.Repeat(" ", offloadBodyThreshold-len(raw)) }
	body := strings.Repeat("a!", 65536)
	keys := map[string]bool{}
	refs := func() map[string]bool { return keys }
	var values []jsonx.Value
	for _, suffix := range []string{"a", "b"} {
		raw := pad(`{"input":"` + body + suffix + `","n":9007199254740993}`)
		turn := begin(raw)
		check(turn.ParseError)
		number, e := jsonx.Encode(turn.Value.(*jsonx.Object).Field("n"))
		check(e)
		if string(number) != "9007199254740993" {
			t.Fatal(string(number))
		}
		value := turn.Value.(*jsonx.Object).Field("input")
		checkInboundText(t, ctx, turn.Services.FileStore, "input", value, body+suffix, true)
		values = append(values, value)
		common.CollectBlobFileKeys(value, keys)
		turn.Finish(new(200), refs)
	}
	if len(keys) != 2 || pool.size() != 2 {
		t.Fatal(keys, pool.size())
	}
	if got, e := storage.SpilledFiles.ClaimCollectible(ctx, "early", start.Add(4*time.Hour).UnixMilli()-1, 0, 10); e != nil || len(got) != 0 {
		t.Fatal(got, e)
	}
	check(storage.WebSearchConfig.Save(ctx, contracts.WebSearchConfig{Backend: "tavily", TavilyAPIKey: "test"}))
	inline := begin(`{"input":"ok"}`)
	if inline.Services.FileStore != pool || inline.Services.UpstreamServices.FileStore != pool {
		t.Fatal("missing connection store")
	}
	search := inline.Services.LocalWebSearch
	config, e := search.LoadConfig(ctx)
	check(e)
	if config.Backend != "tavily" {
		t.Fatal(config)
	}
	check(storage.WebSearchConfig.Save(ctx, contracts.WebSearchConfig{Backend: contracts.WebSearchDisabled}))
	cached, e := inline.Services.SubRequestServices().LocalWebSearch.LoadConfig(ctx)
	check(e)
	if cached != config {
		t.Fatal(cached)
	}
	for key := range keys {
		data, e := pool.GetRange(ctx, key, 1, 3)
		check(e)
		if string(data) != "!a!" {
			t.Fatal(data)
		}
		source, e := pool.GetStreamRange(ctx, key, 1, 3)
		check(e)
		data, e = io.ReadAll(source)
		check(e)
		check(source.Close())
		if string(data) != "!a!" {
			t.Fatal(data)
		}
		if e = pool.Put(ctx, key, nil); e == nil || e.Error() != "ConnectionInboundPackPool: virtual pack keys are read-only ("+key+")" {
			t.Fatal(e)
		}
		if e = pool.DeleteKeys(ctx, []string{"ordinary", key}); e == nil || e.Error() != "ConnectionInboundPackPool: virtual pack keys cannot be deleted individually ("+key+")" {
			t.Fatal(e)
		}
	}
	if got, e := pool.Get(ctx, "ordinary"); e != nil || string(got) != "durable" {
		t.Fatal(got, e)
	}
	item := jsonx.NewObject(jsonx.M("content", values[0]))
	h, e := common.ResponsesContentHasherFor(auth)
	check(e)
	digest, e := h.HashValue(item)
	check(e)
	check(storage.OpenAIResponsesItems.InsertMany(ctx, []repo.StoredOpenAIResponsesItem{{APIKeyID: "key", ID: "msg", ItemHash: digest, Payload: jsonx.NewObject(jsonx.M("item", item)), RefreshedAt: float64(start.UnixMilli())}}, 0, pool))
	now = start.Add(3*time.Hour - time.Millisecond)
	if inline.HasExpiredBlobs(jsonx.NewArray(values...)) {
		t.Fatal("early expiry")
	}
	now = now.Add(time.Millisecond)
	if !inline.HasExpiredBlobs(values[0]) {
		t.Fatal("missing expiry")
	}
	now = start
	ids := pool.retire(nil)
	if len(ids) != 2 || len(pool.retire(keys)) != 0 || !inline.HasExpiredBlobs(values[0]) {
		t.Fatal(ids)
	}
	checkInboundText(t, ctx, pool, "retiring", values[0], body+"a", true)
	check(pool.discard(ctx, ids))
	inline.Finish(new(200), nil)
	if pool.size() != 0 || inline.HasExpiredBlobs(values[0]) {
		t.Fatal(pool.size())
	}
	for key := range keys {
		if got, e := pool.Get(ctx, key); e != nil || got != nil {
			t.Fatal(got, e)
		}
	}
	rows, e := storage.OpenAIResponsesItems.LookupMany(ctx, "key", []string{"msg"}, 0)
	check(e)
	if len(rows) != 1 {
		t.Fatal(len(rows))
	}
	checkInboundText(t, ctx, newConnectionPacks(files), "durable", rows[0].Payload.Field("item").(*jsonx.Object).Field("content"), body+"a", true)
	for _, bad := range []string{pad(`{"input":"` + body + `"`), pad(`{"input":"` + body + `",!`)} {
		turn := begin(bad)
		if turn.ParseError == nil || turn.Finish != nil || pool.size() != 0 {
			t.Fatal(turn.ParseError, pool.size())
		}
	}
	auth.APIKey.DumpRetentionSeconds = new(int64)
	short := begin(pad(`{"extra":"` + body + `"}`))
	if pool.size() != 0 {
		t.Fatal("ineligible field allocated a pack")
	}
	short.Finish(nil, nil)
	invalid := begin(pad(`{"input":"` + body + `"`))
	if invalid.ParseError == nil || invalid.Finish != nil {
		t.Fatal("invalid streamed JSON accepted")
	}
	capture := pad(`{"input":"` + body + `"}`)
	unreferenced := begin(capture)
	check(unreferenced.ParseError)
	unreferenced.Finish(new(200), func() map[string]bool { return nil })
	writes.pending.Wait()
	if pool.size() != 0 || len(a.writes) != 1 || string(a.writes[0].Request.Body.Bytes) != capture || a.writes[0].Meta.Field("requestBytes") != jsonx.Int(offloadBodyThreshold) || a.discards != 3 {
		t.Fatal(pool.size(), len(a.writes), a.discards)
	}
	auth.APIKey.DumpRetentionSeconds = nil
	last := begin(capture)
	check(last.ParseError)
	common.CollectBlobFileKeys(last.Value, keys)
	last.Finish(new(200), refs)
	if pool.size() != 1 {
		t.Fatal(pool.size())
	}
	check(storage.SiteSettings.Save(ctx, repo.SiteSettings{OffloadLargeRequestFields: new(false)}))
	plain := begin(pad(`{"input":"` + body + `"}`))
	checkInboundText(t, ctx, pool, "disabled", plain.Value.(*jsonx.Object).Field("input"), body, false)
	updated, e := plain.Services.LocalWebSearch.LoadConfig(ctx)
	check(e)
	if updated.Backend != contracts.WebSearchDisabled {
		t.Fatal(updated)
	}
	plain.Finish(nil, refs)
	writes.drain()
	var count int
	check(db.QueryRow("SELECT count(*) FROM spilled_files WHERE file_key LIKE 'inbound-json-packs/%'").Scan(&count))
	if count != 0 || len(files.deleted) != 7 || pool.size() != 0 {
		t.Fatal(count, files.deleted)
	}
}
