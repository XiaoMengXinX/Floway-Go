package openairesponses

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/google/uuid"
)

func TestHostedOutputIdentity(t *testing.T) {
	var events []*j.Object
	loop := &hostedLoop{merge: createMergeState(), hostedRequest: &hostedRequest{dispatchers: map[string]*hostedTool{"web_search": {}}}, yield: func(result p.Result[*j.Object]) { events = append(events, result.Value) }}
	id, err := uuid.Parse(strings.TrimPrefix(loop.merge.id, "resp_shim_"))
	mustOK(t, err)
	if id.Version() != 4 || id.Variant() != uuid.RFC4122 {
		t.Fatal(id)
	}
	round := &hostedRound{hostedLoop: loop, open: make(map[int64]*openHostedItem)}
	for _, event := range []string{
		`{"type":"response.output_item.added","output_index":3,"item":{"type":"reasoning"}}`,
		`{"type":"response.output_item.done","output_index":3,"item":{"type":"reasoning","id":"late"}}`,
		`{"type":"response.reasoning_text.delta","output_index":3}`,
		`{"type":"response.output_item.added","output_index":4,"item":{"type":"function_call","id":"f","name":"web_search"}}`,
		`{"type":"response.function_call_arguments.delta","output_index":4,"item_id":"wrong"}`,
		`{"type":"response.output_item.done","output_index":4,"item":{"type":"function_call","id":"f","name":"web_search","namespace":"client"}}`,
		`{"type":"response.output_text.delta","output_index":-1}`,
	} {
		mustOK(t, round.consumeEvent(hostedSchema(event)))
	}
	if len(events) != 7 || loop.merge.output[0].Field("id") != "late" || events[4].Field("item_id") != "f" {
		t.Fatal(events)
	}
	for i, index := range []int64{0, 0, 0, 1, 1, 1, 2} {
		if events[i].Field("output_index") != j.Int(index) {
			t.Fatal(protocol.JSONText(events[i]))
		}
	}
}
func TestHostedHistorySelectors(t *testing.T) {
	tool := &hostedTool{name: "image_generation", matches: func(o *j.Object) bool { return hType(o) == "image_generation" }}
	choice := hostedSchema(`{"type":"image_generation"}`)
	if got := rewriteHostedToolChoice(choice, []*hostedTool{tool}); got != choice {
		t.Fatal(got)
	}
	allowed := hostedSchema(`{"type":"allowed_tools","mode":"required","tools":[{"type":"function","namespace":"n","name":"image_generation"}]}`)
	if got := hostedToolChoiceToRestore(allowed, tool); got != nil {
		t.Fatal(got)
	}
	if _, err := expandWebSearchCall(hostedSchema(`{"type":"web_search_call","action":null}`), nil); err == nil {
		t.Fatal("expected null action error")
	}
}
func TestResourceAndCompactWireValues(t *testing.T) {
	for _, input := range []string{`{"tools":[null]}`, `{"tools":{}}`} {
		if _, err := completeResource(hostedSchema(input), resourceSources{}, false, time.Time{}); err == nil {
			t.Fatal(input)
		}
	}
	r, err := completeResource(hostedSchema(`{"text":"ab","reasoning":"ab"}`), resourceSources{}, false, time.Time{})
	mustOK(t, err)
	for _, k := range []string{"text", "reasoning"} {
		if obj(r, k).Field("1") != "b" {
			t.Fatal(protocol.JSONText(r))
		}
	}
	if _, err := normalizeAssistantInputText(j.NewArray(hostedSchema(`{"type":"message","role":"assistant","content":[null]}`))); err == nil {
		t.Fatal("expected null content block error")
	}
	text, err := summaryText(j.NewArray(hostedSchema(`{"type":"message","content":[{"type":"output_text","text":123}]}`)))
	mustOK(t, err)
	if text != "123" {
		t.Fatal(text)
	}
	if _, err := summaryText(j.NewArray(hostedSchema(`{"type":"message","content":null}`))); err == nil {
		t.Fatal("expected iteration error")
	}
	if withUsage(hostedSchema(`{"usage":null}`), nil).Field("usage") != nil {
		t.Fatal("lost explicit null")
	}
	details := sumTokenDetails(hostedSchema(`{"x":{"a":2}}`), hostedSchema(`{"x":[7]}`))
	if obj(details, "x").Len() != 1 {
		t.Fatal(protocol.JSONText(details))
	}
	model := hostedSchema(`{"options":{"openaiResponsesPersistentEffort":{"preset":"default"}},"generation":{"reasoning":{"effort":{"default":"","supported":[]}}}}`)
	got, err := remapPersistent(hostedSchema(`{"reasoning":{"effort":"disabled"}}`), "", model)
	mustOK(t, err)
	if obj(got, "reasoning").Field("effort") != "" {
		t.Fatal(protocol.JSONText(got))
	}
	restorer := newClientRestorer("collaboration-optimize", []string{"x"})
	_, err = restorer.restore(hostedSchema(`{"type":"response.completed","response":{"output":[{"type":"additional_tools","tools":null},{"type":"function_call","namespace":null,"name":"x"}]}}`))
	if err == nil || !strings.Contains(err.Error(), "Conflicting collaboration stream call identity") {
		t.Fatal(err)
	}
}
func TestHostedImageWireValues(t *testing.T) {
	if delay := imageRetryDelay(p.Headers{p.Plain("retry-after-ms", "0.0000001")}, 0); delay <= 0 {
		t.Fatal(delay)
	}
	if _, ok, _ := parseDataURLHeader("data:image/png;baſe64,"); ok {
		t.Fatal("invalid base64 marker")
	}
	lazy := j.NewText(j.BlobChunk(j.BlobRef{FileKey: "file", Encoding: j.BlobUTF8, RawByteLength: 4, TextByteLength: 4, JSONEscapedByteLength: 4}))
	out := extractImageOutcomeFromResult(j.NewObject(j.M("data", j.NewArray(j.NewObject(j.M("b64_json", lazy))))))
	if out.failure == nil {
		t.Fatal(out)
	}
	part := j.NewObject(j.M("type", "input_image"), j.M("file_id", lazy))
	message := j.NewObject(j.M("type", "message"), j.M("content", j.NewArray(part)))
	inspection, err := createImageSourceInspector().inspectImageSourcesWithCache(j.NewArray(message))
	mustOK(t, err)
	if inspection.native.Field("code") != "missing_mutually_exclusive_parameters" {
		t.Fatal(inspection)
	}
}
func TestQueuedInterruptAtTerminal(t *testing.T) {
	host := p.NewHost(t.Context(), p.HostOptions{})
	defer func() { mustOK(t, host.Close()) }()
	active := &activeTurn{id: "resp", created: true, interrupted: true, interrupts: make(chan *string, 1)}
	id := "interrupt"
	active.interrupts <- &id
	turn := &wsTurn{wsSession: &wsSession{ws: c.WebSocketSessionContext{Scope: &p.StageScope{Scope: host.Scope}}}, activeTurn: active, committer: newCommitter(&stateStore{}, active.id)}
	d := &delivery{wsTurn: turn}
	d.control.init(d)
	mustOK(t, d.observe(hostedSchema(`{"type":"response.completed","response":{"output":[]}}`)))
	if !d.control.requested || d.control.eventID != &id {
		t.Fatal("queued interrupt lost")
	}
	var seq sequence
	seq.take()
	seq.take()
	event := seq.renumber(hostedSchema(`{"sequence_number":9007199254740991}`))
	if protocol.JSONText(event) != `{"sequence_number":9007199254740992}` {
		t.Fatal(protocol.JSONText(event))
	}
}

type lookupCapture struct {
	backing
	ids, hashes []string
}

func (b *lookupCapture) lookupItems(_ context.Context, _ string, ids, hashes []string) ([]storedItem, error) {
	b.ids, b.hashes = ids, hashes
	return nil, nil
}
func TestStoreLookupSets(t *testing.T) {
	b := &lookupCapture{}
	o := j.NewObject()
	s := &stateStore{reads: []backing{b}, writes: []backing{b}, hashes: map[*j.Object]string{o: "h"}}
	source := hostedSchema(`{"id":"x"}`)
	mustOK(t, s.loadInputItems(t.Context(), j.NewArray(source, source), j.NewArray(o, o)))
	if !slices.Equal(b.ids, []string{"x"}) || !slices.Equal(b.hashes, []string{"h"}) {
		t.Fatal(b.ids, b.hashes)
	}
}
func TestConcurrentFailureOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		defer close(gate)
		first := errors.New("first failure")
		_, err := concurrentMap([]int{0, 1}, func(i int) (int, error) {
			if i == 0 {
				<-gate
				return 0, errors.New("delayed failure")
			}
			return 0, first
		})
		if err != first {
			t.Fatal(err)
		}
	})
}

func TestReplayTranslation(t *testing.T) {
	native := compactTurn{record: p.NewRecord(c.UpstreamTranslation.Of(c.UpstreamTranslationMeta{})), result: hostedSchema(`{"usage":null,"output":[{"type":"compaction","encrypted_content":"native"}]}`)}
	got, err := decryptCompaction(native, func(*j.Object) (compactTurn, error) {
		return compactTurn{text: "summary", result: hostedSchema(`{"usage":null}`)}, nil
	})
	mustOK(t, err)
	if _, ok := c.UpstreamTranslation.Lookup(got.record); ok || got.result.Field("usage") != nil {
		t.Fatal(got)
	}
}

func TestHostedBatchAfterError(t *testing.T) {
	host := p.NewHost(t.Context(), p.HostOptions{})
	defer func() { mustOK(t, host.Close()) }()
	stream, err := p.NewStream(&host.Scope, p.StreamOptions{}, func(_ context.Context, _ *p.Scope, yield p.Yield[*j.Object]) error {
		for _, raw := range []string{
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","name":"search"}}`,
			`{"type":"response.output_item.added","output_index":4,"item":{"type":"function_call","name":"search"}}`,
			`{"type":"error"}`,
			`{"type":"response.function_call_arguments.delta","output_index":4}`,
			`{"type":"response.function_call_arguments.delta","output_index":0}`,
			`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","name":"client"}}`,
			`{"type":"response.output_item.added","output_index":2,"item":{"type":"message"}}`,
		} {
			yield.Ok(hostedSchema(raw))
		}
		return nil
	})
	mustOK(t, err)
	reader, err := stream.Open(host)
	mustOK(t, err)
	defer func() { mustOK(t, reader.Discard()) }()
	round := &hostedRound{hostedLoop: &hostedLoop{hostedRequest: &hostedRequest{dispatchers: map[string]*hostedTool{"search": {}}}}}
	var order []int64
	for result, err := range deferHostedCallBatch(reader, round) {
		mustOK(t, err)
		if idx, ok := j.ReadSafeInteger(result.Value.Field("output_index")); ok {
			order = append(order, idx)
		}
	}
	if !slices.Equal(order, []int64{0, 4, 2, 4, 0, 1}) {
		t.Fatal(order)
	}
}

func TestHostedLateIdentity(t *testing.T) {
	for _, first := range []string{
		`{"type":"response.reasoning_text.delta","output_index":3}`,
		`{"type":"response.output_item.added","output_index":3,"item":{"type":"reasoning","id":""}}`,
	} {
		var events []*j.Object
		loop := &hostedLoop{merge: createMergeState(), yield: func(v p.Result[*j.Object]) { events = append(events, v.Value) }}
		r := &hostedRound{hostedLoop: loop, open: make(map[int64]*openHostedItem)}
		mustOK(t, r.consumeEvent(hostedSchema(first)))
		mustOK(t, r.consumeEvent(hostedSchema(`{"type":"response.output_item.done","output_index":3,"item":{"type":"reasoning","id":"late"}}`)))
		if len(events) != 2 || hType(events[1]) != "response.output_item.done" || events[0].Field("output_index") != j.Int(0) || events[1].Field("output_index") != j.Int(0) || str(obj(events[1], "item"), "id") != "late" || str(loop.merge.output[0], "id") != "late" {
			t.Fatal(first, events)
		}
	}
}
func TestHostedProgressBeforeCreated(t *testing.T) {
	r := &hostedRound{hostedLoop: &hostedLoop{merge: createMergeState()}, iteration: 1}
	if err := r.consumeEvent(hostedSchema(`{"type":"response.in_progress","response":{"model":"m"}}`)); err == nil || err.Error() != missingHostedModel {
		t.Fatal(err)
	}
}
func TestNamespaceInventoryErrors(t *testing.T) {
	for input, want := range map[string]string{
		`{"input":[],"tools":{}}`: "payload.tools?.flatMap is not a function",
		`{"input":[null]}`:        "Cannot read properties of null (reading 'type')",
		`{}`:                      "Cannot read properties of undefined (reading 'map')",
		`{"input":[{"type":"additional_tools"}]}`:                                "item.tools is not iterable",
		`{"input":[{"type":"tool_search_output","tools":null}]}`:                 "item.tools is not iterable",
		`{"input":[{"type":"additional_tools","tools":[{"type":"namespace"}]}]}`: "tool.tools is not iterable",
	} {
		t.Run(input, func(t *testing.T) {
			defer func() {
				e, ok := recover().(*j.TypeError)
				if !ok || e.Error() != want {
					t.Fatalf("got %v, want %s", e, want)
				}
			}()
			nullUnresolvedNamespace(hostedSchema(input), hostedSchema(`{"openaiResponsesNullUnresolvedFunctionCallNamespace":true}`))
		})
	}
}
func TestImageResultLazyBase64(t *testing.T) {
	lazy := j.NewText(j.BlobChunk(j.BlobRef{FileKey: "f", Encoding: j.BlobBase64Binary, RawByteLength: 3, TextByteLength: 4, JSONEscapedByteLength: 4}))
	out := extractImageOutcomeFromResult(j.NewObject(j.M("data", j.NewArray(j.NewObject(j.M("b64_json", lazy))))))
	if str(out.failure, "code") != "server_error" || str(out.failure, "message") != "Image backend response did not contain image bytes." {
		t.Fatal(out)
	}
}
