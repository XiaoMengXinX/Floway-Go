package openairesponses

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	chatcommon "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestWebSearchRawNumberValidation(t *testing.T) {
	t.Parallel()
	if problem := validateHostedEntry(hostedSchema(`{"type":"web_search","filters":1.0}`)); problem != nil {
		t.Fatalf("raw number filters rejected: %s", protocol.JSONText(problem))
	}
	if _, err := extractFilters(hostedSchema(`{"type":"web_search","filters":1.0}`)); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"1.0", "1e5"} {
		parsed, err := j.Parse("[" + token + "]")
		if err != nil {
			t.Fatal(err)
		}
		if got := validateDomainListEntry(parsed.(*j.Array).At(0)); got != "Expected string, got object." {
			t.Errorf("raw number %s: %q", token, got)
		}
	}
	problem := validateHostedEntry(hostedSchema(`{"type":"web_search","filters":{"allowed_domains":["example.com",1.0]}}`))
	if problem == nil || str(problem, "message") != "Expected string, got object." {
		t.Errorf("allowed_domains raw number: %v", problem)
	}
	if problem := validateHostedEntry(hostedSchema(`{"type":"web_search","filters":5}`)); problem == nil || str(problem, "message") != "web_search tool filters must be an object; got number." {
		t.Errorf("filters number: %v", problem)
	}
}

func TestSessionTerminalValidation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ event, want string }{
		{`{"type":"response.completed"}`, "Cannot read properties of undefined (reading 'output')"},
		{`{"type":"response.completed","response":null}`, "Cannot read properties of null (reading 'output')"},
		{`{"type":"response.completed","response":{}}`, "Cannot read properties of undefined (reading 'forEach')"},
		{`{"type":"response.completed","response":{"output":null}}`, "Cannot read properties of null (reading 'forEach')"},
		{`{"type":"response.completed","response":{"output":5}}`, "response.output.forEach is not a function"},
		{`{"type":"response.completed","response":{"output":"x"}}`, "response.output.forEach is not a function"},
		{`{"type":"response.completed","response":{"output":[null]}}`, "Cannot read properties of null (reading 'type')"},
		{`{"type":"response.output_item.added"}`, "Cannot read properties of undefined (reading 'type')"},
		{`{"type":"response.output_item.added","item":null}`, "Cannot read properties of null (reading 'type')"},
	} {
		tc := tc
		t.Run(tc.event, func(t *testing.T) {
			t.Parallel()
			committer := newCommitter(&stateStore{}, "resp_test")
			_, _, err := committer.apply(context.Background(), hostedSchema(tc.event))
			if err == nil || err.Error() != tc.want {
				t.Fatalf("error = %v, want %s", err, tc.want)
			}
			var typeError *j.TypeError
			if !errors.As(err, &typeError) {
				t.Fatalf("error is %T, want TypeError", err)
			}
		})
	}
	for _, event := range []string{
		`{"type":"response.completed","response":{"output":[5,"x",[],1.0]}}`,
		`{"type":"response.failed","response":{"output":[5,"x",[],1.0]}}`,
	} {
		committer := newCommitter(&stateStore{}, "resp_test")
		if _, _, err := committer.apply(context.Background(), hostedSchema(event)); err != nil {
			t.Errorf("%s: unexpected error %v", event, err)
		}
	}
	for _, tc := range []struct{ event, wantResponse string }{
		{`{"type":"response.failed","response":null}`, `{"id":"resp_test"}`},
		{`{"type":"response.failed"}`, `{"id":"resp_test"}`},
		{`{"type":"response.failed","response":{"output":5}}`, `{"output":5,"id":"resp_test"}`},
		{`{"type":"response.failed","response":{"output":[null]}}`, `{"output":[null],"id":"resp_test"}`},
	} {
		committer := newCommitter(&stateStore{}, "resp_test")
		event, terminal, err := committer.apply(context.Background(), hostedSchema(tc.event))
		if err != nil {
			t.Errorf("%s: unexpected error %v", tc.event, err)
			continue
		}
		if !terminal || event.Field("type") != "response.failed" || protocol.JSONText(event.Field("response")) != tc.wantResponse {
			t.Errorf("%s: event = %s terminal = %t", tc.event, protocol.JSONText(event), terminal)
		}
	}
	committer := newCommitter(&stateStore{writes: []backing{nil}}, "resp_test")
	_, _, err := committer.apply(context.Background(), hostedSchema(`{"type":"response.completed","response":{"output":[5]}}`))
	if err == nil || err.Error() != "OpenAI Responses terminal output_index 0 arrived before output_item.done" {
		t.Fatalf("primitive output element error = %v", err)
	}
}

func TestSessionLifecycleResponseSpread(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ event, want string }{
		{`{"type":"response.failed","response":[1,2]}`, `{"0":1,"1":2,"id":"resp_test"}`},
		{`{"type":"response.failed","response":"ab"}`, `{"0":"a","1":"b","id":"resp_test"}`},
		{`{"type":"response.created","response":[1,2]}`, `{"0":1,"1":2,"id":"resp_test"}`},
		{`{"type":"response.created","response":"ab"}`, `{"0":"a","1":"b","id":"resp_test"}`},
	} {
		committer := newCommitter(&stateStore{}, "resp_test")
		event, _, err := committer.apply(context.Background(), hostedSchema(tc.event))
		mustOK(t, err)
		if got := protocol.JSONText(event.Field("response")); got != tc.want {
			t.Errorf("%s: response = %s, want %s", tc.event, got, tc.want)
		}
	}
}

func TestHostedImageRawNumberMessages(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tool, want string
	}{
		{`{"type":"image_generation","size":1.0}`, "Invalid value: 1.0. Supported values are: '1024x1024', '1024x1536', '1536x1024', 'auto'."},
		{`{"type":"image_generation","size":1e1}`, "Invalid value: 1e1. Supported values are: '1024x1024', '1024x1536', '1536x1024', 'auto'."},
		{`{"type":"image_generation","model":1.0}`, "Invalid value: 1.0. Expected a non-empty model id."},
		{`{"type":"image_generation","partial_images":1e1}`, "Invalid value: 10. Expected an integer <= 3."},
		{`{"type":"image_generation","output_compression":1e3}`, "Invalid value: 1000. Expected an integer <= 100."},
		{`{"type":"image_generation","output_compression":-1.0}`, "Invalid value: -1. Expected an integer >= 0."},
		{`{"type":"image_generation","output_compression":1.50}`, "Invalid value: 1.50. Expected an integer in [0, 100]."},
		{`{"type":"image_generation","output_compression":1e-1}`, "Invalid value: 1e-1. Expected an integer in [0, 100]."},
		{`{"type":"image_generation","output_compression":1e400}`, "Invalid value: 1e400. Expected an integer in [0, 100]."},
		{`{"type":"image_generation","output_compression":1e-400}`, "Invalid value: 1e-400. Expected an integer in [0, 100]."},
	} {
		_, problem, err := validateHostedImageGenerationEntry(hostedSchema(tc.tool), "tools[0]")
		if err != nil || problem == nil || str(problem, "message") != tc.want {
			t.Errorf("%s: problem = %v, err = %v", tc.tool, problem, err)
		}
	}
}

func validRemotePNG() []byte {
	return []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13, 'I', 'H', 'D', 'R', 0, 0, 0, 1, 0, 0, 0, 1}
}

func TestRemoteImageMaterializerValidationOrderAndCaching(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	invalidBig := make([]byte, maxRemoteImageTotalBytes+1)
	fetchedInvalid := false
	m := &remoteMaterializer{
		cache:  map[string]*imageSource{},
		byData: map[*byte]*imageSource{},
		fetch: func(_ context.Context, rawURL string) (c.ExternalImageFetchResult, error) {
			if rawURL == "https://example.com/bad.png" && !fetchedInvalid {
				fetchedInvalid = true
				return c.ExternalImageFetchResult{Type: "success", Data: invalidBig}, nil
			}
			return c.ExternalImageFetchResult{Type: "success", Data: validRemotePNG()}, nil
		},
	}
	bad := &imageSource{wireURL: "https://example.com/bad.png", param: "input[0].content[0].image_url"}
	problem, err := m.materialize(ctx, bad, false)
	if err != nil || problem == nil || str(problem, "message") != invalidRemoteImageMessage {
		t.Fatalf("invalid large image: problem=%v err=%v", problem, err)
	}
	if m.size != 0 {
		t.Fatalf("invalid image accumulated %d bytes", m.size)
	}
	good := &imageSource{wireURL: "https://example.com/good.png", param: "input[0].content[1].image_url"}
	if problem, err := m.materialize(ctx, good, false); err != nil || problem != nil {
		t.Fatalf("valid image after invalid: problem=%v err=%v", problem, err)
	}
	if cached, err := m.cached(good); err != nil || cached.data == nil {
		t.Fatalf("cached valid image = %v, %v", cached, err)
	}

	fetches := 0
	distinct := &remoteMaterializer{
		cache:  map[string]*imageSource{},
		byData: map[*byte]*imageSource{},
		fetch: func(context.Context, string) (c.ExternalImageFetchResult, error) {
			fetches++
			return c.ExternalImageFetchResult{Type: "success", Data: append([]byte(nil), validRemotePNG()...)}, nil
		},
	}
	source := &imageSource{wireURL: "https://example.com/repeat.png", param: "input[0].content[0].image_url"}
	for range 2 {
		if problem, err := distinct.materialize(ctx, source, false); err != nil || problem != nil {
			t.Fatalf("repeat materialize: problem=%v err=%v", problem, err)
		}
	}
	if fetches != 2 || distinct.size != 2*len(validRemotePNG()) {
		t.Fatalf("distinct fetch count=%d size=%d", fetches, distinct.size)
	}

	fetches = 0
	shared := validRemotePNG()
	same := &remoteMaterializer{
		cache:  map[string]*imageSource{},
		byData: map[*byte]*imageSource{},
		fetch: func(context.Context, string) (c.ExternalImageFetchResult, error) {
			fetches++
			return c.ExternalImageFetchResult{Type: "success", Data: shared}, nil
		},
	}
	for range 2 {
		if problem, err := same.materialize(ctx, source, false); err != nil || problem != nil {
			t.Fatalf("same-object materialize: problem=%v err=%v", problem, err)
		}
	}
	if fetches != 2 || same.size != len(shared) {
		t.Fatalf("same-object fetch count=%d size=%d", fetches, same.size)
	}

	oversized := append(append([]byte(nil), validRemotePNG()...), make([]byte, maxRemoteImageTotalBytes)...)
	over := &remoteMaterializer{
		cache:  map[string]*imageSource{},
		byData: map[*byte]*imageSource{},
		fetch: func(context.Context, string) (c.ExternalImageFetchResult, error) {
			return c.ExternalImageFetchResult{Type: "success", Data: oversized}, nil
		},
	}
	if problem, err := over.materialize(ctx, source, false); err != nil || problem == nil {
		t.Fatalf("aggregate too large: problem=%v err=%v", problem, err)
	}
	if over.size != 0 {
		t.Fatalf("aggregate-too-large accumulated %d bytes", over.size)
	}
}

func runAffinityEvents(t *testing.T, events ...*j.Object) ([]*j.Object, error) {
	t.Helper()
	host := p.NewHost(t.Context(), p.HostOptions{})
	defer func() { mustOK(t, host.Close()) }()
	source, err := p.NewStream(&host.Scope, p.StreamOptions{}, func(_ context.Context, _ *p.Scope, yield p.Yield[*j.Object]) error {
		for _, event := range events {
			yield.Ok(event)
		}
		return nil
	})
	mustOK(t, err)
	wrapped, err := wrapAffinity(&p.StageScope{Scope: host.Scope}, source, chatcommon.AffinityEgressOptions{Codec: &fixedAffinityCodec{value: "blob"}})
	mustOK(t, err)
	reader, err := wrapped.Open(host)
	mustOK(t, err)
	var got []*j.Object
	for {
		result, ok, err := reader.Next()
		if err != nil {
			return got, err
		}
		if !ok {
			return got, nil
		}
		if result.Err != nil {
			return got, result.Err
		}
		got = append(got, result.Value)
	}
}

func TestAffinityNonObjectItems(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ event, want string }{
		{`{"type":"response.output_item.added","output_index":0,"item":null}`, "Cannot use 'in' operator to search for 'encrypted_content' in null"},
		{`{"type":"response.output_item.added","output_index":0}`, "Cannot use 'in' operator to search for 'encrypted_content' in undefined"},
		{`{"type":"response.output_item.added","output_index":0,"item":5}`, "Cannot use 'in' operator to search for 'encrypted_content' in 5"},
		{`{"type":"response.output_item.added","output_index":0,"item":"x"}`, "Cannot use 'in' operator to search for 'encrypted_content' in x"},
		{`{"type":"response.output_item.added","output_index":0,"item":true}`, "Cannot use 'in' operator to search for 'encrypted_content' in true"},
		{`{"type":"response.output_item.done","output_index":0,"item":null}`, "Cannot use 'in' operator to search for 'encrypted_content' in null"},
		{`{"type":"response.created","response":{"output":[null]}}`, "Cannot use 'in' operator to search for 'encrypted_content' in null"},
		{`{"type":"response.created","response":{"output":[5]}}`, "Cannot use 'in' operator to search for 'encrypted_content' in 5"},
		{`{"type":"response.completed","response":{"output":[true]}}`, "Cannot use 'in' operator to search for 'encrypted_content' in true"},
		{`{"type":"response.output_item.added","output_index":0,"item":{"type":"agent_message","content":[null]}}`, "Cannot read properties of null (reading 'type')"},
		{`{"type":"response.completed"}`, "Cannot read properties of undefined (reading 'output')"},
		{`{"type":"response.completed","response":null}`, "Cannot read properties of null (reading 'output')"},
		{`{"type":"response.created"}`, "Cannot read properties of undefined (reading 'output')"},
		{`{"type":"response.created","response":null}`, "Cannot read properties of null (reading 'output')"},
		{`{"type":"response.completed","response":5}`, "Cannot read properties of undefined (reading 'map')"},
		{`{"type":"response.created","response":{}}`, "Cannot read properties of undefined (reading 'map')"},
		{`{"type":"response.created","response":{"output":null}}`, "Cannot read properties of null (reading 'map')"},
		{`{"type":"response.created","response":{"output":5}}`, "response.output.map is not a function"},
		{`{"type":"response.created","response":{"output":"x"}}`, "response.output.map is not a function"},
		{`{"type":"response.completed","response":{"output":[]}}`, ""},
		{`{"type":"response.created","response":{"output":[]}}`, ""},
		{`{"type":"response.output_item.added","output_index":0,"item":1.0}`, ""},
	} {
		_, err := runAffinityEvents(t, hostedSchema(tc.event))
		if tc.want == "" {
			if err != nil {
				t.Errorf("%s: unexpected error %v", tc.event, err)
			}
		} else if err == nil || err.Error() != tc.want {
			t.Errorf("%s: error = %v, want %s", tc.event, err, tc.want)
		}
	}
	got, err := runAffinityEvents(t, hostedSchema(`{"type":"response.output_item.added","output_index":0,"item":1.0}`))
	mustOK(t, err)
	if len(got) != 3 || str(got[2], "type") != "response.output_item.added" || protocol.JSONText(got[2].Field("item")) != "1.0" || got[2].Field("output_index") != j.Int(1) {
		t.Fatalf("raw number added event = %s", protocol.JSONText(j.NewArray(got)))
	}
	completed := hostedSchema(`{"type":"response.completed","response":{"output":[[],1.0]}}`)
	got, err = runAffinityEvents(t, completed)
	mustOK(t, err)
	if len(got) != 3 || str(got[2], "type") != "response.completed" {
		t.Fatalf("non-object lifecycle events = %d", len(got))
	}
	output := arr(asObj(got[2].Field("response")), "output")
	if output.Len() != 3 || protocol.JSONText(output.At(1)) != "[]" || protocol.JSONText(output.At(2)) != "1.0" {
		t.Fatalf("non-object lifecycle output = %s", protocol.JSONText(output))
	}
	if str(asObj(output.At(0)), "type") != "reasoning" || str(asObj(output.At(0)), "encrypted_content") != "blob" {
		t.Fatalf("synthetic prefix = %s", protocol.JSONText(output.At(0)))
	}
	writer := newAffinityWriter(chatcommon.AffinityEgressOptions{Codec: &fixedAffinityCodec{value: "blob"}})
	if _, err := writer.ensureCarrier(hostedSchema(`{"id":"x"}`), 0); err == nil || err.Error() != "OpenAI Responses item type undefined cannot carry affinity" {
		t.Errorf("missing type carrier error = %v", err)
	}
	if _, err := writer.ensureCarrier(hostedSchema(`{"type":1.0}`), 0); err == nil || err.Error() != "Cannot convert object to primitive value" {
		t.Errorf("raw type carrier error = %v", err)
	}
}

func TestCollaborationNonObjectItemsAndTools(t *testing.T) {
	t.Parallel()
	r := newClientRestorer("collaboration-optimize", []string{"spawn"})
	for _, tc := range []struct{ event, want string }{
		{`{"type":"response.output_item.added"}`, "Cannot read properties of undefined (reading 'type')"},
		{`{"type":"response.output_item.added","item":null}`, "Cannot read properties of null (reading 'type')"},
		{`{"type":"response.output_item.done"}`, "Cannot read properties of undefined (reading 'type')"},
		{`{"type":"response.created","response":{"output":[null]}}`, "Cannot read properties of null (reading 'type')"},
	} {
		if _, err := r.restore(hostedSchema(tc.event)); err == nil || err.Error() != tc.want {
			t.Errorf("%s: error = %v, want %s", tc.event, err, tc.want)
		}
	}
	for _, item := range []string{"5", `"x"`, "true", "[]", "1.0"} {
		event := hostedSchema(`{"type":"response.output_item.added","output_index":0,"item":` + item + `}`)
		out, err := r.restore(event)
		mustOK(t, err)
		if got := protocol.JSONText(out.Field("item")); got != item {
			t.Errorf("item %s became %s", item, got)
		}
	}
	for _, tc := range []struct{ item, want string }{
		{`{"type":"additional_tools","tools":5}`, "tools.map is not a function"},
		{`{"type":"additional_tools","tools":"x"}`, "tools.map is not a function"},
		{`{"type":"additional_tools","tools":null}`, "Cannot read properties of null (reading 'map')"},
		{`{"type":"additional_tools"}`, "Cannot read properties of undefined (reading 'map')"},
		{`{"type":"tool_search_output","tools":5}`, "tools.map is not a function"},
	} {
		event := hostedSchema(`{"type":"response.output_item.added","item":` + tc.item + `}`)
		if _, err := r.restore(event); err == nil || err.Error() != tc.want {
			t.Errorf("%s: error = %v, want %s", tc.item, err, tc.want)
		}
	}
	out, err := r.restore(hostedSchema(`{"type":"response.output_item.added","item":{"type":"additional_tools","tools":[{"type":"namespace","name":"collaboration-optimize","tools":[{"type":"function","name":"spawn","parameters":{"properties":{"message":{"encrypted":true}}}}]}]}}`))
	mustOK(t, err)
	tools := arr(asObj(out.Field("item")), "tools")
	namespace := asObj(tools.At(0))
	member := asObj(arr(namespace, "tools").At(0))
	message := obj(obj(obj(member, "parameters"), "properties"), "message")
	if str(namespace, "name") != clientNamespace || message == nil || !message.Has("encrypted") {
		t.Fatalf("rewritten response tools = %s", protocol.JSONText(tools))
	}
	project := identityRewrite{clientNamespace, "collaboration-optimize", setOf(nil), nameSet{}}
	for _, tc := range []struct{ item, want string }{
		{`{"type":"tool_search_output","tools":5}`, "tools.map is not a function"},
		{`{"type":"tool_search_output","tools":null}`, "Cannot read properties of null (reading 'map')"},
		{`{"type":"tool_search_output"}`, "Cannot read properties of undefined (reading 'map')"},
	} {
		if _, err := project.projectRequestItem(hostedSchema(tc.item)); err == nil || err.Error() != tc.want {
			t.Errorf("%s: error = %v, want %s", tc.item, err, tc.want)
		}
	}
	projected, err := project.projectRequestItem(hostedSchema(`{"type":"additional_tools","tools":[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent","parameters":{"properties":{"message":{"encrypted":true}}}}]}]}`))
	mustOK(t, err)
	projectedTools := arr(projected, "tools")
	projectedNamespace := asObj(projectedTools.At(0))
	projectedMember := asObj(arr(projectedNamespace, "tools").At(0))
	projectedMessage := obj(obj(obj(projectedMember, "parameters"), "properties"), "message")
	if str(projectedNamespace, "name") != "collaboration-optimize" || projectedMessage == nil || projectedMessage.Has("encrypted") {
		t.Fatalf("projected tools = %s", protocol.JSONText(projectedTools))
	}
	out, err = r.restore(hostedSchema(`{"type":"response.completed","response":{"output":[5,"x",[],1.0]}}`))
	mustOK(t, err)
	response := asObj(out.Field("response"))
	if protocol.JSONText(response.Field("output")) != `[5,"x",[],1.0]` {
		t.Fatalf("lifecycle response = %s", protocol.JSONText(response))
	}
	for _, tc := range []struct{ event, want string }{
		{`{"type":"response.created","response":{"output":[],"tools":5}}`, "tools.map is not a function"},
		{`{"type":"response.completed","response":{"output":[],"tools":"x"}}`, "tools.map is not a function"},
		{`{"type":"response.created","response":{"output":[],"tools":null}}`, ""},
	} {
		out, err := r.restore(hostedSchema(tc.event))
		if tc.want == "" {
			if err != nil {
				t.Errorf("%s: unexpected error %v", tc.event, err)
			} else if got := protocol.JSONText(asObj(out.Field("response")).Field("tools")); got != "null" {
				t.Errorf("%s: tools = %s", tc.event, got)
			}
		} else if err == nil || err.Error() != tc.want {
			t.Errorf("%s: error = %v, want %s", tc.event, err, tc.want)
		}
	}
}

func TestCollaborationRequestNonArrayTools(t *testing.T) {
	t.Parallel()
	models := []string{
		`{"endpoints":{"openaiResponses":{}},"options":{"openaiResponsesCollaboration":"shim"}}`,
		`{"endpoints":{"openaiChatCompletions":{}},"options":{}}`,
	}
	for _, tc := range []struct{ payload, want string }{
		{
			`{"tools":[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]}],"input":[{"type":"additional_tools","tools":5}]}`,
			"(tools2 ?? []) is not iterable",
		},
		{
			`{"tools":null,"input":[{"type":"additional_tools","tools":5}]}`,
			"(tools ?? []).some is not a function",
		},
		{
			`{"tools":5,"input":[{"type":"function_call","name":"spawn_agent","namespace":"collaboration"}]}`,
			"(tools ?? []).some is not a function",
		},
		{
			`{"tools":[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]}],"input":[{"type":"additional_tools","tools":null}]}`,
			"Cannot read properties of null (reading 'map')",
		},
		{
			`{"tools":[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]}],"input":[{"type":"additional_tools","tools":"x"}]}`,
			"tools.map is not a function",
		},
	} {
		for _, model := range models {
			plan, err := rewriteCollaboration(hostedSchema(tc.payload), hostedSchema(model))
			var typeError *j.TypeError
			if plan != nil || err == nil || err.Error() != tc.want || !errors.As(err, &typeError) {
				t.Errorf("%s / %s: plan = %v, err = %v, want TypeError %s", tc.payload, model, plan, err, tc.want)
			}
		}
	}
}

func TestCollaborationNestedNamespaceToolsErrors(t *testing.T) {
	t.Parallel()
	shimModel := hostedSchema(`{"endpoints":{"openaiResponses":{}},"options":{"openaiResponsesCollaboration":"shim"}}`)
	chatModel := hostedSchema(`{"endpoints":{"openaiChatCompletions":{}},"options":{}}`)
	for _, tc := range []struct{ payload, want string }{
		{`{"tools":[{"type":"namespace","name":"collaboration","tools":null}],"input":[]}`, "tool.tools is not iterable"},
		{`{"tools":[{"type":"namespace","name":"collaboration","tools":5}],"input":[]}`, "tool.tools is not iterable"},
		{`{"tools":[{"type":"namespace","name":"collaboration","tools":{"a":1}}],"input":[]}`, "tool.tools is not iterable"},
		{
			`{"tools":[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]}],"input":[{"type":"additional_tools","tools":[{"type":"namespace","name":"collaboration","tools":5}]}]}`,
			"tool.tools is not iterable",
		},
		{
			`{"tools":[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]}],"input":[{"type":"additional_tools","tools":[{"type":"namespace","name":"collaboration","tools":null}]}]}`,
			"tool.tools is not iterable",
		},
	} {
		for _, model := range []*j.Object{shimModel, chatModel} {
			plan, err := rewriteCollaboration(hostedSchema(tc.payload), model)
			if plan != nil || err == nil || err.Error() != tc.want {
				t.Errorf("%s: plan = %v, err = %v, want %s", tc.payload, plan, err, tc.want)
			}
		}
	}
	otherPayload := `{"tools":[{"type":"namespace","name":"other","tools":null},{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]}],"input":[]}`
	if plan, err := rewriteCollaboration(hostedSchema(otherPayload), shimModel); plan != nil || err == nil || err.Error() != "tool.tools is not iterable" {
		t.Errorf("namespaceNames other inline: plan = %v, err = %v", plan, err)
	}
	plan, err := rewriteCollaboration(hostedSchema(otherPayload), chatModel)
	mustOK(t, err)
	if plan == nil {
		t.Fatal("translated collaboration rewrite is nil")
	}
	if got := protocol.JSONText(arr(plan.payload, "tools")); got != `[{"type":"namespace","name":"other","tools":null},{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]}]` {
		t.Fatalf("translated tools = %s", got)
	}

	restorer := newClientRestorer("collaboration", nil)
	for _, tc := range []struct{ event, want string }{
		{`{"type":"response.created","response":{"output":[],"tools":[{"type":"namespace","name":"collaboration","tools":null}]}}`, "Cannot read properties of null (reading 'map')"},
		{`{"type":"response.created","response":{"output":[],"tools":[null]}}`, "Cannot read properties of null (reading 'type')"},
		{`{"type":"response.created","response":{"output":[],"tools":[{"type":"namespace","name":"collaboration","tools":5}]}}`, "tool.tools.map is not a function"},
		{`{"type":"response.output_item.added","output_index":0,"item":{"type":"additional_tools","tools":[{"type":"namespace","name":"collaboration","tools":null}]}}`, "Cannot read properties of null (reading 'map')"},
		{`{"type":"response.output_item.added","output_index":0,"item":{"type":"additional_tools","tools":[null]}}`, "Cannot read properties of null (reading 'type')"},
	} {
		_, err := restorer.restore(hostedSchema(tc.event))
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: error = %v, want %s", tc.event, err, tc.want)
		}
	}
}

func TestCollaborationToolChoiceNullDestructure(t *testing.T) {
	t.Parallel()
	model := hostedSchema(`{"endpoints":{"openaiResponses":{}},"options":{"openaiResponsesCollaboration":"shim"}}`)
	payload := `{"tools":[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]}],"input":[],"tool_choice":{"type":"allowed_tools","tools":[null]}}`
	plan, err := rewriteCollaboration(hostedSchema(payload), model)
	if plan != nil || err == nil || err.Error() != "Cannot destructure property 'name' of 'value' as it is null." {
		t.Fatalf("plan = %v, err = %v", plan, err)
	}
	var typeError *j.TypeError
	if !errors.As(err, &typeError) {
		t.Fatalf("error is %T, want TypeError", err)
	}
}

func TestCollaborationInputNonObjectItems(t *testing.T) {
	t.Parallel()
	model := hostedSchema(`{"endpoints":{"openaiResponses":{}},"options":{"openaiResponsesCollaboration":"shim"}}`)
	tools := `"tools":[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]}]`
	for _, payload := range []string{
		`{"input":[null]}`,
		`{` + tools + `,"input":[null]}`,
	} {
		plan, err := rewriteCollaboration(hostedSchema(payload), model)
		if plan != nil || err == nil || err.Error() != "Cannot read properties of null (reading 'type')" {
			t.Errorf("%s: plan = %v, err = %v", payload, plan, err)
		}
		var typeError *j.TypeError
		if err == nil || !errors.As(err, &typeError) {
			t.Errorf("%s: error is %T, want TypeError", payload, err)
		}
	}
	plan, err := rewriteCollaboration(hostedSchema(`{`+tools+`,"input":[5]}`), model)
	mustOK(t, err)
	if plan == nil || protocol.JSONText(arr(plan.payload, "input")) != `[5]` {
		t.Fatalf("input [5] plan = %v", plan)
	}
}

func TestCollaborationToolChoiceNonIterableTools(t *testing.T) {
	t.Parallel()
	model := hostedSchema(`{"endpoints":{"openaiResponses":{}},"options":{"openaiResponsesCollaboration":"shim"}}`)
	base := `"tools":[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]}],"input":[]`
	for _, tools := range []string{"5", "null", "", `{"a":1}`, "true"} {
		choice := `"tool_choice":{"type":"allowed_tools"`
		if tools != "" {
			choice += `,"tools":` + tools
		}
		choice += "}"
		plan, err := rewriteCollaboration(hostedSchema(`{`+base+`,`+choice+`}`), model)
		if plan != nil || err == nil || err.Error() != "choice.tools is not iterable" {
			t.Errorf("tools %q: plan = %v, err = %v", tools, plan, err)
		}
	}
	plan, err := rewriteCollaboration(hostedSchema(`{`+base+`,"tool_choice":{"type":"allowed_tools","tools":"x"}}`), model)
	mustOK(t, err)
	if plan == nil || protocol.JSONText(obj(plan.payload, "tool_choice").Field("tools")) != `"x"` {
		t.Fatalf("string choice tools plan = %v", plan)
	}
}

func TestCollaborationInputNonArray(t *testing.T) {
	t.Parallel()
	models := []string{
		`{"endpoints":{"openaiResponses":{}},"options":{"openaiResponsesCollaboration":"shim"}}`,
		`{"endpoints":{"openaiChatCompletions":{}},"options":{}}`,
	}
	for _, tc := range []struct{ payload, want string }{
		{`{}`, "Cannot read properties of undefined (reading 'flatMap')"},
		{`{"input":null}`, "Cannot read properties of null (reading 'flatMap')"},
		{`{"input":5}`, "payload.input.flatMap is not a function or its return value is not iterable"},
		{`{"input":"ab"}`, "payload.input.flatMap is not a function or its return value is not iterable"},
		{`{"input":true}`, "payload.input.flatMap is not a function or its return value is not iterable"},
		{`{"input":{"0":"x"}}`, "payload.input.flatMap is not a function or its return value is not iterable"},
	} {
		for _, model := range models {
			plan, err := rewriteCollaboration(hostedSchema(tc.payload), hostedSchema(model))
			if plan != nil || err == nil || err.Error() != tc.want {
				t.Errorf("%s / %s: plan = %v, err = %v, want %s", tc.payload, model, plan, err, tc.want)
			}
		}
	}
}

func TestWSInterruptedResponsePreservesObject(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		host := p.NewHost(t.Context(), p.HostOptions{})
		defer func() { mustOK(t, host.Close()) }()
		release := make(chan struct{})
		stream, err := p.NewStream(&host.Scope, p.StreamOptions{}, func(_ context.Context, _ *p.Scope, yield p.Yield[*j.Object]) error {
			yield.Ok(hostedSchema(`{"type":"response.created","response":{"id":"resp_up","object":"custom","model":"m","status":"in_progress","output":[]}}`))
			<-release
			return nil
		})
		mustOK(t, err)
		reader, err := stream.Open(host)
		mustOK(t, err)
		defer func() { mustOK(t, reader.Discard()) }()
		var sent []*j.Object
		ws := c.WebSocketSessionContext{Scope: &p.StageScope{Scope: host.Scope}, Emit: func(m httpx.Message) bool {
			value, err := j.Parse(c.WebSocketMessageText(m))
			if err != nil {
				t.Error(err)
				return false
			}
			sent = append(sent, value.(*j.Object))
			return true
		}}
		active := &activeTurn{id: "resp_test", created: true, interrupts: make(chan *string)}
		turn := &wsTurn{wsSession: &wsSession{ws: ws}, activeTurn: active, host: host, reader: reader, committer: newCommitter(&stateStore{}, active.id), frame: createFrame{model: "m"}}
		callbacks := make(chan core.InterruptCallbacks, 1)
		defer turn.controller.Register(func(cb core.InterruptCallbacks) { callbacks <- cb })()
		d := &delivery{wsTurn: turn}
		d.control.init(d)
		done := make(chan error, 1)
		go func() { done <- d.consume() }()
		synctest.Wait()
		active.interrupts <- nil
		synctest.Wait()
		cb := <-callbacks
		cb.OnAccepted()
		synctest.Wait()
		close(release)
		mustOK(t, <-done)
		if len(sent) != 3 || str(sent[3-1], "type") != "response.incomplete" {
			frames := make([]any, len(sent))
			for i, event := range sent {
				frames[i] = event
			}
			t.Fatalf("sent frames = %s", protocol.JSONText(j.NewArray(frames...)))
		}
		if got := str(obj(sent[2], "response"), "object"); got != "custom" {
			t.Fatalf("interrupted response object = %q", got)
		}
	})
}

func TestCompactionNonObjectUsage(t *testing.T) {
	t.Parallel()
	const defaults = `{"input_tokens_details":{"cached_tokens":0},"output_tokens_details":{"reasoning_tokens":0}}`
	out, err := completeCompaction(hostedSchema(`{"id":"cmp","usage":5}`), 123)
	mustOK(t, err)
	if got := protocol.JSONText(out.Field("usage")); got != defaults {
		t.Fatalf("compaction usage = %s", got)
	}
	if _, err := completeCompaction(hostedSchema(`{"id":"cmp","usage":null}`), 123); err == nil {
		t.Fatal("null usage did not fail")
	}
	if got := protocol.JSONText(completeUsage(5)); got != defaults {
		t.Fatalf("completeUsage(5) = %s", got)
	}
	resource, resourceErr := completeResource(hostedSchema(`{"usage":5}`), resourceSources{}, false, time.Unix(0, 0))
	mustOK(t, resourceErr)
	if got := protocol.JSONText(resource.Field("usage")); got != defaults {
		t.Fatalf("resource usage = %s", got)
	}
	resource, resourceErr = completeResource(hostedSchema(`{"usage":null}`), resourceSources{}, false, time.Unix(0, 0))
	mustOK(t, resourceErr)
	if resource.Field("usage") != nil {
		t.Fatalf("resource null usage = %s", protocol.JSONText(resource))
	}
}

func TestUsageRawAliasMalformedEventAndLargeSum(t *testing.T) {
	t.Parallel()
	usage := hostedSchema(`{"input_tokens":2,"output_tokens":3,"input_tokens_details":{"cache_creation_input_tokens":1.0}}`)
	normalized, err := normalizeUsage(usage, false, "up/model", "auto")
	mustOK(t, err)
	details := obj(normalized, "input_tokens_details")
	if details.Has("cache_creation_input_tokens") {
		t.Fatalf("cache_creation_input_tokens survived: %s", protocol.JSONText(details))
	}
	if got := protocol.JSONText(details.Field("cache_write_tokens")); got != "1" {
		t.Fatalf("cache_write_tokens = %s", got)
	}
	event := hostedSchema(`{"type":"response.completed","response":null}`)
	_, err = rewriteUsage(event, false, "up/model", "auto")
	var typeError *j.TypeError
	if !errors.As(err, &typeError) || err.Error() != "Cannot read properties of null (reading 'usage')" {
		t.Fatalf("malformed response error = %v", err)
	}
	for _, text := range []string{
		`{"type":"response.completed"}`,
		`{"type":"response.completed","response":{"usage":null}}`,
		`{"type":"response.completed","response":5}`,
	} {
		ev := hostedSchema(text)
		out, err := rewriteUsage(ev, false, "up/model", "auto")
		if err != nil || out != ev {
			t.Errorf("%s: out=%v err=%v", text, out, err)
		}
	}
	left := hostedSchema(`{"input_tokens":9007199254740991,"output_tokens":0,"total_tokens":9007199254740991}`)
	right := hostedSchema(`{"input_tokens":2,"output_tokens":0,"total_tokens":2}`)
	sum, err := SumUsage(left, right)
	mustOK(t, err)
	if got := protocol.JSONText(sum.Field("input_tokens")); got != "9007199254740992" {
		t.Fatalf("input_tokens sum = %s", got)
	}
	if got := protocol.JSONText(sum.Field("total_tokens")); got != "9007199254740992" {
		t.Fatalf("total_tokens sum = %s", got)
	}
}

func TestStoreErrorMessages(t *testing.T) {
	t.Parallel()
	store := &stateStore{loaded: map[string]*storedItem{}}
	for _, tc := range []struct {
		item, want string
		typeError  bool
	}{
		{`{"type":"item_reference"}`, "Cannot stage unresolved OpenAI Responses item_reference id=undefined", false},
		{`{"type":"item_reference","id":1.0}`, "Cannot convert object to primitive value", true},
	} {
		err := store.stageInputItem(hostedSchema(tc.item))
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: error = %v, want %s", tc.item, err, tc.want)
			continue
		}
		var typeError *j.TypeError
		if errors.As(err, &typeError) != tc.typeError {
			t.Errorf("%s: TypeError = %v, want %v", tc.item, errors.As(err, &typeError), tc.typeError)
		}
	}
	for _, tc := range []struct{ item, want string }{
		{`{}`, "OpenAI Responses undefined output has no id"},
		{`{"type":null}`, "OpenAI Responses null output has no id"},
		{`{"type":5}`, "OpenAI Responses 5 output has no id"},
		{`{"type":true}`, "OpenAI Responses true output has no id"},
		{`{"type":["a"]}`, "OpenAI Responses a output has no id"},
		{`{"type":[]}`, "OpenAI Responses  output has no id"},
		{`{"type":{}}`, "OpenAI Responses [object Object] output has no id"},
		{`{"type":1.0}`, "Cannot convert object to primitive value"},
	} {
		_, err := store.persistOutputItem(context.Background(), hostedSchema(tc.item))
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: error = %v, want %s", tc.item, err, tc.want)
			continue
		}
		var typeError *j.TypeError
		if !errors.As(err, &typeError) {
			t.Errorf("%s: error %T, want TypeError", tc.item, err)
		}
	}
	if !strings.Contains(missingCompactionUsage().Error(), "requires it") {
		t.Fatal("missing compaction usage message changed")
	}
}

func TestWebSearchDomainWhitespace(t *testing.T) {
	t.Parallel()
	for _, domain := range []string{" example.com", "example.com ", " example.com "} {
		if got := validateDomainListEntry(domain); got != "Invalid domain '"+domain+"'" {
			t.Errorf("%q: got %q", domain, got)
		}
		problem := validateHostedEntry(hostedSchema(`{"type":"web_search","filters":{"allowed_domains":["` + domain + `"]}}`))
		if problem == nil || str(problem, "message") != "Invalid domain '"+domain+"'" {
			t.Errorf("%q: hosted problem = %v", domain, problem)
		}
	}
	if got := validateDomainListEntry("example.com"); got != "" {
		t.Errorf("valid domain: got %q", got)
	}
}

func TestSumUsageNonObjectDetails(t *testing.T) {
	t.Parallel()
	for _, details := range []string{"1.0", "5", `"x"`, `["a"]`, "[]", "false", "true"} {
		left := hostedSchema(`{"input_tokens":1,"output_tokens":1,"input_tokens_details":` + details + `}`)
		right := hostedSchema(`{"input_tokens":1,"output_tokens":1}`)
		sum, err := SumUsage(left, right)
		mustOK(t, err)
		want := `{"input_tokens":2,"output_tokens":2,"input_tokens_details":{"cached_tokens":0}}`
		if got := protocol.JSONText(sum); got != want {
			t.Errorf("details %s: got %s", details, got)
		}
	}
	for _, details := range []string{"null"} {
		left := hostedSchema(`{"input_tokens":1,"output_tokens":1,"input_tokens_details":` + details + `}`)
		right := hostedSchema(`{"input_tokens":1,"output_tokens":1}`)
		sum, err := SumUsage(left, right)
		mustOK(t, err)
		if got := protocol.JSONText(sum); got != `{"input_tokens":2,"output_tokens":2}` {
			t.Errorf("details %s: got %s", details, got)
		}
	}
}

func TestExpandImageGenerationCallID(t *testing.T) {
	t.Parallel()
	if _, err := expandImageGenerationCall(hostedSchema(`{"type":"image_generation_call","id":null}`), nil); err == nil || err.Error() != "Cannot read properties of null (reading 'length')" {
		t.Fatalf("null id error = %v", err)
	} else {
		var typeError *j.TypeError
		if !errors.As(err, &typeError) {
			t.Fatalf("null id error %T, want TypeError", err)
		}
	}
	call, err := expandImageGenerationCall(hostedSchema(`{"type":"image_generation_call","id":["a"]}`), nil)
	mustOK(t, err)
	if call.callID != "cc_from_a" || call.arguments != `{"prompt":""}` || call.output != `{"ok":true,"status":"completed","id":["a"]}` {
		t.Fatalf("array id call = %+v", call)
	}
	call, err = expandImageGenerationCall(hostedSchema(`{"type":"image_generation_call","id":5}`), nil)
	mustOK(t, err)
	if !strings.HasPrefix(call.callID, "cc_from_ig_") || !strings.Contains(call.output, `"status":"completed"`) {
		t.Fatalf("non-string id call = %+v", call)
	}
	for _, tc := range []struct{ id, callID string }{
		{`{"length":"0x10"}`, "cc_from_[object Object]"},
		{`{"length":["1"]}`, "cc_from_[object Object]"},
		{`{"length":"0x0"}`, ""},
		{`{"length":"abc"}`, ""},
		{`{"length":[]}`, ""},
		{`{"length":true}`, "cc_from_[object Object]"},
		{`["1"]`, "cc_from_1"},
	} {
		call, err := expandImageGenerationCall(hostedSchema(`{"type":"image_generation_call","id":`+tc.id+`}`), nil)
		mustOK(t, err)
		if tc.callID == "" {
			if !strings.HasPrefix(call.callID, "cc_from_ig_") {
				t.Errorf("id %s: callID = %s, want synthesized", tc.id, call.callID)
			}
			continue
		}
		wantOutput := `{"ok":true,"status":"completed","id":` + tc.id + `}`
		if call.callID != tc.callID || call.output != wantOutput {
			t.Errorf("id %s: call = %+v, want callID %s output %s", tc.id, call, tc.callID, wantOutput)
		}
	}
	_, err = expandImageGenerationCall(hostedSchema(`{"type":"image_generation_call","id":{"length":1.0}}`), nil)
	if err == nil || err.Error() != "Cannot convert object to primitive value" {
		t.Fatalf("raw length error = %v", err)
	}
}

func TestWSObserveAddedItemIDValues(t *testing.T) {
	t.Parallel()
	host := p.NewHost(t.Context(), p.HostOptions{})
	defer func() { mustOK(t, host.Close()) }()
	ws := c.WebSocketSessionContext{Scope: &p.StageScope{Scope: host.Scope}, Emit: func(httpx.Message) bool { return true }}
	turn := &wsTurn{wsSession: &wsSession{ws: ws}, activeTurn: &activeTurn{id: "resp_test", interrupts: make(chan *string)}, committer: newCommitter(&stateStore{}, "resp_test")}
	d := &delivery{wsTurn: turn, pending: map[int64]string{}, done: map[int64]*j.Object{}}
	if err := d.observe(hostedSchema(`{"type":"response.output_item.added","output_index":1,"item":{"type":"reasoning","id":5}}`)); err != nil {
		t.Fatal(err)
	}
	if len(d.pending) != 0 {
		t.Fatalf("non-string id was pending: %#v", d.pending)
	}
	if err := d.observe(hostedSchema(`{"type":"response.output_item.added","output_index":1,"item":5}`)); err != nil {
		t.Fatal(err)
	}
	if len(d.pending) != 0 {
		t.Fatalf("primitive item was pending: %#v", d.pending)
	}
	for _, tc := range []struct{ event, want string }{
		{`{"type":"response.output_item.added","output_index":1,"item":null}`, "Cannot read properties of null (reading 'type')"},
		{`{"type":"response.output_item.added","output_index":1}`, "Cannot read properties of undefined (reading 'type')"},
	} {
		if err := d.observe(hostedSchema(tc.event)); err == nil || err.Error() != tc.want {
			t.Errorf("%s: error = %v, want %s", tc.event, err, tc.want)
		}
	}
}
