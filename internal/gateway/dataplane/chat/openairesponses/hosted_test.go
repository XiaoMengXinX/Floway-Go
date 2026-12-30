package openairesponses

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	images "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestHostedToolVectors(t *testing.T) {
	for _, name := range []string{"web-search-tool", "web-search-tool-description", "image-generation-tool"} {
		testvec.RunFile(t, "testdata/vectors/"+name+".json", testvec.Options{Parallel: true}, func(c *testvec.Case) {
			raw := testvec.Arg[*j.Object](c, 0)
			var result any
			if name == "image-generation-tool" {
				result = buildImageGenerationFunctionTool(recognizeImageGenerationTool(raw), testvec.Arg[string](c, 1))
			} else if canonical := recognizeWebSearchTool(raw); canonical != nil {
				out := j.NewObject(j.M("canonical", canonical))
				if name == "web-search-tool-description" {
					out.Set("description", buildShimFunctionTool(canonical, searchShimToolName).Field("description"))
				} else {
					out.Set("tool", buildShimFunctionTool(canonical, testvec.Arg[string](c, 1)))
				}
				result = out
			}
			c.Check(result, nil)
			if protocol.JSONText(result) != protocol.JSONText(c.Raw.Field("result")) {
				c.Error("tool schema field order differs")
			}
		})
	}
}

func TestHostedImageReplay(t *testing.T) {
	t.Parallel()
	factory, err := chatcommon.NewSidecarCodecFactory(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	codec := factory.CodecFor(chatcommon.OpenAIResponsesHostedToolCall)
	call := hostedSchema(`{"type":"function_call","name":"image_generation","arguments":"{prompt:'cat'}","call_id":"original","status":"completed"}`)
	item := hostedSchema(`{"type":"image_generation_call","id":"ig_a","status":"completed","revised_prompt":"cat","result":"YWJj"}`)
	data := imageReplayInputs(item)
	if data.Len() != 6 {
		t.Fatalf("got %d replay keys", data.Len())
	}
	encoded, err := codec.Encode(j.NewObject(j.M("v", j.Int(1)), j.M("type", hType(item)), j.M("functionCall", call), j.M("data", data)))
	if err != nil {
		t.Fatal(err)
	}
	carrier := j.NewObject(j.M("type", "reasoning"), j.M("encrypted_content", encoded))
	client := hostedSchema(`{"type":"custom_tool_call","call_id":"custom","name":"client"}`)
	active := []*hostedTool{{itemType: "image_generation_call", name: "image_generation", expand: expandImageGenerationCall}}
	loop := hostedLoop{hostedRequest: &hostedRequest{payload: hostedSchema(`{"tool_choice":"required","max_tool_calls":1}`), canonicalInput: j.NewArray(), active: active, codec: codec}, merge: createMergeState(), limited: true, forced: true}
	loop.merge.output = map[int64]*j.Object{0: carrier, 1: item}
	loop.merge.index = 2
	next, err := loop.nextPayload()
	if err != nil {
		t.Fatal(err)
	}
	if next.Has("max_tool_calls") || next.Field("tool_choice") != "none" || !j.Equal(arr(next, "input").At(0), call) {
		t.Fatalf("budget or replay lost on next request: %s", protocol.JSONText(next))
	}
	for _, tc := range []struct {
		item *j.Object
		id   string
	}{{item, "original"}, {with(item, "size", nil), "cc_from_ig_a"}} {
		got, err := expandServerToolHistory(j.NewArray(carrier, tc.item, client), active, codec)
		if err != nil {
			t.Fatal(err)
		}
		if got.Len() != 4 || str(hObj(got.At(0)), "call_id") != tc.id || got.At(1) != client || str(hObj(got.At(2)), "call_id") != tc.id || hType(hObj(got.At(3))) != "message" {
			t.Fatalf("unexpected replay %s", protocol.JSONText(got))
		}
	}
}

func TestHostedSearchCancellation(t *testing.T) {
	started := make(chan string, 2)
	services := &common.GatewayServices{Auth: &common.GatewayAuth{APIKey: &repo.APIKey{ID: "key_pipeline_test", ServerSecret: strings.Repeat("ab", 32)}}}
	configureHostedScenario(t, hostedSchema(`{"search":{"queries":{"a":{"wait":"abort"},"b":{"wait":"abort"}}}}`), services, func(trace *j.Array) { started <- str(hObj(trace.At(1)), "query") })
	spec := p.Spec{core.RequestModel.Required(), core.Payload.Required(), core.Action.Required()}
	tail := p.MustTerminal(p.TerminalDef{Name: "test:hosted", Request: spec, Response: common.GatewayCoreResponse, Execute: func(_ context.Context, req p.Record, scope *p.StageScope) (p.Record, error) {
		if hType(hObj(arr(core.ObjectPayload.Get(req), "tools").At(0))) != "function" {
			return p.Record{}, errors.New("missing search function")
		}
		stream, err := p.NewStream(scope, p.StreamOptions{}, func(_ context.Context, _ *p.StageScope, yield p.Yield[*j.Object]) error {
			yield.Ok(hostedSchema(`{"type":"response.created","response":{"model":"m"}}`))
			for i, q := range []string{"a", "b"} {
				item := hostedSchema(`{"type":"function_call","name":"web_search","arguments":"","status":"completed"}`)
				item.Set("call_id", q)
				item.Set("id", "fc_"+q)
				yield.Ok(j.NewObject(j.M("type", "response.output_item.added"), j.M("output_index", j.Int(int64(i))), j.M("item", item)))
				yield.Ok(j.NewObject(j.M("type", "response.output_item.done"), j.M("output_index", j.Int(int64(i))), j.M("item", with(item, "arguments", `{search_query:[{q:'`+q+`'}]}`))))
			}
			yield.Ok(hostedSchema(`{"type":"response.completed","response":{"model":"m"}}`))
			return nil
		})
		return p.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, stream))), err
	}})
	graph := p.MustCompose(p.PipelineDef{Name: "test:hosted-search", Spaces: []*p.Space{common.GatewaySpace, core.OpenAIResponses.Space()}, Request: spec, Response: compactSlots(), Stages: []p.Stage{RunHostedToolsStage, tail}})
	entry, err := p.Compile(graph)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	host := p.NewHost(ctx, p.HostOptions{})
	defer func() {
		if err := host.Close(); err != nil {
			t.Error(err)
		}
		host.DrainBackground()
	}()
	req := p.NewRecord(core.Action.Of(core.ActionGenerate), core.RequestModel.Of(hostedSchema(`{"endpoints":{"openaiResponses":{}},"options":{"openaiResponsesWebSearch":"shim"}}`)), core.Payload.Of(hostedSchema(`{"tools":[{"type":"web_search"}],"input":[]}`)))
	call := host.Run(entry, req, services)
	defer host.Cancel(call)
	res, err := call.Wait()
	if err != nil {
		t.Fatal(err)
	}
	reader, err := core.Response.Get(res).Value.Body.(p.Stream[*j.Object]).Open(host)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Discard()
	for i := range 9 {
		result, ok, err := reader.Next()
		if err != nil || !ok || result.Err != nil || result.Value.Field("sequence_number") != j.Int(int64(i)) {
			t.Fatalf("event %d: %#v %v", i, result, err)
		}
	}
	pending := reader.Start()
	seen := map[string]bool{}
	for range 2 {
		select {
		case q := <-started:
			seen[q] = true
		case <-pending.Done():
			t.Fatal("search ended before cancellation")
		}
	}
	if !seen["a"] || !seen["b"] {
		t.Fatalf("unexpected queries %v", seen)
	}
	reason := errors.New("client disconnected")
	cancel(reason)
	last, ok, err := pending.Wait()
	if err != nil || !ok || !common.IsAbortedOperationStreamError(last.Err) || !errors.Is(common.AbortedOperationStreamReason(last.Err), reason) {
		t.Fatalf("expected cancellation, got %v %v", last.Err, err)
	}
}

func countedImageStore(files *j.Object) (*hostedMock, map[string]int) {
	var mu sync.Mutex
	calls := map[string]int{}
	return &hostedMock{files: files, trace: func(frame *j.Array) {
		mu.Lock()
		defer mu.Unlock()
		if frame.At(0) == "file.get" && frame.Len() == 3 {
			calls["ranges"]++
		} else {
			calls[frame.At(0).(string)]++
		}
	}}, calls
}

func TestHostedSharedEditSource(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		data, mime string
		lazy       bool
	}{{"GIF89a payload", "image/webp", false}, {"\x89PNG\r\n\x1a\n payload", "image/png", true}} {
		t.Run(tc.mime, func(t *testing.T) {
			data := []byte(tc.data)
			encoded := base64.StdEncoding.EncodeToString(data)
			mock, calls := countedImageStore(j.NewObject(j.M("f", encoded)))
			services := &common.GatewayServices{FileStore: mock, ImageProcessor: mock}
			blob := j.BlobRef{FileKey: "f", Encoding: j.BlobBase64Binary, RawByteLength: int64(len(data)), TextByteLength: int64(len(encoded)), JSONEscapedByteLength: int64(len(encoded)), TextHash: "shared"}
			url := j.NewText(j.InlineChunk("data:image/jpeg;base64,"), j.BlobChunk(blob))
			image := j.NewObject(j.M("type", "input_image"), j.M("image_url", url))
			message := j.NewObject(j.M("type", "message"), j.M("content", j.NewArray(image, image)))
			sources, err := createImageSourceInspector().inspectImageSourcesWithCache(j.NewArray(message))
			if err != nil || sources.native != nil || len(sources.sources) != 2 {
				t.Fatalf("sources: %v %v", err, sources.native)
			}
			config := &imageConfig{mask: sources.sources[0], params: j.NewObject()}
			inputs, mask, err := prepareEditRequest(t.Context(), sources.sources, config, services)
			if err != nil {
				t.Fatal(err)
			}
			edits := buildEditsRequest("edit", config, inputs, mask, false)
			for _, file := range []*protocol.UploadedFile{edits.Images[0].File, edits.Images[1].File, edits.Mask.File} {
				if file.MediaType != tc.mime || file.IsLazy() != tc.lazy {
					t.Fatalf("unexpected file %+v", file)
				}
			}
			fullReads := 1
			if tc.lazy {
				fullReads = 0
			}
			if calls["ranges"] != 1 || calls["file.get"] != fullReads || calls["image.compressToWebp"] != fullReads {
				t.Fatal(calls)
			}
		})
	}
}

func TestHostedToolAndImageValues(t *testing.T) {
	t.Parallel()
	for _, token := range []string{"1.0", "1e5"} {
		parsed, err := j.Parse("[" + token + "]")
		if err != nil {
			t.Fatal(err)
		}
		if got := validateDomainListEntry(parsed.(*j.Array).At(0)); got != "Expected string, got object." {
			t.Errorf("raw number %s: %q", token, got)
		}
	}
	raw, err := j.Parse("1.0")
	if err != nil {
		t.Fatal(err)
	}
	if got := str(invalidValue("size", raw, allowedSizes), "message"); got != "Invalid value: 1.0. Supported values are: '1024x1024', '1024x1536', '1536x1024', 'auto'." {
		t.Errorf("invalid value message: %q", got)
	}
	tool := hostedSchema(`{"type":"image_generation","output_compression":1e1,"partial_images":1.0}`)
	config, problem, err := validateHostedImageGenerationEntry(tool, "tools[0]")
	if err != nil || problem != nil {
		t.Fatalf("validate: %v %v", problem, err)
	}
	if got := protocol.JSONText(config.params.Field("output_compression")); got != "10" {
		t.Errorf("output_compression = %s", got)
	}
	if got := protocol.JSONText(config.params.Field("partial_images")); got != "1" {
		t.Errorf("partial_images = %s", got)
	}
	rawTool := hostedSchema(`{"type":"image_generation","size":1.0}`)
	if _, problem, err := validateHostedImageGenerationEntry(rawTool, "tools[0]"); err != nil || problem == nil || str(problem, "message") != "Invalid value: 1.0. Supported values are: '1024x1024', '1024x1536', '1536x1024', 'auto'." {
		t.Errorf("raw number size: %v %v", problem, err)
	}
}

func TestHostedImageCallExpansion(t *testing.T) {
	t.Parallel()
	call, err := expandImageGenerationCall(hostedSchema(`{"type":"image_generation_call","id":"ig_1","status":"completed","result":"data:text/plain,abc","revised_prompt":123}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if call.arguments != `{"prompt":""}` {
		t.Errorf("arguments = %#v", call.arguments)
	}
	content := arr(call.feedback, "content")
	if got := str(asObj(content.At(1)), "image_url"); got != "data:image/png;base64,data:text/plain,abc" {
		t.Errorf("wrapped image_url = %q", got)
	}
	call, err = expandImageGenerationCall(hostedSchema(`{"type":"image_generation_call","id":"ig_2","status":"completed","result":"data:text/plain;base64,xx"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := str(asObj(arr(call.feedback, "content").At(1)), "image_url"); got != "data:text/plain;base64,xx" {
		t.Errorf("existing data URL = %q", got)
	}
	failed, err := expandImageGenerationCall(hostedSchema(`{"type":"image_generation_call","id":"ig_3","status":"failed","error":{"type":"","message":42}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if failed.output != `{"ok":false,"error":{"type":"","code":"server_error","message":42,"retryable":false}}` {
		t.Errorf("failed output = %s", failed.output)
	}
}

func TestHostedImageSourceNormalization(t *testing.T) {
	t.Parallel()
	cache := imageDecodeCache{}
	if src := decodeInlineImage("data:IMAGE/PNG;base64,AAAA", "image/jpeg", cache); src == nil || src.mime != "image/png" {
		t.Errorf("uppercase MIME source = %+v", src)
	}
	if src := decodeInlineImage("data:not a mime;base64,AAAA", "image/jpeg", cache); src == nil || src.mime != "image/jpeg" {
		t.Errorf("invalid MIME source = %+v", src)
	}
	noComma := imageDecodeCache{}
	if src := decodeInlineImage("data:image/png;base64", "image/jpeg", noComma); src != nil {
		t.Errorf("no comma source = %+v", src)
	}
	if _, ok := noComma["image/jpeg\x00data:image/png;base64"]; !ok {
		t.Errorf("no comma attempt was not cached: %#v", noComma)
	}
	if mime, failure := inputImageHeader("data:IMAGE/PNG;base64,"); failure.kind != "" || mime != "image/png" {
		t.Errorf("input header = %q %+v", mime, failure)
	}
	if _, failure := inputImageHeader("data:not a mime;base64,"); failure.kind != "unsupported_mime" || failure.mime != "not a mime" {
		t.Errorf("unsupported header = %+v", failure)
	}
	if src, failure := decodeInputImageDataURL("data:IMAGE/PNG;base64,AAAA", cache); failure.kind != "" || src == nil || src.mime != "image/png" {
		t.Errorf("input data URL = %+v %+v", src, failure)
	}
	emptyBlob := j.BlobRef{FileKey: "empty", Encoding: j.BlobBase64Binary}
	lazy := j.NewText(j.InlineChunk("data:IMAGE/PNG;base64,"), j.BlobChunk(emptyBlob), j.InlineChunk("AAAA")).(j.LazyText)
	if src, unspill := inspectLazyInlineImage(lazy, "image/jpeg"); unspill || src == nil || src.mime != "image/png" {
		t.Errorf("lazy MIME source = %+v %v", src, unspill)
	}
	invalidLazy := j.NewText(j.InlineChunk("data:not a mime;base64,"), j.BlobChunk(emptyBlob), j.InlineChunk("AAAA")).(j.LazyText)
	if src, unspill := inspectLazyInlineImage(invalidLazy, "image/jpeg"); unspill || src == nil || src.mime != "image/jpeg" {
		t.Errorf("lazy invalid MIME source = %+v %v", src, unspill)
	}
}

func TestHostedImageMaskUnspillPredicate(t *testing.T) {
	t.Parallel()
	blob := j.BlobRef{FileKey: "f", Encoding: j.BlobBase64Binary, RawByteLength: 3, TextByteLength: 4, JSONEscapedByteLength: 4}
	lazy := j.NewText(j.InlineChunk("data:image/png;base64,"), j.BlobChunk(blob)).(j.LazyText)
	tool := j.NewObject(j.M("type", "image_generation"), j.M("input_image_mask", lazy))
	payload := j.NewObject(j.M("input", j.NewArray(tool)))
	out, err := unspillImageFields(t.Context(), payload, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := arr(out, "input").At(0).(*j.Object).Field("input_image_mask").(j.LazyText); !ok {
		t.Fatal("mask LazyText was unspilled")
	}
}

func TestHostedImageEmptyBytesAndPartialEvents(t *testing.T) {
	t.Parallel()
	outcome := extractImageOutcomeFromResult(hostedSchema(`{"data":[{"b64_json":""}]}`))
	if outcome.failure != nil || outcome.b64 != "" {
		t.Fatalf("empty result outcome = %+v", outcome)
	}
	terminal := imageTerminal("prompt", "generate", outcome)
	if !terminal.completedEvent || terminal.item.Field("status") != "completed" || terminal.item.Field("result") != "" {
		t.Fatalf("empty result terminal = %s", protocol.JSONText(terminal.item))
	}
	events := []*j.Object{
		hostedSchema(`{"type":"response.image_generation_call.partial_image","partial_image_index":"2","b64_json":123}`),
		hostedSchema(`{"type":"response.image_generation_call.partial_image","partial_image_index":1.5,"b64_json":null}`),
		hostedSchema(`{"type":"response.image_generation_call.partial_image","partial_image_index":1.0,"b64_json":"QQ=="}`),
		hostedSchema(`{"type":"response.image_generation_call.completed","b64_json":""}`),
	}
	host := p.NewHost(t.Context(), p.HostOptions{})
	defer func() { mustOK(t, host.Close()) }()
	stream, err := p.NewStream(&host.Scope, p.StreamOptions{}, func(_ context.Context, _ *p.Scope, yield p.Yield[images.StreamItem]) error {
		for _, event := range events {
			yield.Ok(images.StreamItem{Event: event})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	reader, err := stream.Open(host)
	if err != nil {
		t.Fatal(err)
	}
	var emitted []*j.Object
	streamOutcome, err := consumeImageStream(t.Context(), reader, func(event *j.Object) { emitted = append(emitted, event) })
	if err != nil {
		t.Fatal(err)
	}
	if streamOutcome.failure != nil || streamOutcome.b64 != "" {
		t.Fatalf("stream outcome = %+v", streamOutcome)
	}
	if len(emitted) != 3 {
		t.Fatalf("emitted %d partial events", len(emitted))
	}
	for i, wantIndex := range []int64{0, 0, 1} {
		index, ok := j.ReadSafeInteger(emitted[i].Field("partial_image_index"))
		if !ok || index != wantIndex {
			t.Errorf("event %d index = %v", i, emitted[i].Field("partial_image_index"))
		}
	}
	if emitted[0].Field("partial_image_b64") != "" || emitted[1].Field("partial_image_b64") != "" || emitted[2].Field("partial_image_b64") != "QQ==" {
		t.Errorf("partial payloads = %v %v %v", emitted[0].Field("partial_image_b64"), emitted[1].Field("partial_image_b64"), emitted[2].Field("partial_image_b64"))
	}
}

func TestUsageErrors(t *testing.T) {
	t.Parallel()
	if usage, err := billableUsage(hostedSchema(`{"usage":[]}`)); err == nil || usage != nil || !strings.Contains(err.Error(), "OpenAI Responses usage.input_tokens must be a non-negative safe integer") {
		t.Errorf("array usage = %v %v", usage, err)
	}
	if usage, err := billableUsage(hostedSchema(`{"usage":null}`)); err != nil || usage != nil {
		t.Errorf("null usage = %v %v", usage, err)
	}
	if usage, err := billableUsage(hostedSchema(`{"usage":{"input_tokens":0,"output_tokens":0},"service_tier":5}`)); err == nil || usage != nil || err.Error() != "tier.trim is not a function" {
		t.Errorf("bad tier = %v %v", usage, err)
	}
}

type captureRowsBacking struct {
	items    map[string]storedItem
	snapshot *snapshot
	captured []storedItem
}

func (*captureRowsBacking) durable() bool { return true }
func (b *captureRowsBacking) lookupItems(_ context.Context, _ string, ids, _ []string) ([]storedItem, error) {
	var rows []storedItem
	for _, id := range ids {
		if row, ok := b.items[id]; ok {
			rows = append(rows, row)
		}
	}
	return rows, nil
}
func (b *captureRowsBacking) insertItems(_ context.Context, rows []storedItem) error {
	b.captured = rows
	return nil
}
func (b *captureRowsBacking) refreshItems(_ context.Context, rows []storedItem, _ float64) error {
	b.captured = rows
	return nil
}
func (b *captureRowsBacking) lookupSnapshot(context.Context, string, string) (*snapshot, error) {
	return b.snapshot, nil
}
func (*captureRowsBacking) insertSnapshot(context.Context, snapshot) error { return nil }

func TestExpandPreviousAndSnapshotRows(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store := &stateStore{}
	payload := j.NewObject(j.M("previous_response_id", j.Float(123)))
	_, failure, err := expandPrevious(ctx, payload, store)
	if err != nil || failure == nil || failure.status != 400 || str(failure.details, "message") != "Previous response with id '123' not found." || str(failure.details, "code") != "previous_response_not_found" {
		t.Fatalf("numeric id = %+v %+v", failure, err)
	}
	raw, err := j.Parse("1.0")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = expandPrevious(ctx, j.NewObject(j.M("previous_response_id", raw)), store)
	if err == nil || err.Error() != "Cannot convert object to primitive value" {
		t.Errorf("raw number id error = %v", err)
	}
	item := j.NewObject(j.M("type", "message"), j.M("id", "it_1"), j.M("content", j.NewArray()))
	row := storedItem{ID: "it_1", APIKeyID: "key", Payload: j.NewObject(j.M("item", item)), ItemHash: "h", RefreshedAt: 1}
	snap := snapshot{ID: "resp_1", APIKeyID: "key", ItemIDs: j.NewArray("it_1"), RefreshedAt: 1}
	storeBacking := &captureRowsBacking{items: map[string]storedItem{"it_1": row}, snapshot: &snap}
	state := newStateStore("key", nil, nil, storeBacking, true)
	loaded, err := state.loadSnapshot(ctx, "resp_1")
	if err != nil || loaded == nil {
		t.Fatalf("load snapshot = %+v %v", loaded, err)
	}
	if len(storeBacking.captured) != 1 {
		t.Fatalf("captured %d rows", len(storeBacking.captured))
	}
	if snap.RefreshedAt != 1 {
		t.Fatal("loading mutated the backing snapshot")
	}
	if row.Payload == state.loaded["it_1"].Payload || storeBacking.captured[0].Payload == state.loaded["it_1"].Payload {
		t.Fatal("snapshot rows share payload with loaded state")
	}
	row.Payload.Set("item", j.NewObject(j.M("id", "mutated")))
	storeBacking.captured[0].Payload.Set("item", j.NewObject(j.M("id", "mutated")))
	if loadedItem := state.loaded["it_1"].Payload.Field("item"); hObj(loadedItem).Field("id") != "it_1" {
		t.Fatal("mutating copied row changed loaded state")
	}
}

func TestCollaborationMissingNamesAndLifecycleErrors(t *testing.T) {
	t.Parallel()
	payload := hostedSchema(`{"tools":[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn"},{}]}],"input":[{"type":"function_call","namespace":"collaboration","name":"spawn"},{"type":"function_call","namespace":"collaboration"}]}`)
	names, flat, found, err := collaborationNames(payload)
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("collaboration not found")
	}
	r := identityRewrite{clientNamespace, "collaboration-optimize", setOf(names), flat}
	known := r.rewriteIdentity(asObj(arr(payload, "input").At(0)))
	if known.Field("namespace") != "collaboration-optimize" {
		t.Errorf("known call namespace = %v", known.Field("namespace"))
	}
	unnamed := r.rewriteIdentity(asObj(arr(payload, "input").At(1)))
	if unnamed.Field("namespace") != "collaboration" {
		t.Errorf("unnamed call namespace = %v", unnamed.Field("namespace"))
	}
	restorer := newClientRestorer("collaboration", []string{"spawn"})
	for _, tc := range []struct{ event, want string }{
		{`{"type":"response.created"}`, "Cannot read properties of undefined (reading 'output')"},
		{`{"type":"response.created","response":null}`, "Cannot read properties of null (reading 'output')"},
		{`{"type":"response.created","response":{}}`, "Cannot read properties of undefined (reading 'map')"},
		{`{"type":"response.created","response":{"output":null}}`, "Cannot read properties of null (reading 'map')"},
		{`{"type":"response.created","response":{"output":{}}}`, "event.response.output.map is not a function"},
	} {
		if _, err := restorer.restore(hostedSchema(tc.event)); err == nil || err.Error() != tc.want {
			t.Errorf("%s: error = %v, want %s", tc.event, err, tc.want)
		}
	}
}

func TestAffinityStreamLifecycleKeepsOutputIndex(t *testing.T) {
	t.Parallel()
	host := p.NewHost(t.Context(), p.HostOptions{})
	defer func() { mustOK(t, host.Close()) }()
	events := []*j.Object{
		hostedSchema(`{"type":"response.output_item.added","output_index":0,"sequence_number":0,"item":{"type":"message","id":"m1","role":"user","content":[]}}`),
		hostedSchema(`{"type":"response.created","output_index":"invalid","sequence_number":0,"response":{"output":[]}}`),
	}
	source, err := p.NewStream(&host.Scope, p.StreamOptions{}, func(_ context.Context, _ *p.Scope, yield p.Yield[*j.Object]) error {
		for _, event := range events {
			yield.Ok(event)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	codec := &fixedAffinityCodec{value: "blob"}
	wrapped, err := wrapAffinity(&p.StageScope{Scope: host.Scope}, source, chatcommon.AffinityEgressOptions{Codec: codec})
	if err != nil {
		t.Fatal(err)
	}
	reader, err := wrapped.Open(host)
	if err != nil {
		t.Fatal(err)
	}
	var got []*j.Object
	for {
		result, ok, err := reader.Next()
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		if result.Err != nil {
			t.Fatal(result.Err)
		}
		got = append(got, result.Value)
	}
	if len(got) != 4 {
		t.Fatalf("emitted %d events", len(got))
	}
	last := got[len(got)-1]
	if last.Field("type") != "response.created" || last.Field("output_index") != "invalid" || last.Field("sequence_number") != j.Int(2) {
		t.Errorf("lifecycle event = %s", protocol.JSONText(last))
	}
}

type fixedAffinityCodec struct {
	value string
	err   error
}

func (c *fixedAffinityCodec) Wrap(*string, chatcommon.AffinityIdentity, string, chatcommon.AffinityWrapOptions) (string, error) {
	if c.err != nil {
		return "", c.err
	}
	return c.value, nil
}

func TestImageHistoryChoice(t *testing.T) {
	services := &common.GatewayServices{Auth: &common.GatewayAuth{APIKey: &repo.APIKey{ID: "key_pipeline_test", ServerSecret: strings.Repeat("ab", 32)}}}
	model := hostedSchema(`{"endpoints":{"openaiResponses":{}},"options":{"openaiResponsesImageGeneration":"shim"}}`)
	payload := hostedSchema(`{"tools":[{"type":"namespace","name":"client","tools":[{"type":"function","name":"image_generation"}]}],"tool_choice":{"type":"function","name":"image_generation"},"input":[{"type":"image_generation_call","id":"ig_1","status":"failed"}]}`)
	r, problem, err := prepareHostedToolsRequest(t.Context(), p.NewRecord(core.RequestModel.Of(model), core.Payload.Of(payload)), services)
	if err != nil || problem != nil || r == nil {
		t.Fatal(problem, err)
	}
	if str(obj(r.payload, "tool_choice"), "name") != "image_generation" || r.active[0].name != "image_generation_2" {
		t.Fatal(protocol.JSONText(r.payload), r.active[0].name)
	}
}

func TestHostedTranscodeByTextHash(t *testing.T) {
	data := []byte("GIF89a payload")
	encoded := base64.StdEncoding.EncodeToString(data)
	mock, calls := countedImageStore(j.NewObject(j.M("one", encoded), j.M("two", encoded)))
	source := func(key, hash string) *imageSource {
		blob := j.BlobRef{FileKey: key, Encoding: j.BlobBase64Binary, RawByteLength: int64(len(data)), TextByteLength: int64(len(encoded)), JSONEscapedByteLength: int64(len(encoded)), TextHash: hash}
		return tryLazyImageSource(j.NewText(j.BlobChunk(blob)).(j.LazyText), "image/png")
	}
	sources := []*imageSource{source("one", "1"), source("two", "1"), source("two", "2")}
	prepared, err := prepareEditSources(t.Context(), sources, &common.GatewayServices{FileStore: mock, ImageProcessor: mock})
	if err != nil || len(prepared) != 3 || prepared[sources[0]] != prepared[sources[1]] || prepared[sources[0]] == prepared[sources[2]] {
		t.Fatalf("prepared %v, err %v", prepared, err)
	}
	if calls["ranges"] != 2 || calls["file.get"] != 2 || calls["image.compressToWebp"] != 2 {
		t.Fatal(calls)
	}
}

func TestHostedLazyMask(t *testing.T) {
	files := &hostedMock{files: hostedSchema(`{"mask":"YWJj"}`), trace: func(*j.Array) {}}
	services := &common.GatewayServices{FileStore: files, Auth: &common.GatewayAuth{APIKey: &repo.APIKey{ID: "key_pipeline_test", ServerSecret: strings.Repeat("ab", 32)}}}
	model := hostedSchema(`{"endpoints":{"openaiResponses":{}},"options":{"openaiResponsesImageGeneration":"shim"}}`)
	mask := j.NewText(j.InlineChunk("data:image/png;base64,"), j.BlobChunk(j.BlobRef{FileKey: "mask", Encoding: j.BlobBase64Binary, RawByteLength: 3, TextByteLength: 4, JSONEscapedByteLength: 4}))
	tool := j.NewObject(j.M("type", "image_generation"), j.M("input_image_mask", j.NewObject(j.M("image_url", mask))))
	payload := j.NewObject(j.M("tools", j.NewArray(tool)), j.M("input", j.NewArray()), j.M("instructions", j.NewText(j.BlobChunk(j.BlobRef{FileKey: "prompt", Encoding: j.BlobUTF8}))))
	r, problem, err := prepareHostedToolsRequest(t.Context(), p.NewRecord(core.RequestModel.Of(model), core.Payload.Of(payload)), services)
	if err != nil || problem != nil || r == nil {
		t.Fatal(problem, err)
	}
	echoed, err := restoreEchoedTools(r.payload.Field("tools"), r.active)
	mustOK(t, err)
	if got := protocol.JSONText(echoed); got != `[{"type":"image_generation","input_image_mask":{"image_url":"data:image/png;base64,YWJj"}}]` {
		t.Fatal(got)
	}
	if !j.IsLazyText(r.payload.Field("instructions")) || !j.ContainsLazyText(tool) {
		t.Fatal("working instructions or original declaration changed")
	}
}

func TestLazyResourceDefaults(t *testing.T) {
	files := &hostedMock{files: hostedSchema(`{"k":"eA=="}`), trace: func(*j.Array) {}}
	text := func(key string) any {
		return j.NewText(j.BlobChunk(j.BlobRef{FileKey: key, Encoding: j.BlobUTF8, RawByteLength: 1, TextByteLength: 1, JSONEscapedByteLength: 1}))
	}
	payload := j.NewObject(j.M("instructions", text("k")), j.M("input", text("missing")), j.M("previous_response_id", "resp_1"), j.M("tools", j.NewArray(j.NewObject(j.M("input_image_mask", j.NewObject(j.M("image_url", text("k"))))))))
	defaults, err := extractDefaults(t.Context(), payload, files)
	if err != nil {
		t.Fatal(err)
	}
	if got := protocol.JSONText(defaults); got != `{"instructions":"x","previous_response_id":"resp_1","tools":[{"input_image_mask":{"image_url":"x"}}]}` {
		t.Fatal(got)
	}
	if !j.IsLazyText(payload.Field("input")) || !j.IsLazyText(payload.Field("instructions")) {
		t.Fatal("original payload changed")
	}
	payload.Set("instructions", text("missing"))
	if _, err := extractDefaults(t.Context(), payload, files); err == nil {
		t.Fatal("missing instructions accepted")
	}
}

func TestHostedClientCallLateID(t *testing.T) {
	for _, id := range []string{"null", "42"} {
		t.Run(id, func(t *testing.T) { testHostedClientCallLateID(t, id) })
	}
}

func testHostedClientCallLateID(t *testing.T, id string) {
	ctx := t.Context()
	hash, err := repo.NewOpenAIResponsesContentHasher(strings.Repeat("ab", 32))
	mustOK(t, err)
	durable := &writeRecorder{memoryBacking: newSessionMemory().scoped(hash)}
	commit := newCommitter(newStateStore("key", hash, nil, durable, true), "resp")
	var frames []*j.Object
	loop := &hostedLoop{hostedRequest: &hostedRequest{dispatchers: map[string]*hostedTool{"web_search": {}}}, merge: createMergeState(), yield: func(v p.Result[*j.Object]) {
		frame, _, err := commit.apply(ctx, v.Value)
		mustOK(t, err)
		frames = append(frames, frame)
	}}
	round := hostedRound{hostedLoop: loop, iteration: 1, open: make(map[int64]*openHostedItem)}
	for _, raw := range []string{
		`{"type":"response.created","response":{"model":"m","output":[]}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":` + id + `,"call_id":"c","name":"foo"}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_done","delta":"{}"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_done","call_id":"c","name":"foo","arguments":"{}"}}`,
		`{"type":"response.completed","response":{"output":[{"type":"function_call","id":"fc_done","call_id":"c","name":"foo","arguments":"{}"}]}}`,
	} {
		mustOK(t, round.consumeEvent(hostedSchema(raw)))
	}
	mustOK(t, loop.terminal(round.status, nil))
	if len(frames) != 5 || protocol.JSONText(obj(frames[1], "item").Field("id")) != id || frames[2].Field("item_id") != "fc_done" {
		t.Fatal(frames)
	}
	done := obj(frames[3], "item")
	if itemID(done) != "fc_done" || hType(frames[4]) != "response.completed" || !j.Equal(obj(frames[4], "response").Field("output"), j.NewArray(done)) {
		t.Fatal(protocol.JSONText(frames[3]), protocol.JSONText(frames[4]))
	}
	if len(durable.snapshotsWritten) != 1 || !j.Equal(durable.snapshotsWritten[0].ItemIDs, j.NewArray("fc_done")) {
		t.Fatal(durable.snapshotsWritten)
	}
}

func TestHostedMalformedToolsEcho(t *testing.T) {
	for _, phase := range []string{"created", "completed"} {
		for _, tc := range []struct{ tools, want string }{
			{"null", "Cannot read properties of null (reading 'map')"},
			{"{}", "tools.map is not a function"},
			{"[null]", "Cannot read properties of null (reading 'type')"},
		} {
			t.Run(phase+"/"+tc.tools, func(t *testing.T) {
				var emitted []string
				loop := &hostedLoop{hostedRequest: &hostedRequest{}, merge: createMergeState(), yield: func(v p.Result[*j.Object]) { emitted = append(emitted, hType(v.Value)) }}
				round := hostedRound{hostedLoop: loop, iteration: 1}
				if phase == "completed" {
					mustOK(t, round.consumeEvent(hostedSchema(`{"type":"response.created","response":{"model":"m","output":[]}}`)))
				}
				err := round.consumeEvent(hostedSchema(`{"type":"response.` + phase + `","response":{"model":"m","output":[],"tools":` + tc.tools + `}}`))
				if phase == "completed" {
					mustOK(t, err)
					err = loop.terminal(round.status, nil)
				}
				if err == nil || err.Error() != tc.want || str(vectorError(err), "name") != "TypeError" {
					t.Fatalf("error = %v, want TypeError %s", err, tc.want)
				}
				if phase == "created" && len(emitted) != 0 || phase == "completed" && strings.Join(emitted, ",") != "response.created" {
					t.Fatal(emitted)
				}
			})
		}
	}
}
