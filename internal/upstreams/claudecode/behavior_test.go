package claudecode_test

import (
	"context"
	"errors"
	"iter"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	cc "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestRefreshTimeoutCancelsFetcher(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &mock{stored: &s.UpstreamRecord{State: sampleState()}, log: j.NewArray()}
		timeout := 90 * time.Millisecond
		stopped := make(chan error, 1)
		start := time.Now()
		_, err := cc.AcquireAccessTokenLease(t.Context(), cc.TokenRequest{
			UpstreamID: "timeout", Repo: m.repo(), Timeout: &timeout,
			Fetcher: func(ctx context.Context, _ string, _ httpx.FetchInit) (*httpx.Response, error) {
				<-ctx.Done()
				stopped <- context.Cause(ctx)
				return nil, context.Cause(ctx)
			},
		})
		var failure *core.OAuthRefreshTimeoutError
		if !errors.As(err, &failure) || failure.TimeoutMs != 90 || time.Since(start) != timeout {
			t.Fatalf("timeout: %v after %s", err, time.Since(start))
		}
		if cause := <-stopped; cause != err || m.saves != 0 {
			t.Fatalf("cause=%v, writes=%d", cause, m.saves)
		}
	})
}

func TestDecoderStopsAtTerminalFrame(t *testing.T) {
	defer cc.CaptureLogs(func(level string, args ...any) { t.Errorf("unexpected %s: %v", level, args) })()
	frames := func(yield func(common.SSEFrame, error) bool) {
		if !yield(common.NewSSEFrame(`{"type":"message_start"}`), nil) {
			t.Fatal("stopped before terminal event")
		}
		if yield(common.NewSSEFrame(`{"type":"message_stop"}`), nil) {
			t.Fatal("requested another frame after terminal event")
		}
	}
	decode := cc.DecodeMessagesStream(core.DecodeRequest{Model: j.NewObject(j.M("upstreamModelId", "m"))}, core.ResponseHead{})
	next, stop := iter.Pull2(decode(t.Context(), frames))
	defer stop()
	for _, kind := range []string{"message_start", "message_stop"} {
		item, err, ok := next()
		if !ok || err != nil || item.Field("type") != kind {
			t.Fatalf("expected %s, got %v (%v)", kind, item, err)
		}
	}
	if _, _, ok := next(); ok {
		t.Fatal("unexpected additional event")
	}
}

func TestRequestPreservesClientFields(t *testing.T) {
	payload := j.NewObject(
		j.M("system", "You are Claude Code, Anthropic's official CLI for Claude."),
		j.M("metadata", j.NewObject(j.M("user_id", `{"device_id":"device","session_id":"session"}`))),
	)
	headers := p.Headers{
		p.Plain("User-Agent", "claude-cli/2.1.333 (external, cli)"),
		p.Plain("x-app", "cli"),
		p.Plain("anthropic-version", "2023-06-01"),
		p.Plain("anthropic-beta", "claude-code-20250219"),
	}
	got, err := cc.ShapeRequest(context.Background(), core.ClaudeCodeProfileInput{Model: j.NewObject(j.M("upstreamModelId", "claude-sonnet-4-5")), Payload: payload, Headers: headers})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Shaped || got.Payload != payload || len(got.Headers) != len(headers) || got.Headers[0] != headers[0] || got.Headers[1] != headers[1] || got.Headers[2] != headers[2] {
		t.Fatal("client request changed unexpectedly")
	}
	if beta, _, _ := got.Headers.Get("anthropic-beta"); beta != "claude-code-20250219" {
		t.Fatalf("anthropic-beta = %q", beta)
	}
}

func TestQuotaTrimsBeforeMerging(t *testing.T) {
	const key = "anthropic-ratelimit-unified-status"
	snapshot, err := shared.ParseQuotaHeaders(p.Headers{p.Plain(key, " a "), p.Plain(key, "\tb\t")})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Field("status") != "a, b" {
		t.Fatalf("status = %q", snapshot.Field("status"))
	}
}

func TestSentinelUnicodeAndRawMetrics(t *testing.T) {
	if got := cc.DetectTerminalSentinel(400, `{"error":{"type":"invalid_request_error","message":"ORGANİZATION HAS BEEN DISABLED"}}`); got != nil {
		t.Fatal(got)
	}
	raw, err := j.RawNumber("9007199254740993")
	if err != nil {
		t.Fatal(err)
	}
	if got := shared.ProbeMetrics(j.NewObject(j.M("x", j.NewObject(j.M("utilization", raw))))); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestDecoderReportsEarlyExit(t *testing.T) {
	var warnings []string
	defer cc.CaptureLogs(func(level string, args ...any) {
		if level == "warn" {
			warnings = append(warnings, args[0].(string))
		}
	})()
	frames := func(yield func(common.SSEFrame, error) bool) {
		yield(common.NewSSEFrame(`{"type":"message_start"}`), nil)
	}
	decode := cc.DecodeMessagesStream(core.DecodeRequest{Model: j.NewObject(j.M("upstreamModelId", "m"))}, core.ResponseHead{})
	for item, err := range decode(t.Context(), frames) {
		if err != nil || item.Field("type") != "message_start" {
			t.Fatal(item, err)
		}
		break
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "claude_code_messages_stream_incomplete") || !strings.Contains(warnings[0], "raw_sse_frames=1 terminal_event=null error=null last_sse_frames=") || !strings.Contains(warnings[0], "message_start") {
		t.Fatal(warnings)
	}
}
