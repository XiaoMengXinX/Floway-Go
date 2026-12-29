package common

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const runFailoverStageName = "gateway:run-failover"

var retrySeconds = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?$`)

var retryClock = regexp.MustCompile(`[0-9]{2}:[0-9]{2}:[0-9]{2}`)

// Parse a valid midnight, then normalize overflowing fields before checking the weekday.
func retryDate(value string) (time.Time, bool) {
	start := len("Mon Jan ")
	if comma := strings.Index(value, ", "); comma >= 0 {
		start = comma + 2
	}
	if len(value) < start+2 {
		return time.Time{}, false
	}
	dayText := value[start : start+2]
	day, err := strconv.Atoi(strings.TrimPrefix(dayText, " "))
	if err != nil || strings.ContainsAny(dayText, "+-") {
		return time.Time{}, false
	}
	clock := retryClock.FindStringIndex(value)
	if clock == nil || clock[0] < start+2 {
		return time.Time{}, false
	}
	hms := value[clock[0]:clock[1]]
	h, _ := strconv.Atoi(hms[:2])
	m, _ := strconv.Atoi(hms[3:5])
	s, _ := strconv.Atoi(hms[6:])
	date, err := http.ParseTime(value[:start] + "01" + value[start+2:clock[0]] + "00:00:00" + value[clock[1]:])
	if err != nil {
		return time.Time{}, false
	}
	year := date.Year()
	if value[start+2] == '-' {
		limit := time.Now().UTC().Year() + 50
		year = limit/100*100 + year%100
		if year > limit {
			year -= 100
		}
	}
	date = time.Date(year, date.Month(), day, h, m, s, 0, time.UTC)
	return date, strings.HasPrefix(value, date.Format("Mon"))
}

func retryTimeForHead(head *core.ResponseHead) (*float64, error) {
	raw, ok, err := head.Headers.Get("retry-after")
	if err != nil || !ok {
		return nil, err
	}
	value := jsonx.Trim(raw)
	if value == "" {
		return nil, nil
	}
	now := float64(time.Now().UnixMilli())
	if retrySeconds.MatchString(value) {
		seconds, _ := strconv.ParseFloat(value, 64)
		at := now + seconds*1000
		if math.IsInf(at, 1) {
			return nil, nil
		}
		return &at, nil
	}
	date, ok := retryDate(value)
	if !ok {
		return nil, nil
	}
	at := max(now, float64(date.UnixMilli()))
	return &at, nil
}

var RunFailoverStage = pipeline.MustStep(pipeline.StepDef{
	Name: runFailoverStageName,
	Request: pipeline.Edge{
		Needs: pipeline.Spec{Candidates.Required()}, Consumes: pipeline.Keys{Candidates},
		Provides: pipeline.Spec{Candidate.Required(), core.Upstream.Required(), core.RequestModel.Required()},
	},
	Response:     pipeline.Edge{Needs: GatewayCoreResponse},
	ShortCircuit: GatewayCoreResponse,
	Execute:      runFailover,
})

func runFailover(ctx context.Context, req pipeline.Record, scope *pipeline.StepScope) (response pipeline.Record, resultErr error) {
	d := pipeline.ServicesOf[*GatewayServices](scope).Dump
	rest := req.Without(Candidates)
	var selected *pipeline.Call
	var earliest *float64
	var upstreamErrorID *string
	cancelSelected := func() error {
		if selected == nil {
			return nil
		}
		call := selected
		selected = nil
		return scope.Cancel(call)
	}
	defer func() {
		if err := cancelSelected(); err != nil {
			resultErr = err
		}
	}()
	for _, candidate := range Candidates.Get(req) {
		if ctx.Err() != nil {
			if err := cancelSelected(); err != nil {
				return pipeline.Record{}, err
			}
			return pipeline.NewRecord(core.Response.Of(core.AbortedErrorResult(ctx, nil))), nil
		}
		if d != nil {
			d.BeginFailoverAttempt()
		}
		call := scope.Next(rest.With(Candidate.Of(candidate), core.Upstream.Of(candidate.Upstream), core.RequestModel.Of(candidate.Model)))
		res, err := call.Wait()
		if err != nil {
			return pipeline.Record{}, err
		}
		var attemptID *string
		if d != nil {
			attemptID = d.ConsumeFailoverAttemptUpstreamError()
		}
		result := core.Response.Get(res)
		if result.OK() {
			if err := cancelSelected(); err != nil {
				return pipeline.Record{}, err
			}
			if d != nil {
				d.SetUpstream(candidate.Upstream.ID)
			}
			return res, nil
		}
		failure := core.OperationErrorOf(result)
		if failure.Kind == core.FailureAborted || ctx.Err() != nil {
			if err := cancelSelected(); err != nil {
				return pipeline.Record{}, err
			}
			if err := scope.Cancel(call); err != nil {
				return pipeline.Record{}, err
			}
			if failure.Kind != core.FailureAborted {
				result = core.AbortedErrorResult(ctx, nil)
			}
			return pipeline.NewRecord(core.Response.Of(result)), nil
		}
		var retry *float64
		if failure.Kind == core.FailureTransport {
			if h := failure.Head; h != nil && h.Status >= 200 && h.Status < 300 {
				if err := scope.Cancel(call); err != nil {
					return pipeline.Record{}, err
				}
				return pipeline.Record{}, failure.Cause
			}
		} else {
			retry, err = retryTimeForHead(failure.Head)
			if err != nil {
				return pipeline.Record{}, err
			}
		}
		// A dated failure outranks any undated one. Ties keep the first date.
		if earliest != nil && (retry == nil || *retry >= *earliest) {
			if err := scope.Cancel(call); err != nil {
				return pipeline.Record{}, err
			}
			continue
		}
		if err := cancelSelected(); err != nil {
			return pipeline.Record{}, err
		}
		selected, earliest, upstreamErrorID = call, retry, attemptID
	}
	if selected == nil {
		return pipeline.Record{}, fmt.Errorf("Invariant broken: failover stage %q exhausted candidates with neither success nor failure", runFailoverStageName)
	}
	winner := selected
	selected = nil
	res, _ := winner.Wait()
	failure := core.OperationErrorOf(core.Response.Get(res))
	if failure.Kind == core.FailureTransport {
		if err := scope.Cancel(winner); err != nil {
			return pipeline.Record{}, err
		}
		return pipeline.Record{}, failure.Cause
	}
	if d != nil {
		if upstreamErrorID != nil {
			d.Error("upstream", *upstreamErrorID)
		} else {
			d.Error("gateway")
		}
	}
	return res, nil
}
