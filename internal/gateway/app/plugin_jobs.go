package app

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

type ScheduledJobsDriver struct {
	contributionDefaults
	mu     sync.RWMutex
	active map[string]map[string]*host.Function
}

func NewScheduledJobsDriver() *ScheduledJobsDriver {
	return &ScheduledJobsDriver{active: make(map[string]map[string]*host.Function)}
}

func (*ScheduledJobsDriver) Type() string { return "scheduledJobs" }

func declaredJobIDs(manifest *jsonx.Object) []string {
	contributions, _ := manifest.Object("contributions")
	jobs, _ := contributions.Array("scheduledJobs")
	ids := make([]string, jobs.Len())
	for i, v := range jobs.All() {
		ids[i], _ = v.(*jsonx.Object).String("id")
	}
	return ids
}

func (*ScheduledJobsDriver) ResolveMatchingPluginIDs(_ context.Context, entries []plugins.ManifestEntry, _ plugins.Repository, requirements plugins.Requirements) ([]string, error) {
	ids := []string{}
	needed := requirements["scheduledJobs"]
	if len(needed) == 0 {
		return ids, nil
	}
	for _, entry := range entries {
		for _, job := range declaredJobIDs(entry.Manifest) {
			if slices.Contains(needed, job) {
				ids = append(ids, entry.ID)
				break
			}
		}
	}
	return ids, nil
}

func (d *ScheduledJobsDriver) CreateSetupSession(id string, manifest *jsonx.Object) (plugins.ContributionSetupSession, error) {
	return &jobSession{driver: d, id: id, declared: declaredJobIDs(manifest)}, nil
}

func (d *ScheduledJobsDriver) Deactivate(id string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.active[id]
	delete(d.active, id)
	return ok, nil
}

func (d *ScheduledJobsDriver) lookupJob(id, job string) *host.Function {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.active[id][job]
}

func (d *ScheduledJobsDriver) RunJob(signal context.Context, id, job string, location *string, db plugins.Repository, files plugins.FileStore) error {
	handler := d.lookupJob(id, job)
	if handler == nil {
		return fmt.Errorf(`Scheduled job "%s" for plugin "%s" is not registered on the active server runtime`, job, id)
	}
	return host.RunScheduledJob(signal, handler, id, location, db, files)
}

func (*ScheduledJobsDriver) OnUpdate(ctx context.Context, id string, manifest *jsonx.Object, db plugins.Repository) error {
	return db.Native.PluginScheduledJobs.DeleteStaleJobs(ctx, id, declaredJobIDs(manifest))
}

func (*ScheduledJobsDriver) OnUninstall(ctx context.Context, id string, db plugins.Repository) error {
	return db.Native.PluginScheduledJobs.DeleteAllForPlugin(ctx, id)
}

type jobSession struct {
	driver        *ScheduledJobsDriver
	id            string
	declared      []string
	mu            sync.Mutex
	registrations [][]any
}

func (s *jobSession) AttachContext(setup *jsonx.Object) error {
	setup.Set("registerScheduledJob", host.SetupCallback(sessionCallback(s, func(s *jobSession, args []any) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.registrations = append(s.registrations, args)
	})))
	return nil
}

func (s *jobSession) Preflight() (plugins.SessionResult, error) { return s.stage(false), nil }
func (s *jobSession) Activate() (plugins.SessionResult, error)  { return s.stage(true), nil }

func (s *jobSession) stage(apply bool) plugins.SessionResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	diagnostics := jsonx.NewArray()
	report := func(message, detail string) {
		diagnostics.Append(jsonx.NewObject(jsonx.M("side", "server"), jsonx.M("severity", "error"), jsonx.M("code", setupThrow), jsonx.M("message", `Plugin "`+s.id+`" `+message), jsonx.M("detail", detail)))
	}
	seen := map[string]bool{}
	jobs := map[string]*host.Function{}
	for _, args := range s.registrations {
		var raw any = jsonx.Undefined
		if len(args) > 0 {
			raw = args[0]
		}
		id, _ := raw.(string)
		switch {
		case id == "":
			report("registered a scheduled job with an invalid id.", common.StringOf(raw))
		case !slices.Contains(s.declared, id):
			report(fmt.Sprintf(`registered scheduled job "%s" which is not declared in manifest.json contributions.scheduledJobs.`, id), id)
		case seen[id]:
			report(fmt.Sprintf(`registered duplicate scheduled job "%s".`, id), id)
		default:
			seen[id] = true
			var handler *host.Function
			if len(args) > 1 {
				handler, _ = args[1].(*host.Function)
			}
			if handler == nil {
				report(fmt.Sprintf(`registered scheduled job "%s" with a non-function handler.`, id), id)
				continue
			}
			jobs[id] = handler
		}
	}
	for _, id := range s.declared {
		if !seen[id] {
			report(fmt.Sprintf(`declared scheduled job "%s" in manifest.json but did not register it during setup().`, id), id)
		}
	}
	result := plugins.SessionResult{HasDeclaredContributions: len(s.declared) > 0, HasActiveContributions: len(jobs) > 0, HasErrors: diagnostics.Len() > 0, Diagnostics: diagnostics}
	if apply {
		d := s.driver
		d.mu.Lock()
		defer d.mu.Unlock()
		result.OverlayChanged = len(jobs) > 0 || len(d.active[s.id]) > 0
		if len(jobs) > 0 {
			d.active[s.id] = jobs
		} else {
			delete(d.active, s.id)
		}
	}
	return result
}
