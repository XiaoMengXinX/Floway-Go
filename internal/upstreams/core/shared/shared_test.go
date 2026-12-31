package shared_test

import (
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestNamespacedUpstreamKind(t *testing.T) {
	for _, tc := range []struct {
		kind  string
		valid bool
	}{
		{"acme.demo_v2:my-up", true},
		{strings.Repeat("a", 64) + ":" + strings.Repeat("0", 65), true},
		{strings.Repeat("a", 65) + ":x", false},
		{"acme.demo", false}, {"acme:", false}, {":x", false}, {"a:b:c", false},
		{"a:b.c", false}, {"a:b_c", false}, {"A:b", false}, {"a:-b", false},
	} {
		if shared.IsValidUpstreamKind(tc.kind) != tc.valid {
			t.Errorf("kind %q, want valid=%v", tc.kind, tc.valid)
		}
	}
}

func TestSnapshotConfigReaderConcurrent(t *testing.T) {
	t.Parallel()
	type config struct{ n int64 }
	var calls atomic.Int64
	read := shared.NewSnapshotConfigReader("k", func(jsonx.Value) (*config, error) { return &config{calls.Add(1)}, nil })
	snapshot := &shared.UpstreamSnapshot{Kind: "k"}
	results := make([]*config, 16)
	var group sync.WaitGroup
	for i := range results {
		group.Go(func() { results[i], _ = read(snapshot) })
	}
	group.Wait()
	if calls.Load() != 1 {
		t.Fatalf("parsed %d times", calls.Load())
	}
	for _, result := range results {
		if result != results[0] {
			t.Fatal("readers of one snapshot got different configurations")
		}
	}
}

func TestSnapshotConfigReaderReleasesSnapshots(t *testing.T) {
	t.Parallel()
	read := shared.NewSnapshotConfigReader("k", func(config jsonx.Value) (jsonx.Value, error) { return config, nil })
	collected := make(chan struct{})
	func() {
		snapshot := &shared.UpstreamSnapshot{Kind: "k"}
		runtime.AddCleanup(snapshot, func(done chan struct{}) { close(done) }, collected)
		if _, err := read(snapshot); err != nil {
			t.Error(err)
		}
	}()
	deadline := time.After(10 * time.Second)
	for {
		runtime.GC()
		select {
		case <-collected:
			return
		case <-deadline:
			t.Fatal("the reader keeps the snapshot alive")
		case <-time.After(time.Millisecond):
		}
	}
}

func TestRegistryListenerError(t *testing.T) {
	t.Parallel()
	registry := shared.NewLayeredRegistry[*entry]("Upstream", "registry")
	failure := errors.New("failure")
	var notified []string
	registry.Subscribe(&shared.Listener{Notify: func() error { notified = append(notified, "first"); return failure }})
	registry.Subscribe(&shared.Listener{Notify: func() error { notified = append(notified, "second"); return nil }})
	if err := registry.RegisterBuiltin(&entry{"a"}); err != failure {
		t.Errorf("got error %v", err)
	}
	if !registry.Has("a") || registry.Version() != 1 || !slices.Equal(notified, []string{"first"}) {
		t.Errorf("got version %d, notified %q", registry.Version(), notified)
	}
}

func TestRegistrySubscribeOnce(t *testing.T) {
	t.Parallel()
	registry := shared.NewLayeredRegistry[*entry]("Upstream", "registry")
	calls := 0
	listener := &shared.Listener{Notify: func() error { calls++; return nil }}
	registry.Subscribe(listener)
	unsubscribe := registry.Subscribe(listener)
	if err := registry.RegisterBuiltin(&entry{"a"}); err != nil || calls != 1 {
		t.Errorf("got error %v and %d calls", err, calls)
	}
	unsubscribe()
	if err := registry.RegisterBuiltin(&entry{"b"}); err != nil || calls != 1 {
		t.Errorf("got error %v and %d calls after unsubscribing", err, calls)
	}
}

func TestRegistryReentrantChange(t *testing.T) {
	registry := shared.NewLayeredRegistry[*entry]("Upstream", "registry")
	var versions []int
	registry.Subscribe(&shared.Listener{Notify: func() error {
		v := registry.Version()
		versions = append(versions, v)
		if v == 1 {
			return registry.RegisterBuiltin(&entry{"second"})
		}
		return nil
	}})
	if err := registry.RegisterBuiltin(&entry{"first"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(versions, []int{1, 2}) || !registry.Has("second") {
		t.Fatal(versions)
	}
}

func TestRegistryConcurrent(t *testing.T) {
	t.Parallel()
	registry := shared.NewLayeredRegistry[*entry]("Upstream", "registry")
	var notifications atomic.Int64
	registry.Subscribe(&shared.Listener{Notify: func() error {
		version := registry.Version()
		notifications.Add(1)
		runtime.Gosched()
		registry.List()
		if registry.Version() < version {
			t.Error("version decreased during notification")
		}
		return nil
	}})
	if err := registry.RegisterBuiltin(&entry{"a"}); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for _, plugin := range []string{"p", "q", "r"} {
		group.Go(func() {
			for range 100 {
				if _, err := registry.SetPluginOverlay(plugin, []*entry{{plugin}}); err != nil {
					t.Error(err)
				}
				if _, err := registry.Get("a"); err != nil {
					t.Error(err)
				}
				if _, err := registry.ClearPluginOverlay(plugin); err != nil {
					t.Error(err)
				}
			}
		})
	}
	group.Wait()
	if notifications.Load() != 601 {
		t.Fatalf("got %d notifications", notifications.Load())
	}
	if kinds := registry.Kinds(); !slices.Equal(kinds, []string{"a"}) || registry.Version() != 601 {
		t.Errorf("got %q, version %d", kinds, registry.Version())
	}
}

func TestProxyFallbackListUppercase(t *testing.T) {
	t.Parallel()
	// Lower-case letters whose upper-case forms are new in Unicode 18.
	got := shared.NormalizeProxyFallbackList([]shared.ProxyFallbackEntry{{ID: "p", Colos: []string{"\u0277x", "\U0001DF49", "\U0001DF95"}}})
	if want := []string{"\uA7DDX", "\U0001DF48", "SS"}; !slices.Equal(got[0].Colos, want) {
		t.Errorf("got %+q, want %+q", got[0].Colos, want)
	}
}

func TestEndpointAndGenerationTruthiness(t *testing.T) {
	if got := shared.KindForEndpoints(jsonx.NewObject(jsonx.M("openaiEmbeddings", false), jsonx.M("decision", jsonx.NewObject()))); got != shared.Decision {
		t.Errorf("kind: %s", got)
	}
	modalities := jsonx.NewObject(jsonx.M("input", jsonx.NewArray("text")), jsonx.M("output", jsonx.NewArray("text")))
	generation := jsonx.NewObject(jsonx.M("modalities", modalities), jsonx.M("reasoning", nil))
	if got := shared.ReconcileGeneration(generation, jsonx.NewObject(jsonx.M("openaiResponses", jsonx.NewObject()))); got != nil {
		t.Errorf("generation: %v", got)
	}
}
