package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/upstreams"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type setupSession struct {
	registry      cp.Registry
	id            string
	manifest      *jsonx.Object
	mu            sync.Mutex
	registrations []any
}

func (s *setupSession) AttachContext(ctx *jsonx.Object) error {
	ctx.Set("registerUpstream", host.RegistrationCallback(sessionCallback(s, func(s *setupSession, v any) {
		s.mu.Lock()
		s.registrations = append(s.registrations, v)
		s.mu.Unlock()
	})))
	return nil
}

func (s *setupSession) Preflight() (plugins.SessionResult, error) {
	result, _, err := s.stagePluginUpstreams()
	return result, err
}

func (s *setupSession) Activate() (plugins.SessionResult, error) {
	result, regs, err := s.stagePluginUpstreams()
	if err != nil {
		return result, err
	}
	runtime := make([]*core.Registration, len(regs))
	for i, r := range regs {
		runtime[i] = r.Runtime
	}
	changed, err := core.Registry.SetPluginOverlay(s.id, runtime)
	if err != nil {
		return result, err
	}
	control, err := s.registry.SetPluginOverlay(s.id, regs)
	result.OverlayChanged = changed || control
	return result, err
}

var validCatalogModes = []string{"remote", "local-manual", "hybrid"}

func isConstructibleCreateBodyFields(kind string, fields *jsonx.Object) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	shape := []zodx.Field{zodx.F("kind", zodx.Literal(kind))}
	for name, value := range fields.All() {
		schema, valid := value.(zodx.Schema)
		if !valid {
			return false
		}
		if name == "kind" {
			shape[0] = zodx.F(name, schema)
		} else {
			shape = append(shape, zodx.F(name, schema))
		}
	}
	_, err := zodx.Object(shape...).Run(context.Background(), jsonx.NewObject())
	return err == nil
}

func isValidRegistrationShape(raw *jsonx.Object) bool {
	kind, _ := raw.String("kind")
	rt, _ := raw.Object("runtime")
	mode, _ := rt.String("catalogMode")
	if kind == "" || rt.Field("kind") != kind || !slices.Contains(validCatalogModes, mode) {
		return false
	}
	if _, ok := rt.Object("pipelines"); !ok {
		return false
	}
	if _, ok := rt.Field("getModels").(*host.Function); !ok {
		return false
	}
	if _, ok := rt.Object("defaultOptions"); !ok {
		return false
	}
	fields, ok := raw.Object("createBodyFields")
	if !ok || !isConstructibleCreateBodyFields(kind, fields) {
		return false
	}
	for _, name := range []string{"normalizeConfig", "serializeRedacted", "serializeFull", "serializeBlueprint"} {
		if _, ok := raw.Field(name).(*host.Function); !ok {
			return false
		}
	}
	return true
}

func errorMessage(err error) string {
	var thrown *pipeline.Thrown
	if errors.As(err, &thrown) {
		return common.StringOf(thrown.Value)
	}
	return err.Error()
}

func validateBlueprintSmoke(raw *jsonx.Object) error {
	kind, _ := raw.String("kind")
	rt, _ := raw.Object("runtime")
	defaults, _ := rt.Object("defaultOptions")
	base := upstreams.CreateUpstreamBlueprintBase(defaults)
	return host.ValidateBlueprint(context.Background(), raw.Field("serializeBlueprint"), raw, base, kind)
}

var smokeRouteDeps = jsonx.NewObject(
	jsonx.M("fullUpstreamActionError", host.RejectingFunction("Route smoke test must not invoke fullUpstreamActionError during setup")),
	jsonx.M("listPluginsWithContribution", host.RejectingFunction("Route smoke test must not invoke listPluginsWithContribution during setup")),
	jsonx.M("saveUpstream", host.RejectingFunction("Route smoke test must not invoke saveUpstream during setup")),
)

func validateUpstreamRoutes(fn any) error {
	return host.ValidateRoutes(context.Background(), fn, smokeRouteDeps)
}

type staging struct {
	id          string
	declared    []string
	overrides   map[string]bool
	seen        map[string]bool
	diagnostics *jsonx.Array
}

const setupThrow = "SETUP_THROW"
const activationFailed = "CONTRIBUTION_ACTIVATION_FAILED"

func (s *staging) report(code, message, detail string) {
	s.diagnostics.Append(jsonx.NewObject(jsonx.M("side", "server"), jsonx.M("severity", "error"), jsonx.M("code", code), jsonx.M("message", message), jsonx.M("detail", detail)))
}

func (s *staging) validateUpstreamPipelines(kind string, pipes *jsonx.Object) *jsonx.Object {
	healthy := jsonx.NewObject()
	declared := false
	for name, v := range pipes.All() {
		if v == jsonx.Undefined {
			continue
		}
		declared = true
		op := core.ProtocolOp(name)
		if !slices.Contains(core.ProtocolOps, op) {
			s.report(activationFailed, fmt.Sprintf("Upstream \"%s\" declared unknown protocol op \"%s\".", kind, name), name)
			continue
		}
		p, _ := v.(*pipeline.Pipeline)
		if err := dataplane.ValidateUpstreamPipelineForDataPlane(op, p); err != nil {
			s.report(activationFailed, fmt.Sprintf("Upstream \"%s\" pipeline \"%s\" failed compilation: %s", kind, name, errorMessage(err)), errorMessage(err))
			continue
		}
		healthy.Set(name, p)
	}
	if declared && healthy.Len() == 0 {
		return nil
	}
	return healthy
}

func (s *staging) stageSingleRegistration(raw *jsonx.Object) (*cp.Registration, error) {
	kind, ok := raw.String("kind")
	if !ok {
		kind = "<unknown>"
	}
	if !isValidRegistrationShape(raw) {
		s.report(setupThrow, fmt.Sprintf("Upstream registration \"%s\" does not implement the required control-plane/runtime contract.", kind), kind)
		return nil, nil
	}
	if !slices.Contains(s.declared, kind) {
		s.report(setupThrow, fmt.Sprintf("Plugin \"%s\" registered upstream kind \"%s\" which is not declared in manifest.json contributions.upstreams.", s.id, kind), kind)
		return nil, nil
	}
	if s.seen[kind] {
		s.report(setupThrow, fmt.Sprintf("Plugin \"%s\" registered duplicate upstream kind \"%s\".", s.id, kind), kind)
		return nil, nil
	}
	s.seen[kind] = true
	if s.overrides[kind] && !core.Registry.IsBuiltin(kind) {
		s.report(activationFailed, fmt.Sprintf(`Upstream "%s" declared overridesBuiltin: true, but Floway has no built-in upstream with that kind.`, kind), kind)
		return nil, nil
	}
	if owner, ok := core.Registry.PluginOwner(kind); ok && owner != s.id {
		s.report(setupThrow, fmt.Sprintf("Upstream kind \"%s\" is already registered by active plugin \"%s\".", kind, owner), owner)
		return nil, nil
	}
	if err := validateBlueprintSmoke(raw); err != nil {
		s.report(setupThrow, fmt.Sprintf("Upstream \"%s\" serializeBlueprint() failed: %s", kind, errorMessage(err)), errorMessage(err))
		return nil, nil
	}
	current, err := host.RefreshRegistration(context.Background(), raw)
	if err != nil {
		return nil, err
	}
	raw = current
	rt, _ := raw.Object("runtime")
	pipes, _ := rt.Object("pipelines")
	healthy := s.validateUpstreamPipelines(kind, pipes)
	if healthy == nil {
		return nil, nil
	}
	runtime := rt.ShallowCopy()
	runtime.Set("pipelines", healthy)
	reg := raw.ShallowCopy()
	reg.Set("runtime", runtime)
	reg.Delete("createRoutes")
	if fn := raw.Field("createRoutes"); fn != jsonx.Undefined {
		if err := validateUpstreamRoutes(fn); err != nil {
			s.report(activationFailed, fmt.Sprintf("Upstream \"%s\" control-plane routes failed initialization: %s", kind, errorMessage(err)), errorMessage(err))
		} else {
			reg.Set("createRoutes", fn)
		}
	}
	return host.Registration(reg)
}

func (s *setupSession) stagePluginUpstreams() (plugins.SessionResult, []*cp.Registration, error) {
	st := staging{id: s.id, declared: declaredKinds(s.manifest), seen: map[string]bool{}, diagnostics: jsonx.NewArray()}
	contributions, _ := s.manifest.Object("contributions")
	declarations, _ := contributions.Array("upstreams")
	for _, v := range declarations.All() {
		item := v.(*jsonx.Object)
		if item.Field("overridesBuiltin") == true {
			if st.overrides == nil {
				st.overrides = map[string]bool{}
			}
			kind, _ := item.String("kind")
			st.overrides[kind] = true
		}
	}
	var healthy []*cp.Registration
	for i := 0; ; i++ {
		s.mu.Lock()
		if i >= len(s.registrations) {
			s.mu.Unlock()
			break
		}
		value := s.registrations[i]
		s.mu.Unlock()
		raw, err := host.SnapshotRegistration(context.Background(), value)
		if err != nil {
			return plugins.SessionResult{}, nil, err
		}
		reg, err := st.stageSingleRegistration(raw)
		if err != nil {
			return plugins.SessionResult{}, nil, err
		}
		if reg != nil {
			healthy = append(healthy, reg)
		}
	}
	for _, kind := range st.declared {
		if !st.seen[kind] {
			st.report(setupThrow, fmt.Sprintf("Plugin \"%s\" declared upstream \"%s\" in manifest.json but did not register it during setup().", s.id, kind), kind)
		}
	}
	return plugins.SessionResult{HasDeclaredContributions: len(st.declared) > 0, HasActiveContributions: len(healthy) > 0, HasErrors: st.diagnostics.Len() > 0, Diagnostics: st.diagnostics}, healthy, nil
}
