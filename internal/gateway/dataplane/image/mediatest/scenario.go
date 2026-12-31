package mediatest

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common/testbody"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const keyID = "key_pipeline_test"

var Options = testvec.Options{Markers: testvec.Markers{"$err": func(d *testvec.Decoder, o *j.Object) (any, error) {
	value, err := d.Decode(o.Field("$err"))
	return Obj("$err", value), err
}}}

type Routes map[string]common.GatewayHTTPRoute

func Scenario(routes Routes) func(*testvec.Case) {
	return func(c *testvec.Case) {
		synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
			local := *c
			local.TB = t
			run(&local, routes[Text(c.Raw, "route")])
		})
	}
}

func request(o *j.Object, route string) pipeline.Record {
	headers := coretest.Headers(o.Field("headers"))
	if strings.HasPrefix(route, "sub:") {
		payload := o.Field("payload")
		if route == "sub:openaiImagesEdits" {
			payload = edits(payload.(*j.Object))
		}
		id := Text(o, "modelId")
		if id == "" {
			id = "m"
		}
		return pipeline.NewRecord(core.InboundHTTPHeaders.Of(headers), common.ModelID.Of(id), core.Payload.Of(payload))
	}
	if !o.Has("headers") {
		headers = pipeline.Headers{pipeline.Plain("content-type", "application/json")}
	}
	body, _ := o.Object("body")
	return pipeline.NewRecord(common.InboundHTTPURL.Of("https://gateway.example/"), common.InboundHTTPMethod.Of("POST"), core.InboundHTTPHeaders.Of(headers), common.InboundHTTPBody.Of(testbody.RequestBody(body)))
}

func run(c *testvec.Case, route common.GatewayHTTPRoute) {
	time.Sleep(time.Until(time.UnixMilli(1800000000000)))
	e := NewEnvironment(c)
	x := &exchanges{env: e, replies: testvec.Field[*j.Array](c, "exchanges"), dispatches: j.NewArray()}
	pipelines := map[core.ProtocolOp]*pipeline.Pipeline{}
	for _, op := range []core.ProtocolOp{core.OpenAIAudioSpeech, core.OpenAIAudioTranscriptions, core.OpenAIImagesGenerations, core.OpenAIImagesEdits, core.GeminiGenerateContent} {
		pipelines[op] = x.upstream(op)
	}
	previous, err := core.Registry.ReplaceAllBuiltinsForTesting([]*core.Registration{{Kind: "custom", Pipelines: pipelines}, {Kind: "ollama"}})
	if err != nil {
		c.Fatal(err)
	}
	defer core.Registry.ReplaceAllBuiltinsForTesting(previous)
	compiled, err := pipeline.Compile(route.Pipeline)
	if err != nil {
		c.Fatal(err)
	}
	db := &store{upstreams: Array(c.Raw, "upstreams"), usage: j.NewArray(), performance: j.NewArray()}
	s := e.Services
	var closeDB func() error
	s.GatewayRepo, closeDB = db.open()
	defer closeDB()
	settings, _ := c.Raw.Object("settings")
	client := contracts.ResolveClientSettings(&contracts.ClientSettingsOverrides{EarlyStreamResponse: &contracts.EarlyStreamOverride{All: settings.Field("earlyStreamResponse") == true}}, nil, nil)
	s.Auth = &common.GatewayAuth{APIKey: &repo.APIKey{ID: keyID}, User: &repo.User{IsAdmin: true}, ClientSettings: &client}
	if ids, ok := c.Raw.Array("upstreamIds"); ok {
		s.Auth.UpstreamIDs = []string{}
		for _, id := range ids.All() {
			s.Auth.UpstreamIDs = append(s.Auth.UpstreamIDs, id.(string))
		}
	}
	s.StartedAt = time.Now()
	s.RuntimeLocation = "LOCAL"
	s.Fetcher = func(*shared.UpstreamSnapshot) httpx.Fetcher { return x.fetch }
	if c.Raw.Field("dump") != false {
		s.Dump, err = dump.NewDumpAccumulator(c.Context(), keyID, dump.RequestSnapshot{}, nil, time.Now().UnixMilli(), dump.AccumulatorOptions{Store: db, Broker: db, Upstreams: db})
		if err != nil {
			c.Fatal(err)
		}
		s.Capture = s.Dump.HTTPCapture
	}
	logs := j.NewArray()
	host := pipeline.NewHost(e.Context, pipeline.HostOptions{OnLog: func(v pipeline.LogEntry) {
		log := Obj("level", v.Level, "stage", v.Stage, "message", v.Message)
		if v.Error != nil {
			log.Set("error", v.Error)
		}
		x.mu.Lock()
		defer x.mu.Unlock()
		logs.Append(log)
	}, OnBackgroundError: func(err error, source pipeline.BackgroundErrorSource) error {
		c.Errorf("%s: %v", source, err)
		return err
	}})
	routeName := Text(c.Raw, "route")
	req := request(testvec.Field[*j.Object](c, "request"), routeName)
	capture := captureWarnings(c)
	call := host.Run(compiled, req, s)
	record, err := call.Wait()
	got := Obj()
	sub := strings.HasPrefix(routeName, "sub:")
	aborted := e.Context.Err() != nil
	if aborted && !sub {
		got = Obj("status", 499, "headers", j.NewArray(), "body", nil)
	} else {
		if err != nil {
			info := coretest.Value(err).(*j.Object)
			got.Set("thrown", info.Field("$error"))
			if s.Dump != nil {
				if err := s.Dump.Failed(err); err != nil {
					c.Fatal(err)
				}
			}
			if !sub {
				record = route.RenderHostError(common.HostError{Error: err})
			}
		}
		if !sub {
			x.httpResult(c, host, call, got, common.InboundHTTPResponseKey.Get(record))
		} else if err == nil {
			x.subResult(c, host, call, got, record)
		}
	}
	if !x.cancelled {
		if err := host.Cancel(call); err != nil {
			c.Error(err)
		}
	}
	if err := host.Close(); err != nil {
		c.Error(err)
	}
	host.DrainBackground()
	synctest.Wait()
	capture()
	if x.next != x.replies.Len() {
		c.Errorf("used %d/%d exchanges", x.next, x.replies.Len())
	}
	if !aborted && s.Dump != nil {
		if err := s.Dump.WriteCaptured(c.Context(), dump.ResponseSnapshot{Streamed: got.Has("frames")}); err != nil {
			c.Fatal(err)
		}
		got.Set("dump", normalizeStacks(db.dumpValue()))
	}
	got.Set("dispatches", x.dispatches)
	got.Set("usage", db.usage)
	got.Set("performance", db.performance)
	if logs.Len() > 0 {
		got.Set("logs", logs)
	}
	expect, _ := c.Raw.Object("expect")
	if e.Requests.Len() > 0 || expect.Has("resources") {
		got.Set("resources", e.Requests)
	}
	check(c, expect, got, e.Trace)
}

// Warning output is process-wide, so scenarios run serially.
func captureWarnings(c *testvec.Case) func() {
	r, w, err := os.Pipe()
	if err != nil {
		c.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	stop := func() {
		os.Stderr = orig
		w.Close()
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			c.Error(err)
		}
		expect, _ := c.Raw.Object("expect")
		var want strings.Builder
		for _, v := range Array(expect, "console").All() {
			a := v.(*j.Array)
			fmt.Fprintln(&want, a.At(1), a.At(2))
		}
		if string(data) != want.String() {
			c.Errorf("console %q, want %q", data, want.String())
		}
	}
	c.Cleanup(func() {
		if os.Stderr == w {
			stop()
		}
	})
	return stop
}

var stackField = regexp.MustCompile(`"stack":"([^"\\]|\\.)*"`)

func wireText(s string) string { return stackField.ReplaceAllString(s, `"stack":"<stack>"`) }

func normalizeStacks(o *j.Object) *j.Object {
	var visit func(any)
	visit = func(v any) {
		switch v := v.(type) {
		case *j.Object:
			for _, k := range v.Keys() {
				value := v.Field(k)
				if value == j.Undefined {
					v.Delete(k)
				} else if k == "stack" {
					v.Set(k, "<stack>")
				} else {
					visit(value)
				}
			}
		case *j.Array:
			for _, x := range v.All() {
				visit(x)
			}
		}
	}
	visit(o)
	return o
}

func (x *exchanges) httpResult(c *testvec.Case, host *pipeline.Host, call *pipeline.Call, out *j.Object, r common.HTTPResponseValue) {
	out.Set("status", j.Int(int64(r.Head.Status)))
	out.Set("headers", coretest.Value(r.Head.Headers))
	if r.Stream == nil {
		data, ok, err := common.SerializeBufferedHTTPResponseBody(r.Body)
		if err != nil {
			c.Fatal(err)
		}
		switch {
		case !ok || r.Body.Kind == protocol.BodyNone:
			out.Set("body", nil)
		case utf8.Valid(data):
			out.Set("body", wireText(string(data)))
		default:
			out.Set("body", data)
		}
		return
	}
	items := j.NewArray()
	out.Set("frames", items)
	if c.Raw.Has("consume") && Num(c.Raw, "consume") == 0 {
		return
	}
	reader, err := r.Stream.Open(host)
	if err != nil {
		c.Fatal(err)
	}
	for item, err := range reader.All() {
		if err != nil {
			c.Fatal(err)
		}
		x.trace("item", items.Len())
		if item.Err != nil {
			failure, ok := errors.AsType[*core.TransportFailure](item.Err)
			if !ok {
				c.Fatal(item.Err)
			}
			items.Append(Obj("$err", Obj("kind", failure.Kind, "reason", failure.Cause)))
		} else {
			text, err := item.Value.Serialize()
			if err != nil {
				c.Fatal(err)
			}
			items.Append(wireText(text))
		}
		if items.Len() == Num(c.Raw, "abortAfterItem") {
			x.abort()
			synctest.Wait()
		}
		if items.Len() == Num(c.Raw, "consume") {
			if err := host.Cancel(call); err != nil {
				c.Error(err)
			}
			x.cancelled = true
			break
		}
	}
	if err := reader.Discard(); err != nil {
		c.Error(err)
	}
}

func (x *exchanges) subResult(c *testvec.Case, host *pipeline.Host, call *pipeline.Call, out *j.Object, record pipeline.Record) {
	keys := j.NewArray()
	for k := range record.All() {
		keys.Append(k)
	}
	out.Set("keys", keys)
	if _, ok := core.DialStartedAt.Lookup(record); ok {
		out.Set("dialStartedAt", true)
	}
	result := core.Response.Get(record)
	if !result.OK() {
		e := core.OperationErrorOf(result)
		info := coretest.Value(e).(*j.Object)
		if e.Kind == core.FailureAborted {
			info.Set("reason", e.Cause)
		}
		out.Set("error", info)
		return
	}
	out.Set("head", coretest.Value(result.Value.Head))
	stream, ok := pipeline.AsStream[any](result.Value.Body)
	if !ok {
		out.Set("value", result.Value.Body)
		return
	}
	reader, err := stream.Open(host)
	if err != nil {
		c.Fatal(err)
	}
	defer reader.Discard()
	items := j.NewArray()
	for item, err := range reader.All() {
		if err != nil {
			c.Fatal(err)
		}
		if item.Err != nil {
			c.Fatal(item.Err)
		}
		x.trace("item", items.Len())
		items.Append(coretest.Value(item.Value))
	}
	out.Set("items", items)
}

func check(c *testvec.Case, expect, got *j.Object, trace *j.Array) {
	want := expect.ShallowCopy()
	want.Delete("console")
	if events, ok := want.Array("trace"); ok {
		want.Delete("trace")
		checkTrace(c, events, trace)
	}
	dispatches := Array(got, "dispatches")
	for i, v := range Array(want, "dispatches").All() {
		if i >= dispatches.Len() {
			break
		}
		c.Diff(fmt.Sprintf("payload %d", i), v.(*j.Object).Field("payload"), dispatches.At(i).(*j.Object).Field("payload"))
	}
	c.Diff("response", want, testvec.AnyOrder(got))
}

func checkTrace(c *testvec.Case, want, got *j.Array) {
	ordered := func(a *j.Array) *j.Array {
		out := j.NewArray()
		for _, v := range a.All() {
			switch v.(*j.Array).At(0) {
			case "eof", "cancelBody":
			default:
				out.Append(v)
			}
		}
		return out
	}
	c.Diff("trace", ordered(want), ordered(got))
	aborted := false
	for _, v := range want.All() {
		event := v.(*j.Array)
		if event.At(0) == "abort" {
			aborted = true
		}
		if event.At(0) != "cancelBody" && event.At(0) != "eof" {
			continue
		}
		found := false
		for _, w := range got.All() {
			actual := w.(*j.Array)
			if actual.Len() > 1 && j.Equal(actual.At(1), event.At(1)) && (actual.At(0) == event.At(0) || (!aborted || event.At(0) == "eof") && (actual.At(0) == "eof" || actual.At(0) == "cancelBody")) {
				found = true
				break
			}
		}
		if !found {
			c.Errorf("missing body release %v, got %s", event, protocol.JSONText(got))
		}
	}
}
