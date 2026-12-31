package controlplane

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

// ManualModelsInput carries native rows or the original JS value until save.
// A nil Raw means no plugin value was supplied. A pointer to nil is explicit null.
type ManualModelsInput struct {
	Models []shared.ModelConfig
	Raw    *jsonx.Value
}

func (m ManualModelsInput) HasRawValue() bool {
	return m.Raw != nil && *m.Raw != nil
}

type Change struct {
	PreviousVersion     int64
	PreviousModelsCache repo.UpstreamModelsCacheState
	Previous, Next      *shared.UpstreamRecord
	ManualModels        []shared.ModelConfig
	RawManualModels     *jsonx.Value
	RuntimeLocation     *string
	Scheduler           platform.BackgroundScheduler
}

type RouteDeps struct {
	ListPluginsWithContribution func(context.Context, string) (*jsonx.Array, error)
	Background                  func(*http.Request) platform.BackgroundScheduler
	SaveStoredUpstream          func(context.Context, Change) (*repo.StoredUpstream, error)
	FullUpstreamActionError     func(user *jsonx.Object, upstreamID string) (status int, message string)
	SaveUpstream                func(context.Context, Change) (*shared.UpstreamRecord, error)
}

// RecordSerializer returns the provider value before Dashboard projection.
type RecordSerializer func(base *jsonx.Object, record *shared.UpstreamRecord, manual []jsonx.Value) (jsonx.Value, error)

// ObjectSerializer adapts a built-in provider's typed serializer.
func ObjectSerializer(fn func(*jsonx.Object, *shared.UpstreamRecord, []jsonx.Value) (*jsonx.Object, error)) RecordSerializer {
	return func(base *jsonx.Object, record *shared.UpstreamRecord, manual []jsonx.Value) (jsonx.Value, error) {
		return fn(base, record, manual)
	}
}

type DashboardInput struct {
	Record             *repo.StoredUpstream
	Manual             jsonx.Value
	Full, IncludeQuota bool
	Count              *int64
}

type DashboardSerializer func(context.Context, []DashboardInput, map[string]bool) ([]*jsonx.Object, error)

// Registration describes one upstream kind in the management API.
type Registration struct {
	Kind                             string
	Runtime                          *core.Registration
	CreateBodyFields                 []zodx.Field
	NormalizeConfig                  func(record *shared.UpstreamRecord) (jsonx.Value, error)
	NormalizeImportConfig            func(record *shared.UpstreamRecord) (jsonx.Value, error)
	MergeConfigPatch                 func(existing, patch jsonx.Value) (jsonx.Value, error)
	ValidateCreateState              func(raw jsonx.Value) (jsonx.Value, error)
	NormalizeImportState             func(raw jsonx.Value) (jsonx.Value, error)
	StateSurvivesConfigChange        func(previous, next jsonx.Value) (bool, error)
	ValidateManualModels             func(raw jsonx.Value) ([]shared.ModelConfig, error)
	ValidateManualModelsInput        func(raw jsonx.Value, asMethod bool) (ManualModelsInput, error)
	SerializeRedacted, SerializeFull RecordSerializer
	SerializeBlueprint               func(base *jsonx.Object) *jsonx.Object
	ProjectResponse                  func(context.Context, *shared.UpstreamRecord, bool) (*jsonx.Object, error)
	SerializeDashboard               DashboardSerializer
	PrepareExport                    func(*shared.UpstreamRecord, []jsonx.Value) jsonx.Value
	CreateRoutes                     func(RouteDeps) http.Handler
}

func (r *Registration) UpstreamKind() string { return r.Kind }

// Registry admits builtin registrations only at construction.
type Registry interface {
	Find(string) (*Registration, bool)
	Get(string) (*Registration, error)
	Has(string) bool
	IsBuiltin(string) bool
	List() []*Registration
	Kinds() []string
	SetPluginOverlay(string, []*Registration) (bool, error)
	ClearPluginOverlay(string) (bool, error)
	PluginOwner(string) (string, bool)
	Subscribe(*shared.Listener) func()
}

func NewRegistry(builtins ...*Registration) (Registry, error) {
	registry := shared.NewLayeredRegistry[*Registration]("Upstream control-plane registration", "UpstreamControlPlaneRegistry")
	for _, r := range builtins {
		if err := registry.RegisterBuiltin(r); err != nil {
			return nil, err
		}
	}
	return registry, nil
}

// ValidateCreateUpstreamBody uses the current overlay, even for a builtin kind.
func ValidateCreateUpstreamBody(ctx context.Context, registry Registry, raw jsonx.Value) (*jsonx.Object, error) {
	body, ok := raw.(*jsonx.Object)
	if !ok {
		if !IsRecord(raw) {
			return nil, &zodx.RequestError{Status: http.StatusBadRequest, Message: "Request body must be a JSON object"}
		}
		body = jsonx.NewObject()
	}
	kind, _ := body.String("kind")
	registration, ok := registry.Find(kind)
	if !ok {
		return nil, &zodx.RequestError{Status: http.StatusBadRequest, Message: "kind must be one of: " + strings.Join(registry.Kinds(), ", ")}
	}
	schema := zodx.Object(zodx.F("kind", zodx.Literal(kind))).Extend(UpstreamBaseFields...).Extend(registration.CreateBodyFields...)
	data, err := zodx.Parse(ctx, schema, body)
	if err != nil {
		var invalid *zodx.Error
		if errors.As(err, &invalid) {
			return nil, &zodx.RequestError{Status: http.StatusBadRequest, Message: invalid.FirstMessage()}
		}
		return nil, err
	}
	return data.(*jsonx.Object), nil
}
