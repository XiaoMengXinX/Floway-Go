package kimicode

import (
	"context"
	"sync"
	"time"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	c "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/kimicode/shared"
)

var armProbesDef = p.StepDef{
	Name:     Kind + ":arm-probes",
	Request:  p.Edge{Needs: p.Spec{c.Upstream.Required()}},
	Response: p.Edge{Needs: p.Spec{c.OutboundHTTPFramed.Required()}},
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		u := c.Upstream.Get(req)
		config, err := ConfigFromSnapshot(u)
		if err != nil {
			return p.Record{}, err
		}
		res, err := scope.Next(req).Wait()
		if err != nil {
			return p.Record{}, err
		}
		framed := c.OutboundHTTPFramed.Get(res)
		if framed.OK() && framed.Value.Failure == nil {
			status := framed.Value.Head.Status
			force := status == 403 || status == 429
			if force || status >= 200 && status < 300 {
				err = DetachProbes(u, config, &scope.StageScope, force)
			}
		}
		return res, err
	},
}

var ArmProbesStage = p.MustStep(armProbesDef)

func DetachProbes(u *s.UpstreamSnapshot, config *j.Object, scope *p.StageScope, forceUsage bool) error {
	if u.ID == "" {
		return nil
	}
	services := c.ServicesOf(scope)
	return scope.Detach(func(ctx context.Context, _ any, log *p.Logger) error {
		repo := services.Repo
		row, err := repo.Upstreams.GetByID(ctx, u.ID)
		if err != nil || row == nil || row.Version != u.Version {
			return err
		}
		same, err := sameConfig(row, config)
		if err != nil || !same {
			return err
		}
		state, err := shared.ReadUpstreamState(row.State)
		if err != nil {
			return err
		}
		f := services.Fetcher(u)
		now := float64(time.Now().UnixMilli())
		var wg sync.WaitGroup
		if forceUsage || IsUsageProbeDue(state, now) {
			wg.Go(func() {
				if _, err := RefreshUsageProbe(ctx, u.ID, config, f, repo, &u.Version); err != nil {
					log.Warn("Failed to refresh Kimi Code usage for "+u.ID, p.F("error", err))
				}
			})
		}
		if IsAccountProbeDue(state, now) {
			wg.Go(func() {
				if _, err := RefreshAccountProbe(ctx, u.ID, config, f, repo, &u.Version); err != nil {
					log.Warn("Failed to refresh Kimi Code account for "+u.ID, p.F("error", err))
				}
			})
		}
		wg.Wait()
		return nil
	})
}
