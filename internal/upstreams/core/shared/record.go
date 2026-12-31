package shared

import (
	"regexp"
	"runtime"
	"sync"
	"weak"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// UpstreamKindPattern accepts a bare slug or a plugin contribution ID.
var UpstreamKindPattern = regexp.MustCompile(`^(?:[a-z0-9][a-z0-9._-]{0,63}:)?[a-z0-9][a-z0-9-]*$`)

// IsValidUpstreamKind reports whether kind can name a kind of upstream.
func IsValidUpstreamKind(kind string) bool { return UpstreamKindPattern.MatchString(kind) }

// AssertUpstreamKind returns a TypeError unless kind is valid.
func AssertUpstreamKind(kind string) error {
	if !IsValidUpstreamKind(kind) {
		return jsonx.TypeErrorf("Invalid upstream kind: %s", kind)
	}
	return nil
}

// UpstreamCatalogMode says where the models of an upstream come from.
type UpstreamCatalogMode string

const (
	RemoteCatalog      UpstreamCatalogMode = "remote"
	LocalManualCatalog UpstreamCatalogMode = "local-manual"
	HybridCatalog      UpstreamCatalogMode = "hybrid"
)

// UpstreamRecord is a configured upstream.
type UpstreamRecord struct {
	storedFields                *jsonx.Object // version and modelsCache for hooks receiving a stored record
	ID                          string
	Kind                        string
	Name                        string
	Enabled                     bool
	UsageRefreshIntervalMinutes float64
	SortOrder                   float64
	CreatedAt                   string
	UpdatedAt                   string
	Config                      jsonx.Value // defined by the kind
	State                       jsonx.Value // defined by the kind; nil if there is none
	OptionOverrides             Options
	DisabledPublicModelIDs      []string // without the prefix of ModelPrefix
	ProxyFallbackList           []ProxyFallbackEntry
	ModelPrefix                 *ModelPrefixConfig // may be nil
	Hue                         float64
}

// WithStoredFields attaches persistent metadata to the copy passed to plugin hooks.
func (u UpstreamRecord) WithStoredFields(fields *jsonx.Object) *UpstreamRecord {
	u.storedFields = fields
	return &u
}

// StoredFields returns the additional properties of a stored plugin record.
func (u *UpstreamRecord) StoredFields() *jsonx.Object { return u.storedFields }

// UpstreamSnapshot is what serving a request needs of an upstream. It is
// identified by its address and must not be modified.
type UpstreamSnapshot struct {
	ID                string
	Kind              string
	Version           int64
	Config            jsonx.Value
	ProxyFallbackList []ProxyFallbackEntry
}

// ToUpstreamSnapshot returns a new snapshot of a stored version of record. It
// shares configuration and list with record.
func ToUpstreamSnapshot(record *UpstreamRecord, version int64) *UpstreamSnapshot {
	return &UpstreamSnapshot{record.ID, record.Kind, version, record.Config, record.ProxyFallbackList}
}

// NewSnapshotConfigReader returns a function that parses the configuration of
// snapshots of one kind, once per snapshot. Neither errors nor jsonx.Undefined
// are remembered. The function is safe for concurrent use.
func NewSnapshotConfigReader[T any](kind string, parse func(config jsonx.Value) (T, error)) func(*UpstreamSnapshot) (T, error) {
	type entry struct {
		mu    sync.Mutex
		value T
		ready bool
	}
	var parsed sync.Map
	return func(snapshot *UpstreamSnapshot) (T, error) {
		if snapshot.Kind != kind {
			var none T
			return none, jsonx.TypeErrorf("Expected %s upstream record, got %s", kind, snapshot.Kind)
		}
		key := weak.Make(snapshot)
		cached, loaded := parsed.Load(key)
		if !loaded {
			cached, loaded = parsed.LoadOrStore(key, new(entry))
			if !loaded {
				runtime.AddCleanup(snapshot, func(key weak.Pointer[UpstreamSnapshot]) { parsed.Delete(key) }, key)
			}
		}
		e := cached.(*entry)
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.ready {
			return e.value, nil
		}
		value, err := parse(snapshot.Config)
		if err != nil {
			var none T
			return none, err
		}
		if any(value) != jsonx.Undefined {
			e.value, e.ready = value, true
		}
		return value, nil
	}
}

// UpstreamGoneError reports that an upstream was deleted in the meantime, as
// opposed to a storage failure.
type UpstreamGoneError struct{ UpstreamID string }

func (e *UpstreamGoneError) Error() string {
	return "Upstream " + e.UpstreamID + " disappeared before its state could be written"
}

// ErrorName returns "UpstreamGoneError".
func (e *UpstreamGoneError) ErrorName() string { return "UpstreamGoneError" }
