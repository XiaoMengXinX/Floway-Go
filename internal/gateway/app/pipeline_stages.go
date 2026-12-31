package app

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/hosts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

type PipelineStagesDriver struct {
	contributionDefaults
	plane *dataplane.DataPlane
}

func NewPipelineStagesDriver(plane *dataplane.DataPlane) *PipelineStagesDriver {
	return &PipelineStagesDriver{plane: plane}
}

func (*PipelineStagesDriver) Type() string { return "pipelineStages" }

func declaredStages(manifest *jsonx.Object) []dataplane.PluginStage {
	contributions, _ := manifest.Object("contributions")
	entries, _ := contributions.Array("pipelineStages")
	stages := make([]dataplane.PluginStage, entries.Len())
	for i, raw := range entries.All() {
		entry := raw.(*jsonx.Object)
		stage := &stages[i]
		stage.ID, _ = entry.String("id")
		stage.Anchor, _ = entry.String("anchor")
		stage.Order, _ = jsonx.ReadSafeInteger(entry.Field("order"))
		routes, _ := entry.Array("routes")
		for _, route := range routes.All() {
			stage.Routes = append(stage.Routes, route.(string))
		}
	}
	return stages
}

func (*PipelineStagesDriver) ResolveMatchingPluginIDs(_ context.Context, entries []plugins.ManifestEntry, _ plugins.Repository, requirements plugins.Requirements) ([]string, error) {
	ids := []string{}
	needed := requirements["pipelineStages"]
	if requirements != nil && len(needed) == 0 {
		return ids, nil
	}
	for _, entry := range entries {
		for _, stage := range declaredStages(entry.Manifest) {
			if requirements == nil || slices.ContainsFunc(needed, stage.Matches) {
				ids = append(ids, entry.ID)
				break
			}
		}
	}
	return ids, nil
}

func pipelineStagesLease(manager *plugins.PluginManager) hosts.WithPipelineStages {
	return func(ctx context.Context, key string, b *gwruntime.Bindings, run func() error) error {
		_, err := manager.WithPluginLease(ctx, plugins.Requirements{"pipelineStages": {key}}, func() (plugins.Repository, plugins.FileStore) { return plugins.FromRepo(b.Repo), b.FileStore }, func() (any, error) { return nil, run() })
		return err
	}
}

func (d *PipelineStagesDriver) CreateSetupSession(id string, manifest *jsonx.Object) (plugins.ContributionSetupSession, error) {
	return &pipelineStagesSession{plane: d.plane, id: id, declared: declaredStages(manifest)}, nil
}
func (d *PipelineStagesDriver) Deactivate(id string) (bool, error) {
	return d.plane.ClearPluginStages(id), nil
}
func (d *PipelineStagesDriver) CommitChanges() error {
	return d.plane.CommitPluginStages()
}

type pipelineStagesSession struct {
	plane         *dataplane.DataPlane
	id            string
	declared      []dataplane.PluginStage
	mu            sync.Mutex
	registrations [][]any
}

func (s *pipelineStagesSession) AttachContext(setup *jsonx.Object) error {
	setup.Set("registerPipelineStage", host.SetupCallback(sessionCallback(s, func(s *pipelineStagesSession, args []any) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.registrations = append(s.registrations, args)
	})))
	return nil
}

func (s *pipelineStagesSession) Preflight() (plugins.SessionResult, error) {
	return s.stage(false), nil
}
func (s *pipelineStagesSession) Activate() (plugins.SessionResult, error) { return s.stage(true), nil }

func (s *pipelineStagesSession) stage(apply bool) plugins.SessionResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	diagnostics := jsonx.NewArray()
	report := func(code, message, detail string) {
		diag := jsonx.NewObject(jsonx.M("side", "server"), jsonx.M("severity", "error"), jsonx.M("code", code), jsonx.M("message", `Plugin "`+s.id+`" `+message))
		if detail != "" {
			diag.Set("detail", detail)
		}
		diagnostics.Append(diag)
	}
	seen := map[string]bool{}
	var stages []dataplane.PluginStage
	for _, args := range s.registrations {
		var id string
		if len(args) > 0 {
			id, _ = args[0].(string)
		}
		i := slices.IndexFunc(s.declared, func(stage dataplane.PluginStage) bool { return stage.ID == id })
		switch {
		case id == "":
			report(setupThrow, "registered a pipeline stage with an invalid id.", "")
		case i < 0:
			report(setupThrow, fmt.Sprintf(`registered pipeline stage "%s" which is not declared in manifest.json contributions.pipelineStages.`, id), id)
		case seen[id]:
			report(setupThrow, fmt.Sprintf(`registered duplicate pipeline stage "%s".`, id), id)
		default:
			seen[id] = true
			stage := s.declared[i]
			if len(args) > 1 {
				stage.Step, _ = args[1].(pipeline.Stage)
			}
			stages = append(stages, stage)
		}
	}
	for _, stage := range s.declared {
		if !seen[stage.ID] {
			report(setupThrow, fmt.Sprintf(`declared pipeline stage "%s" in manifest.json but did not register it during setup().`, stage.ID), stage.ID)
		}
	}
	changed, failures := s.plane.PreparePluginStages(s.id, stages, apply)
	for _, failure := range failures {
		detail := errorMessage(failure.Err)
		report(activationFailed, fmt.Sprintf(`pipeline stages failed compilation on route "%s": %s`, failure.Route, detail), detail)
	}
	return plugins.SessionResult{HasDeclaredContributions: len(s.declared) > 0, HasActiveContributions: len(stages) > 0 && len(failures) == 0, HasErrors: diagnostics.Len() > 0, Diagnostics: diagnostics, OverlayChanged: changed}
}
