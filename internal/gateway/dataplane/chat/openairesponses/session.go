package openairesponses

import (
	"context"
	"fmt"
	"maps"
	"slices"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	api "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type sessionFailure struct {
	status  int
	details *j.Object
}

func describeSessionError(previous bool, id string) *sessionFailure {
	status := 404
	message := fmt.Sprintf("Item with id '%s' not found.", id)
	param := "input"
	var code any
	if previous {
		status = 400
		message = fmt.Sprintf("Previous response with id '%s' not found.", id)
		param = "previous_response_id"
		code = "previous_response_not_found"
	}
	return &sessionFailure{status, j.NewObject(j.M("message", message), j.M("type", "invalid_request_error"), j.M("param", param), j.M("code", code))}
}
func (f *sessionFailure) operationError() core.OperationResult {
	return c.ProtocolError(f.status, j.NewObject(j.M("error", f.details)), nil)
}
func expandPrevious(ctx context.Context, payload *j.Object, s *stateStore) (*j.Object, *sessionFailure, error) {
	raw := payload.Field("previous_response_id")
	if nullish(raw) {
		return payload, nil, nil
	}
	id, err := protocol.ToString(raw)
	if err != nil {
		return nil, nil, err
	}
	row, err := s.loadSnapshot(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if row == nil {
		return nil, describeSessionError(true, id), nil
	}
	input := j.NewArray()
	for _, k := range row.ItemIDStrings() {
		input.Append(j.NewObject(j.M("type", "item_reference"), j.M("id", k)))
	}
	input.Append(arr(payload, "input").Items()...)
	out := without(payload, "previous_response_id")
	out.Set("input", input)
	return out, nil, nil
}
func hydrate(payload *j.Object, s *stateStore) (*j.Object, *sessionFailure) {
	var failure *sessionFailure
	out := mapInput(payload, func(item *j.Object) *j.Object {
		id := itemID(item)
		if id == "" || failure != nil {
			return item
		}
		if stored := s.getItemByID(id); stored != nil {
			return stored
		}
		if item.Field("type") == "item_reference" {
			failure = describeSessionError(false, id)
		}
		return item
	})
	return out, failure
}

type sessionInput struct {
	store   *stateStore
	payload *j.Object
}

func resolveSessionInput(ctx context.Context, payload *j.Object, services *c.GatewayServices, memory *sessionMemory, expired func(j.Value) bool) (sessionInput, *sessionFailure, error) {
	s, err := createStore(ctx, services, memory, payload.Field("store"))
	if err != nil {
		return sessionInput{}, nil, err
	}
	s.hasExpiredBlobs = expired
	orig := arr(payload, "input")
	expanded, failure, err := expandPrevious(ctx, payload, s)
	if err != nil {
		return sessionInput{}, nil, err
	}
	if failure == nil {
		if err = s.loadInputItems(ctx, arr(expanded, "input"), orig); err != nil {
			return sessionInput{}, nil, err
		}
		expanded, failure = hydrate(expanded, s)
	}
	if failure != nil {
		if services.Dump != nil {
			services.Dump.Error("gateway")
		}
		return sessionInput{}, failure, nil
	}
	if err = s.stageInputItems(orig); err != nil {
		return sessionInput{}, nil, err
	}
	return sessionInput{s, expanded}, nil, nil
}
func requireMessageID(item any) error {
	typ, err := jsProperty(item, "type")
	if err != nil {
		return err
	}
	if typ == "message" && itemIDValue(item) == "" {
		return j.TypeErrorf("OpenAI Responses message output has no id")
	}
	return nil
}

func validateNormalOutput(response any) ([]any, error) {
	raw, err := jsProperty(response, "output")
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, j.TypeErrorf("Cannot read properties of null (reading 'forEach')")
	}
	if raw == j.Undefined {
		return nil, j.TypeErrorf("Cannot read properties of undefined (reading 'forEach')")
	}
	output, ok := raw.(*j.Array)
	if !ok {
		return nil, j.TypeErrorf("response.output.forEach is not a function")
	}
	items := output.Items()
	for _, item := range items {
		if err := requireMessageID(item); err != nil {
			return nil, err
		}
	}
	return items, nil
}

type committer struct {
	store              *stateStore
	responseID         string
	finalized          map[int64]string
	replace, committed bool
}

func newCommitter(s *stateStore, id string) *committer {
	return &committer{store: s, responseID: id, finalized: map[int64]string{}}
}
func (t *committer) persistDone(ctx context.Context, item any, index int64) error {
	if err := requireMessageID(item); err != nil {
		return err
	}
	if !t.store.writesState() {
		return nil
	}
	object, _ := item.(*j.Object)
	t.replace = t.replace || api.IsCompactionItem(object)
	if _, ok := t.finalized[index]; ok {
		return nil
	}
	id, err := t.store.persistOutputItem(ctx, object)
	if err != nil {
		return err
	}
	t.finalized[index] = id
	return nil
}
func (t *committer) commitNormal(ctx context.Context, response any) error {
	items, err := validateNormalOutput(response)
	if err != nil {
		return err
	}
	if t.committed || !t.store.writesState() {
		return nil
	}
	ids := map[string]bool{}
	for _, id := range t.finalized {
		ids[id] = true
	}
	for i, v := range items {
		if _, ok := t.finalized[int64(i)]; !ok && !ids[itemIDValue(v)] {
			return j.TypeErrorf("OpenAI Responses terminal output_index %d arrived before output_item.done", i)
		}
	}
	return t.commit(ctx)
}
func (t *committer) commit(ctx context.Context) error {
	if t.committed || !t.store.writesState() {
		return nil
	}
	t.committed = true
	var ids []string
	for _, index := range slices.Sorted(maps.Keys(t.finalized)) {
		ids = append(ids, t.finalized[index])
	}
	return t.store.commitSnapshot(ctx, t.responseID, t.replace, ids)
}
func sessionLifecycle(typ string) bool {
	return lifecycle(typ) || typ == "response.output_item.added" || typ == "response.output_item.done" || typ == "response.output_item.interrupted"
}
func outputIndex(e *j.Object) (int64, error) {
	return j.RequireNonNegativeSafeInteger(e.Field("output_index"), "OpenAI Responses output_index")
}
func (t *committer) apply(ctx context.Context, e *j.Object) (*j.Object, bool, error) {
	typ := str(e, "type")
	if !sessionLifecycle(typ) {
		return e, false, nil
	}
	switch typ {
	case "response.output_item.added":
		return e, false, requireMessageID(e.Field("item"))
	case "response.output_item.done":
		i, err := outputIndex(e)
		if err != nil {
			return nil, false, err
		}
		return e, false, t.persistDone(ctx, e.Field("item"), i)
	case "response.output_item.interrupted":
		return with(e, "response_id", t.responseID), false, nil
	case "response.completed", "response.incomplete":
		if err := t.commitNormal(ctx, e.Field("response")); err != nil {
			return nil, false, err
		}
	}
	response, ok := jsvalue.OwnProperties(e.Field("response"))
	if !ok {
		response = j.NewObject()
	}
	return with(e, "response", with(response, "id", t.responseID)), api.IsTerminalEvent(e), nil
}
func wrapSession(scope *p.StageScope, source chat.EventStream, s *stateStore, id string) (chat.EventStream, error) {
	var t *committer
	terminal := false
	return p.TransformStream(scope, source, func(e *j.Object, out *p.Emitter[*j.Object]) error {
		if terminal {
			return nil
		}
		if t == nil {
			t = newCommitter(s, id)
		}
		event, end, err := t.apply(scope.Context(), e)
		if err != nil {
			return err
		}
		terminal = end
		out.Emit(event)
		return nil
	})
}

var manageSessionStage = p.MustStep(p.StepDef{Name: baseName + ":manage-session", Request: p.Edge{Needs: payloadSpec, Provides: payloadSpec}, Response: responseEdge, ShortCircuit: c.GatewayCoreResponse,
	Execute: func(ctx context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		input, failure, err := resolveSessionInput(ctx, core.ObjectPayload.Get(req), p.ServicesOf[*c.GatewayServices](s), nil, nil)
		if err != nil {
			return p.Record{}, err
		}
		if failure != nil {
			return p.NewRecord(core.Response.Of(failure.operationError())), nil
		}
		return nextStream(s, req.With(core.ObjectPayload.Of(input.payload)), func(stream chat.EventStream) (chat.EventStream, error) {
			return wrapSession(&s.StageScope, stream, input.store, CreateResponseID())
		})
	}})
