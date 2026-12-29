package coretest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const defaultNowMs = 1800000000000

var (
	errClientGone = errors.New("client gone")
	errNoExchange = errors.New("the scenario has no exchange left")
)

// Options says how to run the scenarios of a vendor.
type Options struct {
	// NormalizeTrace orders independent events before the strict comparison.
	NormalizeTrace func(want, got []any)
	ImageProcessor platform.ImageProcessor
	// Pipelines holds the pipelines by the name of their operation.
	Pipelines map[core.ProtocolOp]*pipeline.Pipeline
	// Build, used instead of Pipelines, returns the pipeline that a scenario
	// names, with the options of the scenario.
	Build func(name string, options *jsonx.Object) (*pipeline.Pipeline, error)
	// DecodePayload, if set, returns the payload of a request. By default it is
	// the decoded object, except for the forms of images and transcriptions.
	DecodePayload func(name string, payload *jsonx.Object) (any, error)
	// Setup, if set, is called in the bubble before each scenario, for example to
	// clear caches. It returns a function to undo that, or nil.
	Setup func(t *testing.T) (cleanup func())
	// CaptureLogs, if set, redirects what the package logs outside of pipelines.
	// record takes the level and the arguments of the entry.
	CaptureLogs func(record func(level string, args ...any)) (restore func())
	// SetNow, if set, is told the time of each turn. It is needed only for times
	// before the year 2000, which synctest cannot provide.
	SetNow func(now time.Time)
}

// Scenario returns a testvec handler for files of scenarios. The vectors must be
// run with [Markers].
func Scenario(options Options) func(*testvec.Case) {
	return func(c *testvec.Case) {
		synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
			if options.Setup != nil {
				if cleanup := options.Setup(t); cleanup != nil {
					defer cleanup()
				}
			}
			s := newScenario(t, c, options)
			if options.CaptureLogs != nil {
				defer options.CaptureLogs(s.log)()
			}
			turns, _ := c.Raw.Array("turns")
			for i, turn := range turns.All() {
				s.runTurn(fmt.Sprintf("turn %d", i), turn.(*jsonx.Object))
			}
			if logs, ok := c.Raw.Array("logs"); ok {
				s.checkLogs(logs)
			}
		})
	}
}

// run is a scenario in progress. The fields after mu that are named in the
// comment there start afresh with each turn.
type run struct {
	t        *testing.T
	c        *testvec.Case
	options  Options
	name     string
	compiled *pipeline.Compiled
	compare  comparer
	services *jsonx.Object
	slot     *slot
	session  *sessionStore
	files    *fileStore

	mu          sync.Mutex
	upstreams   map[string]*core.VersionedUpstream
	connections int
	logs        []logEntry

	// Of the turn:
	nowMs            float64
	cancel           context.CancelCauseFunc
	exchanges        []*exchange
	events           []any
	requests         []any
	captures         []*captured
	backgroundErrors []any
}

type logEntry struct {
	level string
	args  []any
}

func newScenario(t *testing.T, c *testvec.Case, options Options) *run {
	r := &run{t: t, c: c, options: options, compare: comparer{make(map[string]string)}, upstreams: make(map[string]*core.VersionedUpstream)}
	r.name, _ = c.Raw.String("pipeline")
	parameters, _ := c.Raw.Object("options")
	p := options.Pipelines[core.ProtocolOp(r.name)]
	if options.Build != nil {
		var err error
		if p, err = options.Build(r.name, parameters); err != nil {
			t.Fatal(err)
		}
	}
	if p == nil {
		t.Fatalf("there is no pipeline %q", r.name)
	}
	var err error
	if r.compiled, err = pipeline.Compile(p); err != nil {
		t.Fatal(err)
	}
	r.services, _ = c.Raw.Object("services")
	if r.services.Field("webSocket") == true {
		r.slot = &slot{run: r, cooldowns: make(map[string]float64)}
	}
	if r.services.Field("session") == true {
		r.session = &sessionStore{run: r, records: make(map[[2]string]core.ResponsesSessionRecord)}
	}
	if files, ok := r.services.Object("files"); ok {
		r.files = &fileStore{run: r, files: make(map[string][]byte)}
		for key, content := range files.All() {
			r.files.files[key] = r.bytes(content)
		}
	}
	upstreams, _ := r.services.Object("upstreams")
	for id, record := range upstreams.All() {
		r.upstreams[id] = upstreamRecord(r.decode(record).(*jsonx.Object))
	}
	return r
}

func (r *run) decode(raw any) any { return r.c.Decode(raw) }

func event(name string, args ...any) any {
	entry := jsonx.NewArray(name)
	for _, arg := range args {
		entry.Append(Value(arg))
	}
	return entry
}

func (r *run) trace(name string, args ...any) {
	entry := event(name, args...)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, entry)
}

// abort is the departure of the client during an exchange.
func (r *run) abort() {
	r.trace("abort")
	r.cancel(errClientGone)
}

func (r *run) log(level string, args ...any) {
	entry := logEntry{level: level}
	for _, arg := range args {
		entry.args = append(entry.args, Value(arg))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.logs = append(r.logs, entry)
}

func (r *run) logPipeline(entry pipeline.LogEntry) {
	fields := object("stage", entry.Stage)
	for _, field := range entry.Fields {
		fields.Set(field.Name, Value(field.Value))
	}
	args := []any{entry.Message}
	if entry.Error != nil {
		args = append(args, entry.Error)
	}
	r.log(string(entry.Level), append(args, fields)...)
}

func (r *run) setTime(turn *jsonx.Object) {
	r.nowMs = defaultNowMs
	if ms, ok := jsonx.ReadFinite(turn.Field("nowMs")); ok {
		r.nowMs = ms
	}
	now := time.UnixMilli(int64(r.nowMs))
	if r.options.SetNow != nil {
		r.options.SetNow(now)
	}
	if wait := time.Until(now); wait >= 0 {
		time.Sleep(wait)
	} else if r.options.SetNow == nil && r.session == nil {
		r.t.Fatalf("the clock is %v ahead of the turn", -wait)
	}
}

func (r *run) runTurn(label string, turn *jsonx.Object) {
	r.setTime(turn)
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	r.cancel = cancel
	r.exchanges, r.events, r.requests, r.captures, r.backgroundErrors = nil, nil, nil, nil, nil
	exchanges, _ := turn.Array("exchanges")
	probes := false
	for i, raw := range exchanges.All() {
		x := &exchange{index: i, raw: raw.(*jsonx.Object)}
		x.url, _ = x.raw.String("url")
		probes = probes || x.url != ""
		r.exchanges = append(r.exchanges, x)
	}
	if turn.Field("abort") == "start" {
		cancel(errClientGone)
	}

	interrupt := &core.GracefulInterruptController{}
	host := pipeline.NewHost(ctx, pipeline.HostOptions{
		OnLog: r.logPipeline,
		OnBackgroundError: func(err error, _ pipeline.BackgroundErrorSource) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.backgroundErrors = append(r.backgroundErrors, errorObject(err))
			return nil
		},
	})
	raw, _ := turn.Object("request")
	request, err := r.request(raw)
	if err != nil {
		if e := host.Close(); e != nil {
			r.t.Error(e)
		}
		expect, _ := turn.Object("expect")
		r.check(label, expect, nil, err, probes)
		return
	}
	call := host.Run(r.compiled, request, r.turnServices(turn, interrupt))
	response, err := call.Wait()
	reader := &consumer{run: r, turn: turn, host: host, interrupt: interrupt}
	got := jsonx.NewObject()
	if err == nil {
		for key, value := range response.All() {
			got.Set(key, reader.readStreams(Value(value)))
			if reader.err != nil {
				err = reader.err
				break
			}
		}
	}
	if reader.err == nil {
		synctest.Wait()
	}
	if err := host.Cancel(call); err != nil {
		r.t.Errorf("%s: cancel: %v", label, err)
	}
	reader.discard()
	if err := host.Close(); err != nil {
		r.t.Errorf("%s: close: %v", label, err)
	}
	host.DrainBackground()
	synctest.Wait()

	expect, _ := turn.Object("expect")
	r.check(label, expect, got, err, probes)
}

// request converts a request record to the types of the keys.
func (r *run) request(raw *jsonx.Object) (pipeline.Record, error) {
	var record pipeline.Record
	for key, value := range raw.All() {
		decoded := r.decode(value)
		switch key {
		case core.Upstream.Name():
			record = record.With(core.Upstream.Of(snapshot(decoded.(*jsonx.Object))))
		case core.RequestModel.Name():
			record = record.With(core.RequestModel.Of(decoded.(*jsonx.Object)))
		case core.Payload.Name():
			record = record.With(core.Payload.Of(r.payload(decoded.(*jsonx.Object))))
		case core.AnthropicBeta.Name():
			features := []string{}
			for _, feature := range decoded.(*jsonx.Array).All() {
				features = append(features, feature.(string))
			}
			record = record.With(core.AnthropicBeta.Of(features))
		case core.Action.Name():
			record = record.With(core.Action.Of(core.ResponsesAction(decoded.(string))))
		case core.InboundHTTPHeaders.Name():
			record = record.With(core.InboundHTTPHeaders.Of(Headers(decoded)))
		case core.OutboundHTTPHeaders.Name():
			record = record.With(core.OutboundHTTPHeaders.Of(Headers(decoded)))
		case core.OutboundHTTPBody.Name():
			body, err := DecodeRequestBody(decoded.(*jsonx.Object))
			if err != nil {
				return pipeline.Record{}, err
			}
			record = record.With(core.OutboundHTTPBody.Of(body))
		default:
			record = record.With(pipeline.F(key, decoded))
		}
	}
	return record, nil
}

func snapshot(raw *jsonx.Object) *shared.UpstreamSnapshot {
	s := &shared.UpstreamSnapshot{Config: raw.Field("config"), ProxyFallbackList: proxyFallbackList(raw)}
	s.ID, _ = raw.String("id")
	s.Kind, _ = raw.String("kind")
	s.Version, _ = jsonx.ReadSafeInteger(raw.Field("version"))
	return s
}

func (r *run) payload(raw *jsonx.Object) any {
	if r.options.DecodePayload != nil {
		payload, err := r.options.DecodePayload(r.name, raw)
		if err != nil {
			r.t.Fatal(err)
		}
		return payload
	}
	if entries, ok := raw.Array("entries"); ok && r.name == string(core.OpenAIAudioTranscriptions) {
		parts, err := multipartParts(entries)
		if err != nil {
			r.t.Fatal(err)
		}
		return &openaiaudio.TranscriptionRequest{Entries: parts}
	}
	if images, ok := raw.Array("images"); ok && r.name == string(core.OpenAIImagesEdits) {
		request := &openaiimages.EditsRequest{}
		for _, image := range images.All() {
			request.Images = append(request.Images, r.editsSource(image.(*jsonx.Object)))
		}
		if mask, ok := raw.Object("mask"); ok {
			source := r.editsSource(mask)
			request.Mask = &source
		}
		request.Parameters, _ = raw.Object("parameters")
		return request
	}
	return raw
}

func (r *run) editsSource(raw *jsonx.Object) openaiimages.EditsSource {
	kind, _ := raw.String("type")
	source := openaiimages.EditsSource{Kind: openaiimages.EditsSourceKind(kind)}
	if file, ok := raw.Object("file"); ok {
		var err error
		source.File, err = uploadedFile(file)
		if err != nil {
			r.t.Fatal(err)
		}
	}
	source.Reference, _ = raw.Object("reference")
	return source
}

// Headers converts a decoded list of [name, value] pairs.
func Headers(decoded any) pipeline.Headers {
	list, _ := decoded.(*jsonx.Array)
	headers := pipeline.Headers{}
	for _, item := range list.All() {
		pair := item.(*jsonx.Array)
		name := pair.At(0).(string)
		if secret, ok := pair.At(1).(pipeline.Secret[string]); ok {
			headers = append(headers, pipeline.Hidden(name, secret))
		} else {
			headers = append(headers, pipeline.Plain(name, pair.At(1).(string)))
		}
	}
	return headers
}

// RequestBody converts a well-formed decoded request body.
func RequestBody(raw *jsonx.Object) common.HTTPRequestBody {
	body, err := DecodeRequestBody(raw)
	if err != nil {
		panic(err)
	}
	return body
}

// DecodeRequestBody converts a request body, checking file lengths while
// they still have their original JSON representation.
func DecodeRequestBody(raw *jsonx.Object) (common.HTTPRequestBody, error) {
	kind, _ := raw.String("kind")
	body := common.HTTPRequestBody{Kind: common.BodyKind(kind), Value: raw.Field("value")}
	body.Text, _ = raw.String("text")
	parts, _ := raw.Array("parts")
	var err error
	body.Parts, err = multipartParts(parts)
	return body, err
}

func multipartParts(raw *jsonx.Array) ([]common.HTTPMultipartPart, error) {
	var parts []common.HTTPMultipartPart
	for _, item := range raw.All() {
		entry := item.(*jsonx.Object)
		part := common.HTTPMultipartPart{}
		part.Name, _ = entry.String("name")
		if file, ok := entry.Object("value"); ok {
			var err error
			part.File, err = uploadedFile(file)
			if err != nil {
				return nil, err
			}
		} else {
			part.Value, _ = entry.String("value")
		}
		if contentType, ok := entry.String("contentType"); ok {
			part.ContentType = &contentType
		}
		parts = append(parts, part)
	}
	return parts, nil
}

func uploadedFile(raw *jsonx.Object) (*common.UploadedFile, error) {
	file := &common.UploadedFile{}
	file.Name, _ = raw.String("name")
	file.MediaType, _ = raw.String("mediaType")
	file.Bytes, _ = raw.Field("bytes").([]byte)
	if text, ok := raw.Field("lazyBase64").(jsonx.LazyText); ok {
		length, _ := raw.Field("byteLength").(jsonx.Number)
		n, err := core.LazyFileLength(length)
		if err != nil {
			return nil, err
		}
		file.Lazy = &common.LazyFileContent{Base64: text, ByteLength: n}
	}
	return file, nil
}

func (r *run) turnServices(turn *jsonx.Object, interrupt *core.GracefulInterruptController) *core.UpstreamServices {
	repo := upstreamRepo{r}
	services := &core.UpstreamServices{ImageProcessor: r.options.ImageProcessor, Fetcher: r.fetcher, Repo: &core.RuntimeRepo{Upstreams: repo, Metrics: repo}}
	if mode, ok := r.services.String("capture"); ok {
		services.Capture = r.capture(mode == "full")
	}
	if r.slot != nil && turn.Field("withoutWebSocket") != true {
		services.WebSocket = r.slot
	}
	if turn.Has("interruptAfterItem") {
		services.GracefulInterrupt = interrupt
	}
	if r.session != nil {
		services.ResponsesSession = r.session
		services.SessionNow = func() time.Time { return time.UnixMilli(int64(r.nowMs)) }
	}
	if r.files != nil {
		services.FileStore = r.files
	}
	return services
}

// consumer reads the streams of a response as the turn says.
type consumer struct {
	run       *run
	turn      *jsonx.Object
	host      *pipeline.Host
	interrupt *core.GracefulInterruptController
	items     int
	err       error
	readers   []*pipeline.Reader[any]
}

// readStreams replaces the streams in a converted value by what they yield.
func (c *consumer) readStreams(v any) any {
	switch v := v.(type) {
	case *jsonx.Object:
		for key, value := range v.All() {
			v.Set(key, c.readStreams(value))
		}
	case *jsonx.Array:
		for i, value := range v.All() {
			v.Set(i, c.readStreams(value))
		}
	case pipeline.Resource:
		return object("$stream", c.read(v))
	}
	return v
}

func (c *consumer) read(resource pipeline.Resource) *jsonx.Array {
	t := c.run.t
	limit := -1
	if n, ok := jsonx.ReadSafeInteger(c.turn.Field("consume")); ok {
		limit = int(n)
	}
	items := jsonx.NewArray()
	if limit == 0 {
		return items
	}
	stream, _ := pipeline.AsStream[any](resource)
	reader, err := stream.Open(c.host)
	if err != nil {
		t.Errorf("open stream: %v", err)
		return items
	}
	c.readers = append(c.readers, reader)
	interruptAt, interrupts := jsonx.ReadSafeInteger(c.turn.Field("interruptAfterItem"))
	for items.Len() != limit {
		synctest.Wait()
		if interrupts && int(interruptAt) == c.items {
			interrupts = false
			c.triggerInterrupt()
		}
		item, ok, err := reader.Next()
		if err != nil {
			c.err = err
			return items
		}
		if !ok {
			break
		}
		c.run.trace("item", c.items)
		c.items++
		items.Append(Value(item))
	}
	synctest.Wait()
	return items
}

// triggerInterrupt records the trigger before the callbacks, which the upstream
// causes and which therefore come later.
func (c *consumer) triggerInterrupt() {
	recorded := make(chan struct{})
	handled := c.interrupt.Trigger(core.InterruptCallbacks{
		OnAccepted: func() {
			<-recorded
			c.run.trace("interrupt.accepted")
		},
		OnRejected: func() {
			<-recorded
			c.run.trace("interrupt.rejected")
			if c.turn.Field("abortOnReject") == true {
				c.run.cancel(errClientGone)
			}
		},
	})
	synctest.Wait()
	c.run.trace("interrupt.trigger", handled)
	close(recorded)
	synctest.Wait()
}

func (c *consumer) discard() {
	for _, reader := range c.readers {
		if err := reader.Discard(); err != nil {
			c.run.t.Errorf("discard stream: %v", err)
		}
	}
}

func (r *run) check(label string, expect *jsonx.Object, response *jsonx.Object, err error, probes bool) {
	report := func(difference string) {
		if difference != "" {
			r.t.Errorf("%s: %s", label, difference)
		}
	}
	if want, ok := expect.Object("thrown"); ok {
		if err == nil {
			r.t.Errorf("%s: want error %s, got response %s", label, render(want), render(response))
		} else {
			report(r.compare.diff("thrown", want, errorObject(err)))
		}
	} else if err != nil {
		r.t.Errorf("%s: unexpected error: %v", label, err)
	} else {
		report(r.compare.diff("response", expect.Field("response"), response))
	}
	for _, x := range r.exchanges {
		if !x.used {
			r.t.Errorf("%s: exchange %d was not used", label, x.index)
		}
	}
	list := func(key string) []any {
		array, _ := expect.Array(key)
		return array.Items()
	}
	if probes {
		report(r.compare.unorderedDiff("requests", list("requests"), r.requests))
		report(r.compareConcurrentTrace(list("trace")))
	} else {
		report(r.compare.diff("requests", jsonx.NewArray(list("requests")...), jsonx.NewArray(r.requests...)))
		want := list("trace")
		if normalize := r.options.NormalizeTrace; normalize != nil {
			normalize(want, r.events)
		}
		report(r.compare.diff("trace", jsonx.NewArray(want...), jsonx.NewArray(r.events...)))
	}
	report(r.compare.unorderedDiff("backgroundErrors", list("backgroundErrors"), r.backgroundErrors))
	captures := jsonx.NewArray()
	for _, c := range r.captures {
		<-c.done
		c.entry.Set("events", c.events)
		captures.Append(c.entry)
	}
	report(r.compare.diff("capture", jsonx.NewArray(list("capture")...), captures))
}

// compareConcurrentTrace compares a trace in which probes run next to the
// response. Of what they do, only the content counts, and of the states that they
// save, only how many there are and the last one.
func (r *run) compareConcurrentTrace(want []any) string {
	type parts struct{ ordered, probes, saves []any }
	split := func(events []any) parts {
		var p parts
		for _, e := range events {
			entry := e.(*jsonx.Array)
			name := entry.At(0).(string)
			index, _ := jsonx.ReadSafeInteger(entry.At(1))
			switch {
			case name == "repo.saveState":
				p.saves = append(p.saves, e)
			case strings.HasPrefix(name, "repo."), strings.HasPrefix(name, "http.") && r.exchanges[index].url != "":
				p.probes = append(p.probes, e)
			default:
				p.ordered = append(p.ordered, e)
			}
		}
		return p
	}
	w, g := split(want), split(r.events)
	differences := []string{
		r.compare.diff("trace", jsonx.NewArray(w.ordered...), jsonx.NewArray(g.ordered...)),
		r.compare.unorderedDiff("trace of probes", w.probes, g.probes),
	}
	if len(w.saves) != len(g.saves) {
		differences = append(differences, fmt.Sprintf("trace: want %d repo.saveState, got %d", len(w.saves), len(g.saves)))
	} else if last := len(w.saves) - 1; last >= 0 {
		differences = append(differences, r.compare.diff("last repo.saveState", w.saves[last], g.saves[last]))
	}
	return strings.Join(slices.DeleteFunc(differences, func(d string) bool { return d == "" }), "\n")
}

// checkLogs compares the entries of the scenario. A file either states the level
// of each entry or lists just the warnings, whose order is open.
func (r *run) checkLogs(want *jsonx.Array) {
	levels := []string{"debug", "info", "warn", "error"}
	withLevel := slices.ContainsFunc(want.Items(), func(entry any) bool {
		level, _ := entry.(*jsonx.Array).At(0).(string)
		return slices.Contains(levels, level)
	})
	var got []any
	for _, entry := range r.logs {
		if withLevel {
			got = append(got, jsonx.NewArray(append([]any{entry.level}, entry.args...)...))
		} else if entry.level == "warn" {
			got = append(got, jsonx.NewArray(entry.args...))
		}
	}
	difference := r.compare.diff("logs", want, jsonx.NewArray(got...))
	if !withLevel {
		difference = r.compare.unorderedDiff("logs", want.Items(), got)
	}
	if difference != "" {
		r.t.Error(difference)
	}
}

func exchangeError(raw any) error {
	description, ok := raw.(*jsonx.Object)
	if !ok {
		return errors.New(raw.(string))
	}
	message, _ := description.String("message")
	switch kind, _ := description.String("type"); kind {
	case "transport":
		return httpx.NewTransportError(errors.New(message))
	case "bodySource":
		return &bodysource.Error{Message: message}
	case "nonError":
		return &pipeline.Thrown{Value: message}
	}
	return errors.New(message)
}
