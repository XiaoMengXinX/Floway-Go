package ollama

import (
	"context"
	"sync"
	"time"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	c "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func armProbesDefFor[T any](response p.Key[T], shouldArm func(T) bool) p.StepDef {
	return p.StepDef{
		Name:     Kind + ":arm-probes",
		Request:  p.Edge{Needs: p.Spec{c.Upstream.Required()}},
		Response: p.Edge{Needs: p.Spec{response.Required()}},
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
			if shouldArm(response.Get(res)) {
				err = armProbes(u, config, &scope.StageScope)
			}
			return res, err
		},
	}
}

var armProbesDef = armProbesDefFor(c.OutboundHTTPFramed, shouldArmProbes)
var ArmProbesStage = p.MustStep(armProbesDef)

var armSpeechProbesStage = p.MustStep(armProbesDefFor(c.Response, func(result c.OperationResult) bool {
	if result.OK() {
		return true
	}
	e := c.OperationErrorOf(result)
	return e.Head != nil && e.Head.Status == 429
}))

func shouldArmProbes(framed p.Result[c.FramedResponse]) bool {
	status := framed.Value.Head.Status
	return framed.OK() && framed.Value.Failure == nil && (status >= 200 && status < 300 || status == 429)
}

func armProbes(u *s.UpstreamSnapshot, config *j.Object, scope *p.StageScope) error {
	if u.ID == "" || !IsUsageEnabled(config) {
		return nil
	}
	services := c.ServicesOf(scope)
	return scope.Detach(func(ctx context.Context, _ any, log *p.Logger) error {
		repo := services.Repo
		row, err := repo.Upstreams.GetByID(ctx, u.ID)
		if err != nil || row == nil || row.Version != u.Version {
			return err
		}
		state, err := ReadUpstreamState(row.State)
		if err != nil {
			return err
		}
		f := services.Fetcher(u)
		now := float64(time.Now().UnixMilli())
		var wg sync.WaitGroup
		if IsUsageProbeDue(state, now) {
			wg.Go(func() {
				if _, err := RefreshUsageProbe(ctx, u.ID, config, f, repo, &u.Version); err != nil {
					log.Warn("Failed to refresh Ollama usage for "+u.ID, p.F("error", err))
				}
			})
		}
		if IsAccountProbeDue(state, now, u) {
			wg.Go(func() {
				if _, err := RefreshAccount(ctx, u.ID, config, f, repo, &u.Version); err != nil {
					log.Warn("Failed to refresh Ollama account for "+u.ID, p.F("error", err))
				}
			})
		}
		wg.Wait()
		return nil
	})
}
