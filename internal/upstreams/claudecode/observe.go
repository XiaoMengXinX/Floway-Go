package claudecode

import (
	"context"
	"strings"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode/shared"
	c "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const (
	orgDisabledSentinel = "organization has been disabled"
	orgBannedSentinel   = "oauth authentication is currently not allowed"
)

type Sentinel struct{ Reason, Message string }

func DetectTerminalSentinel(status int, body string) *Sentinel {
	if status != 400 && status != 403 {
		return nil
	}
	raw, err := zodx.ParseJSON(body)
	if err != nil {
		LogWarn("claude_code_unparseable_error_body", j.NewObject(j.M("status", j.Int(int64(status))), j.M("body_snippet", snippet(body))))
		return nil
	}
	root, _ := raw.(*j.Object)
	problem := object(root, "error")
	message := text(problem, "message")
	lower := cases.Lower(language.Und).String(message)
	if status == 400 && problem.Field("type") == "invalid_request_error" && strings.Contains(lower, orgDisabledSentinel) {
		return &Sentinel{"org_disabled_400_sentinel", "Organization disabled by Anthropic — re-import will not recover; contact support: " + message}
	}
	if status == 403 && problem.Field("type") == "permission_error" && strings.Contains(lower, orgBannedSentinel) {
		return &Sentinel{"org_banned_403_sentinel", "Organization banned from OAuth by Anthropic — re-import will not recover; contact support: " + message}
	}
	return nil
}

func extractErrorBodyText(e *c.OperationError) string {
	if e.Kind == c.FailureProtocol {
		return common.JSONText(e.Protocol)
	}
	if e.Body.Kind == common.BodyJSON {
		return common.JSONText(e.Body.Value)
	}
	return c.FormatBodySnippet(e.Body, c.SnippetChars)
}

func persistTerminalAccountState(ctx context.Context, repo *c.RuntimeRepo, id string, status int, sentinel *Sentinel) error {
	var previous *j.Object
	at := iso(time.Now())
	err := saveAccount(ctx, repo, id, func(a *j.Object) *j.Object {
		previous = a
		if a.Field("state") != "active" {
			return a
		}
		return failedAccount(a, sentinel.Message, at)
	})
	if err == nil && previous.Field("state") == "active" {
		logStateFlip(id, previous, sentinel.Reason, j.M("upstream_status", j.Int(int64(status))), sentinel.Message)
	}
	return err
}

var observeSentinelDef = p.StepDef{
	Name: messagesName + ":observe-terminal-sentinel", Request: p.Edge{Needs: p.Spec{c.Upstream.Required()}}, Response: p.Edge{Needs: p.Spec{c.Response.Required()}},
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		res, err := scope.Next(req).Wait()
		if err != nil {
			return p.Record{}, err
		}
		e := c.OperationErrorOf(c.Response.Get(res))
		if e == nil || e.Kind != c.FailureProtocol && e.Kind != c.FailureRaw {
			return res, nil
		}
		status := e.Head.Status
		if status != 400 && status != 403 {
			return res, nil
		}
		sentinel := DetectTerminalSentinel(status, extractErrorBodyText(e))
		if sentinel == nil {
			return res, nil
		}
		id := c.Upstream.Get(req).ID
		repo := c.ServicesOf(scope).Repo
		LogWarn("claude_code_terminal_sentinel_detected", j.NewObject(j.M("upstream_id", id), j.M("upstream_status", j.Int(int64(status))), j.M("reason", sentinel.Reason)))
		return res, scope.Detach(func(ctx context.Context, _ any, log *p.Logger) error {
			if err := persistTerminalAccountState(ctx, repo, id, status, sentinel); err != nil {
				log.Warn("Claude Code terminal sentinel state flip failed", p.F("upstreamId", id), p.F("upstreamStatus", status), p.F("reason", sentinel.Reason), p.F("error", err.Error()))
			}
			return nil
		})
	},
}

func persistQuotaSnapshot(ctx context.Context, repo *c.RuntimeRepo, id, model string, snapshot *j.Object, log *p.Logger) error {
	fetched := float64(time.Now().UnixMilli())
	var previous, uuid any
	err := saveAccount(ctx, repo, id, func(a *j.Object) *j.Object {
		previous, _ = object(object(a, "quotaSnapshot"), "data").Get("status")
		uuid = a.Field("accountUuid")
		next := a.ShallowCopy()
		next.Set("quotaSnapshot", j.NewObject(j.M("fetchedAt", j.Float(fetched)), j.M("modelId", model), j.M("data", snapshot)))
		return next
	})
	if err != nil {
		return err
	}
	metrics, err := shared.QuotaMetrics(snapshot)
	if err != nil {
		return err
	}
	if err := c.RecordUpstreamMetrics(ctx, repo, id, metrics, fetched); err != nil {
		return err
	}
	if next := snapshot.Field("status"); previous != next {
		log.Info("claude_code_quota_state_transition", p.F("upstream_id", id), p.F("account_uuid", uuid), p.F("from_status", previous), p.F("to_status", next),
			p.F("reset_at_iso", snapshot.Field("reset")), p.F("representative_claim", snapshot.Field("representativeClaim")), p.F("model", model))
	}
	return nil
}

var captureQuotaDef = p.StepDef{
	Name: Kind + ":capture-quota", Request: p.Edge{Needs: p.Spec{c.Upstream.Required(), c.RequestModel.Required()}}, Response: p.Edge{Needs: p.Spec{c.OutboundHTTPFramed.Required()}},
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		res, err := scope.Next(req).Wait()
		if err != nil {
			return p.Record{}, err
		}
		framed := c.OutboundHTTPFramed.Get(res)
		head := framed.Value.Head
		if !framed.OK() || framed.Value.Failure != nil || head.Status != 429 && (head.Status < 200 || head.Status >= 300) {
			return res, nil
		}
		snapshot, err := shared.ParseQuotaHeaders(head.Headers)
		if err != nil {
			return p.Record{}, err
		}
		if object(snapshot, "raw").Len() == 0 {
			return res, nil
		}
		id := c.Upstream.Get(req).ID
		model := text(c.RequestModel.Get(req), "upstreamModelId")
		repo := c.ServicesOf(scope).Repo
		return res, scope.Detach(func(ctx context.Context, _ any, log *p.Logger) error {
			if err := persistQuotaSnapshot(ctx, repo, id, model, snapshot, log); err != nil {
				log.Warn("Claude Code quota snapshot persistence failed", p.F("upstreamId", id), p.F("model", model), p.F("error", err.Error()))
			}
			return nil
		})
	},
}
