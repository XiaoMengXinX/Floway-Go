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

type Change struct {
	PreviousVersion     int64
	PreviousModelsCache repo.UpstreamModelsCacheState
	Previous, Next      *shared.UpstreamRecord
	ManualModels        []shared.ModelConfig
	RuntimeLocation     *string
	Scheduler           platform.BackgroundScheduler
}

type RouteDeps struct {
	Background              func(*http.Request) platform.BackgroundScheduler
	SaveStoredUpstream      func(context.Context, Change) (*repo.StoredUpstream, error)
	FullUpstreamActionError func(user *jsonx.Object, upstreamID string) (status int, message string)
	SaveUpstream            func(context.Context, Change) (*shared.UpstreamRecord, error)
}

type RecordSerializer func(base *jsonx.Object, record *shared.UpstreamRecord, manual []jsonx.Value) (*jsonx.Object, error)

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
	SerializeRedacted, SerializeFull RecordSerializer
	SerializeBlueprint               func(base *jsonx.Object) *jsonx.Object
	ProjectResponse                  func(ctx context.Context, record *shared.UpstreamRecord, includeQuota bool) (*jsonx.Object, error)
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
