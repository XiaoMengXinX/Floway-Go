package openairesponses

import (
	"context"
	"errors"
	"fmt"
	"strings"

	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const (
	clientNamespace       = "collaboration"
	upstreamNamespaceBase = "collaboration-optimize"
)

var messageActions = map[string]bool{"spawn_agent": true, "send_message": true, "followup_task": true}

type nameSet map[string]bool

func toolInventories(payload *j.Object) ([]any, error) {
	inventories := []any{payload.Field("tools")}
	input := payload.Field("input")
	if input == nil {
		return nil, j.TypeErrorf("Cannot read properties of null (reading 'flatMap')")
	}
	if input == j.Undefined {
		return nil, j.TypeErrorf("Cannot read properties of undefined (reading 'flatMap')")
	}
	items, ok := input.(*j.Array)
	if !ok {
		return nil, j.TypeErrorf("payload.input.flatMap is not a function or its return value is not iterable")
	}
	for _, v := range items.All() {
		typ, err := jsProperty(v, "type")
		if err != nil {
			return nil, err
		}
		if typ != "additional_tools" && typ != "tool_search_output" {
			continue
		}
		o, _ := v.(*j.Object)
		inventories = append(inventories, o.Field("tools"))
	}
	return inventories, nil
}
func isCall(o *j.Object) bool {
	return o.Field("type") == "function_call" || o.Field("type") == "custom_tool_call"
}
func inventoryItems(value any) (*j.Array, error) {
	if nullish(value) || j.IsText(value) {
		return nil, nil
	}
	if items, ok := value.(*j.Array); ok {
		return items, nil
	}
	return nil, j.TypeErrorf("(tools2 ?? []) is not iterable")
}
func hasCollaborationNamespace(payload *j.Object) (bool, error) {
	inventories, err := toolInventories(payload)
	if err != nil {
		return false, err
	}
	for _, value := range inventories {
		if nullish(value) {
			continue
		}
		tools, ok := value.(*j.Array)
		if !ok {
			return false, j.TypeErrorf("(tools ?? []).some is not a function")
		}
		for _, v := range tools.All() {
			typ, err := jsProperty(v, "type")
			if err != nil {
				return false, err
			}
			if typ != "namespace" {
				continue
			}
			name, err := jsProperty(v, "name")
			if err != nil {
				return false, err
			}
			if name == clientNamespace {
				return true, nil
			}
		}
	}
	for _, v := range arr(payload, "input").All() {
		typ, err := jsProperty(v, "type")
		if err != nil {
			return false, err
		}
		if typ != "function_call" && typ != "custom_tool_call" {
			continue
		}
		namespace, err := jsProperty(v, "namespace")
		if err != nil {
			return false, err
		}
		if namespace == clientNamespace {
			return true, nil
		}
	}
	return false, nil
}
func collaborationNames(payload *j.Object) ([]string, nameSet, bool, error) {
	found, err := hasCollaborationNamespace(payload)
	if err != nil || !found {
		return nil, nil, false, err
	}
	seen := nameSet{}
	flat := nameSet{}
	var names []string
	add := func(v any) error {
		name, err := jsProperty(v, "name")
		if err != nil {
			return err
		}
		n, ok := name.(string)
		if !ok || seen[n] {
			return nil
		}
		seen[n] = true
		names = append(names, n)
		return nil
	}
	inventories, err := toolInventories(payload)
	if err != nil {
		return nil, nil, false, err
	}
	for _, value := range inventories {
		inventory, err := inventoryItems(value)
		if err != nil {
			return nil, nil, false, err
		}
		for _, v := range inventory.All() {
			typ, err := jsProperty(v, "type")
			if err != nil {
				return nil, nil, false, err
			}
			if typ == "function" || typ == "custom" {
				name, err := jsProperty(v, "name")
				if err != nil {
					return nil, nil, false, err
				}
				if n, ok := name.(string); ok {
					flat[n] = true
				}
			}
			if typ != "namespace" {
				continue
			}
			name, err := jsProperty(v, "name")
			if err != nil {
				return nil, nil, false, err
			}
			if name != clientNamespace {
				continue
			}
			tool, _ := v.(*j.Object)
			members, err := namespaceMembers(tool)
			if err != nil {
				return nil, nil, false, err
			}
			for _, m := range members.All() {
				if err := add(m); err != nil {
					return nil, nil, false, err
				}
			}
		}
	}
	for _, v := range arr(payload, "input").All() {
		typ, err := jsProperty(v, "type")
		if err != nil {
			return nil, nil, false, err
		}
		if typ != "function_call" && typ != "custom_tool_call" {
			continue
		}
		namespace, err := jsProperty(v, "namespace")
		if err != nil {
			return nil, nil, false, err
		}
		if namespace == clientNamespace {
			if err := add(v); err != nil {
				return nil, nil, false, err
			}
		}
	}
	return names, flat, true, nil
}
func namespaceNames(payload *j.Object) (nameSet, error) {
	occupied := nameSet{}
	add := func(v any) error {
		if v == nil {
			return j.TypeErrorf("Cannot destructure property 'name' of 'value' as it is null.")
		}
		if v == j.Undefined {
			return j.TypeErrorf("Cannot destructure property 'name' of 'value' as it is undefined.")
		}
		name, err := jsProperty(v, "name")
		if err != nil {
			return err
		}
		if n, ok := name.(string); ok {
			occupied[n] = true
			prefix, _, _ := strings.Cut(n, ".")
			prefix, _, _ = strings.Cut(prefix, "__")
			occupied[prefix] = true
		}
		namespace, err := jsProperty(v, "namespace")
		if err != nil {
			return err
		}
		if ns, ok := namespace.(string); ok {
			occupied[ns] = true
		}
		return nil
	}
	inventories, err := toolInventories(payload)
	if err != nil {
		return nil, err
	}
	for _, value := range inventories {
		inv, err := inventoryItems(value)
		if err != nil {
			return nil, err
		}
		for _, v := range inv.All() {
			if err := add(v); err != nil {
				return nil, err
			}
			typ, err := jsProperty(v, "type")
			if err != nil {
				return nil, err
			}
			if typ == "namespace" {
				tool, _ := v.(*j.Object)
				members, err := namespaceMembers(tool)
				if err != nil {
					return nil, err
				}
				for _, member := range members.All() {
					if err := add(member); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	for _, v := range arr(payload, "input").All() {
		typ, err := jsProperty(v, "type")
		if err != nil {
			return nil, err
		}
		if typ != "function_call" && typ != "custom_tool_call" {
			continue
		}
		if err := add(v); err != nil {
			return nil, err
		}
	}
	choice := obj(payload, "tool_choice")
	if choice != nil {
		if err := add(choice); err != nil {
			return nil, err
		}
		if choice.Field("type") == "allowed_tools" {
			tools := choice.Field("tools")
			if members, ok := tools.(*j.Array); ok {
				for _, v := range members.All() {
					if err := add(v); err != nil {
						return nil, err
					}
				}
			} else if !j.IsText(tools) {
				return nil, j.TypeErrorf("choice.tools is not iterable")
			}
		}
	}
	return occupied, nil
}
func namespaceMembers(tool *j.Object) (*j.Array, error) {
	tools := tool.Field("tools")
	if members, ok := tools.(*j.Array); ok {
		return members, nil
	}
	if j.IsText(tools) {
		return nil, nil
	}
	return nil, j.TypeErrorf("tool.tools is not iterable")
}
func upstreamNamespace(occupied nameSet) (string, error) {
	for i := 1; i <= 1000; i++ {
		n := upstreamNamespaceBase
		if i > 1 {
			n = fmt.Sprintf("%s-%d", n, i)
		}
		if !occupied[n] {
			return n, nil
		}
	}
	return "", errors.New("Unable to resolve a free collaboration namespace within 1000 attempts")
}
func stripMessageEncryption(value any) (any, bool, error) {
	typ, err := jsProperty(value, "type")
	if err != nil {
		return nil, false, err
	}
	if typ != "function" {
		return value, false, nil
	}
	tool, ok := value.(*j.Object)
	if !ok {
		return value, false, nil
	}
	name, err := jsProperty(value, "name")
	if err != nil {
		return nil, false, err
	}
	if n, ok := name.(string); !ok || !messageActions[n] {
		return value, false, nil
	}
	params := obj(tool, "parameters")
	props := obj(params, "properties")
	msg := obj(props, "message")
	if msg == nil {
		return value, false, nil
	}
	return with(tool, "parameters", with(params, "properties", with(props, "message", without(msg, "encrypted")))), true, nil
}
func rewriteMembers(members *j.Array) (*j.Array, error) {
	var out *j.Array
	for i, value := range members.All() {
		rewritten, changed, err := stripMessageEncryption(value)
		if err != nil {
			return nil, err
		}
		if changed {
			if out == nil {
				out = members.ShallowCopy()
			}
			out.Set(i, rewritten)
		}
	}
	if out == nil {
		return members, nil
	}
	return out, nil
}
func rewriteTools(tools *j.Array, from, to string) (*j.Array, error) {
	var out *j.Array
	for i, value := range tools.All() {
		typ, err := jsProperty(value, "type")
		if err != nil {
			return nil, err
		}
		if typ != "namespace" {
			continue
		}
		name, err := jsProperty(value, "name")
		if err != nil {
			return nil, err
		}
		if name != from {
			continue
		}
		tool, ok := value.(*j.Object)
		if !ok {
			continue
		}
		rewritten := with(tool, "name", to)
		if from == clientNamespace {
			membersValue := tool.Field("tools")
			switch {
			case membersValue == nil:
				return nil, j.TypeErrorf("Cannot read properties of null (reading 'map')")
			case membersValue == j.Undefined:
				return nil, j.TypeErrorf("Cannot read properties of undefined (reading 'map')")
			}
			members, ok := membersValue.(*j.Array)
			if !ok {
				return nil, j.TypeErrorf("tool.tools.map is not a function")
			}
			stripped, err := rewriteMembers(members)
			if err != nil {
				return nil, err
			}
			rewritten.Set("tools", stripped)
		}
		if out == nil {
			out = tools.ShallowCopy()
		}
		out.Set(i, rewritten)
	}
	if out == nil {
		return tools, nil
	}
	return out, nil
}
func rewriteToolsValue(value any, from, to string) (*j.Array, error) {
	switch {
	case value == nil:
		return nil, j.TypeErrorf("Cannot read properties of null (reading 'map')")
	case value == j.Undefined:
		return nil, j.TypeErrorf("Cannot read properties of undefined (reading 'map')")
	}
	tools, ok := value.(*j.Array)
	if !ok {
		return nil, j.TypeErrorf("tools.map is not a function")
	}
	return rewriteTools(tools, from, to)
}

type identityRewrite struct {
	from, to    string
	names, flat nameSet
}

func (r identityRewrite) rewriteIdentity(o *j.Object) *j.Object {
	ns := o.Field("namespace")
	if !nullish(ns) && ns != r.from {
		return o
	}
	n, ok := o.String("name")
	if !ok {
		return o
	}
	if ns == r.from && r.names[n] {
		return with(o, "namespace", r.to)
	}
	if nullish(ns) && r.flat[n] {
		return o
	}
	for _, sep := range []string{".", "__"} {
		if tail, ok := strings.CutPrefix(n, r.from+sep); ok && r.names[tail] {
			out := with(o, "namespace", r.to)
			out.Set("name", tail)
			return out
		}
	}
	if ns == r.from {
		return with(o, "namespace", r.to)
	}
	return o
}
func (r identityRewrite) rewriteToolChoice(choice any) any {
	o, ok := choice.(*j.Object)
	if !ok {
		return choice
	}
	rewrite := func(t *j.Object) *j.Object {
		if t.Field("type") == "namespace" && t.Field("name") == r.from {
			return with(t, "name", r.to)
		}
		if !callable(t) || t.Has("namespace") {
			return t
		}
		n := r.rewriteIdentity(t)
		if n == t {
			return t
		}
		sep := "."
		if strings.HasPrefix(str(t, "name"), r.from+"__") {
			sep = "__"
		}
		return with(t, "name", r.to+sep+str(n, "name"))
	}
	out := rewrite(o)
	if a := arr(out, "tools"); a != nil {
		out = with(out, "tools", mapObjects(a, rewrite))
	}
	return out
}
func encryptedArgs(o *j.Object) bool {
	a, ok := o.Array("encrypted_function_args")
	return o.Field("encrypted_function_args") != j.Undefined && (!ok || a.Len() != 0)
}

type encryptedCollaborationHistoryError struct{ message string }

func (e *encryptedCollaborationHistoryError) Error() string { return e.message }

func (r identityRewrite) projectRequestItem(o *j.Object) (*j.Object, error) {
	if isInventory(o) {
		tools, err := rewriteToolsValue(o.Field("tools"), r.from, r.to)
		if err != nil {
			return nil, err
		}
		return with(o, "tools", tools), nil
	}
	if !isCall(o) {
		return o, nil
	}
	n := r.rewriteIdentity(o)
	if n == o || n.Field("type") == "custom_tool_call" || !messageActions[str(n, "name")] {
		return n, nil
	}
	if encryptedArgs(n) {
		return nil, &encryptedCollaborationHistoryError{fmt.Sprintf("Cannot project encrypted collaboration history '%s' onto a plaintext upstream", str(n, "name"))}
	}
	n.Delete("encrypted_function_args")
	n.Set("namespace", r.to)
	return n, nil
}
func (r identityRewrite) rewriteSelections(o *j.Object) (*j.Object, error) {
	out := o.ShallowCopy()
	if tools := o.Field("tools"); !nullish(tools) {
		rewritten, err := rewriteToolsValue(tools, r.from, r.to)
		if err != nil {
			return nil, err
		}
		out.Set("tools", rewritten)
	}
	if choice := o.Field("tool_choice"); choice != j.Undefined {
		out.Set("tool_choice", r.rewriteToolChoice(choice))
	}
	return out, nil
}

type collaborationPlan struct {
	payload *j.Object
	target  string
	names   []string
	failure *core.OperationResult
}

func setOf(names []string) nameSet {
	s := nameSet{}
	for _, n := range names {
		s[n] = true
	}
	return s
}
func rewriteCollaboration(payload, model *j.Object) (*collaborationPlan, error) {
	targetAPI, err := TargetPicker.Pick(obj(model, "endpoints"))
	if err != nil {
		return nil, err
	}
	return rewriteCollaborationForTarget(payload, model, targetAPI)
}

func rewriteCollaborationForTarget(payload, model *j.Object, targetAPI core.ProtocolOp) (*collaborationPlan, error) {
	if targetAPI == op && obj(model, "options").Field("openaiResponsesCollaboration") != "shim" {
		return nil, nil
	}
	names, flat, found, err := collaborationNames(payload)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, nil
	}
	target := clientNamespace
	if targetAPI == op {
		occupied, err := namespaceNames(payload)
		if err != nil {
			return nil, err
		}
		target, err = upstreamNamespace(occupied)
		if err != nil {
			return nil, err
		}
	}
	r := identityRewrite{clientNamespace, target, setOf(names), flat}
	input := j.NewArray()
	for _, v := range arr(payload, "input").All() {
		o, ok := v.(*j.Object)
		if !ok {
			input.Append(v)
			continue
		}
		item, err := r.projectRequestItem(o)
		if err != nil {
			var history *encryptedCollaborationHistoryError
			if errors.As(err, &history) {
				failure := InputError(j.NewObject(j.M("message", err.Error()), j.M("param", "input"), j.M("code", "encrypted_collaboration_history_unsupported")))
				return &collaborationPlan{failure: &failure}, nil
			}
			return nil, err
		}
		input.Append(item)
	}
	out, err := r.rewriteSelections(payload)
	if err != nil {
		return nil, err
	}
	out.Set("input", input)
	return &collaborationPlan{payload: out, target: target, names: names}, nil
}

var collaborationStage = p.MustStep(p.StepDef{Name: baseName + ":shim-collaboration", Request: p.Edge{Needs: modelPayload, Provides: payloadSpec}, Response: responseEdge, ShortCircuit: c.GatewayCoreResponse,
	Execute: func(_ context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		plan, err := rewriteCollaboration(core.ObjectPayload.Get(req), core.RequestModel.Get(req))
		if err != nil {
			return p.Record{}, err
		}
		if plan == nil {
			return s.Next(req).Wait()
		}
		if plan.failure != nil {
			return p.NewRecord(core.Response.Of(*plan.failure)), nil
		}
		return nextEvents(s, req.With(core.ObjectPayload.Of(plan.payload)), newClientRestorer(plan.target, plan.names).restore)
	}})
