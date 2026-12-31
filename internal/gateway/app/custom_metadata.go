package app

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom"
)

type customMetadataDriver struct{ contributionDefaults }

const metadataContribution = "customModelMetadata"

func (*customMetadataDriver) Type() string { return metadataContribution }

func declaresMetadata(manifest *jsonx.Object) bool {
	c, _ := manifest.Object("contributions")
	return c.Has(metadataContribution)
}

func (*customMetadataDriver) InspectUsage(ctx context.Context, entries []plugins.ManifestEntry, db plugins.Repository) (map[string]*jsonx.Array, error) {
	refs := make(map[string]*jsonx.Array)
	for _, entry := range entries {
		if declaresMetadata(entry.Manifest) {
			refs[entry.ID] = jsonx.NewArray()
		}
	}
	if len(refs) == 0 {
		return refs, nil
	}
	rows, err := db.Native.Upstreams.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.Kind != "custom" {
			continue
		}
		config, err := custom.ParseUpstreamConfig(row.Config)
		if err != nil {
			return nil, err
		}
		ids, _ := config.Array("metadataProviders")
		for _, value := range ids.All() {
			id := value.(string)
			if list := refs[id]; list != nil {
				list.Append(jsonx.NewObject(jsonx.M("contributionType", metadataContribution), jsonx.M("contributionId", id), jsonx.M("resourceId", row.ID), jsonx.M("resourceName", row.Name)))
			}
		}
	}
	return refs, nil
}

func (*customMetadataDriver) ValidateUpdate(manifest *jsonx.Object, usage *jsonx.Array) (plugins.UpdateValidationResult, error) {
	if !declaresMetadata(manifest) {
		used := jsonx.NewArray()
		for _, v := range usage.All() {
			if v.(*jsonx.Object).Field("contributionType") == metadataContribution {
				used.Append(v)
			}
		}
		if used.Len() > 0 {
			return plugins.UpdateValidationResult{Error: "Cannot update plugin: custom model metadata contribution is still in use.", InUse: used}, nil
		}
	}
	return plugins.UpdateValidationResult{OK: true}, nil
}

func (d *customMetadataDriver) ResolveMatchingPluginIDs(ctx context.Context, entries []plugins.ManifestEntry, db plugins.Repository, requirements plugins.Requirements) ([]string, error) {
	needed := requirements[metadataContribution]
	if requirements == nil && slices.ContainsFunc(entries, func(e plugins.ManifestEntry) bool { return declaresMetadata(e.Manifest) }) {
		rows, err := db.Native.Upstreams.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.Kind != "custom" {
				continue
			}
			config, err := custom.ParseUpstreamConfig(row.Config)
			if err != nil {
				return nil, err
			}
			fetch, _ := config.Object("modelsFetch")
			if fetch.Field("enabled") == false {
				continue
			}
			providers, _ := config.Array("metadataProviders")
			for _, id := range providers.All() {
				needed = append(needed, id.(string))
			}
		}
	}
	var ids []string
	for _, entry := range entries {
		if declaresMetadata(entry.Manifest) && slices.Contains(needed, entry.ID) {
			ids = append(ids, entry.ID)
		}
	}
	return ids, nil
}

func (*customMetadataDriver) CreateSetupSession(id string, manifest *jsonx.Object) (plugins.ContributionSetupSession, error) {
	return &customMetadataSession{id: id, declared: declaresMetadata(manifest)}, nil
}

func (*customMetadataDriver) Deactivate(id string) (bool, error) {
	return custom.SetMetadataProvider(id, nil)
}

type customMetadataSession struct {
	id       string
	declared bool
	mu       sync.Mutex
	attached bool
	calls    int
	enrich   *custom.MetadataRegistration
}

func (s *customMetadataSession) AttachContext(setup *jsonx.Object) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attached = true
	setup.Set("registerCustomModelMetadata", host.SetupCallback(sessionCallback(s, func(s *customMetadataSession, args []any) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.calls++
		if !s.declared || s.calls != 1 || len(args) == 0 {
			return
		}
		if entry, ok := args[0].(*host.Reference); ok {
			s.enrich = host.CustomMetadataRegistration(entry)
		}
	})))
	return nil
}

func (s *customMetadataSession) Preflight() (plugins.SessionResult, error) {
	return s.stage(false)
}
func (s *customMetadataSession) Activate() (plugins.SessionResult, error) { return s.stage(true) }

func (s *customMetadataSession) stage(activate bool) (plugins.SessionResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if activate && !s.attached {
		return plugins.SessionResult{}, fmt.Errorf(`Plugin "%s" setup session activated without attached storage context.`, s.id)
	}
	diagnostics := jsonx.NewArray()
	report := func(message string) {
		diagnostics.Append(jsonx.NewObject(jsonx.M("side", "server"), jsonx.M("severity", "error"), jsonx.M("code", setupThrow), jsonx.M("message", `Plugin "`+s.id+`" `+message), jsonx.M("detail", s.id)))
	}
	switch {
	case !s.declared && s.calls > 0:
		report("called registerCustomModelMetadata() without declaring contributions.customModelMetadata in manifest.json.")
	case s.declared && s.calls == 0:
		report("declared contributions.customModelMetadata in manifest.json but did not call registerCustomModelMetadata() during setup().")
	case s.declared:
		if s.enrich == nil {
			report(`registered an invalid custom model metadata enricher: Custom model metadata enricher for plugin "` + s.id + `" must be a function.`)
		}
		for i := 1; i < s.calls; i++ {
			report("called registerCustomModelMetadata() more than once during setup().")
		}
	}
	result := plugins.SessionResult{HasDeclaredContributions: s.declared, HasActiveContributions: s.enrich != nil, HasErrors: diagnostics.Len() > 0, Diagnostics: diagnostics}
	if activate {
		var err error
		result.OverlayChanged, err = s.enrich.Register(s.id)
		return result, err
	}
	return result, nil
}
