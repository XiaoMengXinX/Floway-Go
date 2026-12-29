package geminigeneratecontent

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const replayVersion = 1

func validPart(v any) bool {
	data := field(as(v), "inlineData")
	_, mime := data.String("mimeType")
	_, b := data.String("data")
	_, display := data.String("displayName")
	return mime && b && (display || !has(data, "displayName"))
}
func validData(data object) bool {
	if field(data, "toolCallArgs") == nil || field(data, "response") == nil {
		return false
	}
	if !has(data, "responseParts") {
		return true
	}
	a := arr(data, "responseParts")
	if a == nil {
		return false
	}
	for _, v := range a.All() {
		if !validPart(v) {
			return false
		}
	}
	return true
}
func validReplay(payload object) bool {
	_, kind := payload.String("toolType")
	_, name := field(payload, "functionCall").String("name")
	_, sig := payload.String("upstreamThoughtSignature")
	return payload.Field("v") == j.Int(replayVersion) && kind && name && (sig || !has(payload, "upstreamThoughtSignature"))
}
func (h toolSpec) expand(invocation, replay object) (object, error) {
	if str(invocation, "toolType") != h.kind {
		return nil, nil
	}
	args := invocation.Field("args")
	if replay != nil {
		data := field(replay, "data")
		if !validData(data) {
			return nil, j.TypeErrorf("%s", h.invalid)
		}
		if args == j.Undefined || j.Equal(args, data.Field("toolCallArgs")) {
			return j.NewObject(j.M("callSource", "replay"), j.M("response", data.Field("response")), j.M("responseParts", data.Field("responseParts"))), nil
		}
	}
	if args == nil || args == j.Undefined {
		args = j.NewObject()
	}
	response := invocation.Field("response")
	if response == nil || response == j.Undefined {
		response = j.NewObject(j.M("notice", h.notice))
	}
	return j.NewObject(j.M("callSource", "synthesized"), j.M("synthesizedCall", j.NewObject(j.M("id", invocation.Field("id")), j.M("args", args))), j.M("response", response)), nil
}
func responsePart(call, result object) object {
	body := j.NewObject(j.M("name", call.Field("name")), j.M("id", call.Field("id")), j.M("response", result.Field("response")))
	if a := arr(result, "responseParts"); a.Len() > 0 {
		body.Set("parts", a)
	}
	return j.NewObject(j.M("functionResponse", body))
}

type historyIndex struct {
	own             map[object]object
	byID, responses map[string]object
	queue           []object
	used            map[object]bool
}

func invocationOf(part object) object {
	if call := field(part, "toolCall"); call != nil {
		return call
	}
	return field(part, "toolResponse")
}
func (req *prepared) indexHistory(a *j.Array) (*historyIndex, error) {
	idx := &historyIndex{own: map[object]object{}, byID: map[string]object{}, responses: map[string]object{}, used: map[object]bool{}}
	for _, v := range a.All() {
		part := as(v)
		inv := invocationOf(part)
		id, hasID := inv.String("id")
		if hasID && field(part, "toolResponse") != nil {
			idx.responses[id] = field(inv, "response")
		}
		sig := str(part, signature)
		if sig == "" {
			continue
		}
		value, ok, err := req.codec.Decode(sig)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		replay := as(value)
		if !validReplay(replay) {
			return nil, j.TypeErrorf("Invalid hosted-tool replay data")
		}
		idx.own[part] = replay
		if hasID {
			idx.byID[id] = replay
		} else {
			idx.queue = append(idx.queue, replay)
		}
	}
	return idx, nil
}
func (idx *historyIndex) take(part object, id, kind string, hasID bool) object {
	matches := func(o object) bool { return o != nil && !idx.used[o] && str(o, "toolType") == kind }
	replay := idx.own[part]
	if !matches(replay) {
		if hasID {
			replay = idx.byID[id]
		} else {
			for _, candidate := range idx.queue {
				if matches(candidate) {
					replay = candidate
					break
				}
			}
		}
	}
	if !matches(replay) {
		return nil
	}
	idx.used[replay] = true
	return replay
}
func (req *prepared) expandHistory(contents *j.Array) (*j.Array, error) {
	out := j.NewArray()
	for _, v := range contents.All() {
		turn := as(v)
		a := arr(turn, "parts")
		expand := false
		if str(turn, "role") == "model" {
			for _, x := range a.All() {
				if invocationOf(as(x)) != nil {
					expand = true
					break
				}
			}
		}
		if !expand {
			out.Append(v)
			continue
		}
		idx, err := req.indexHistory(a)
		if err != nil {
			return nil, err
		}
		model, replies := j.NewArray(), j.NewArray()
		flush := func() {
			if model.Len() > 0 {
				out.Append(content("model", model))
				model = j.NewArray()
			}
			if replies.Len() > 0 {
				out.Append(content("user", replies))
				replies = j.NewArray()
			}
		}
		type pending struct {
			kind string
			part object
		}
		calls := map[string]pending{}
		var queue []pending
		for _, item := range a.All() {
			part := as(item)
			inv := invocationOf(part)
			if inv == nil {
				if replies.Len() > 0 {
					flush()
				}
				model.Append(part)
				continue
			}
			id, hasID := inv.String("id")
			kind := str(inv, "toolType")
			call := field(part, "toolCall") != nil
			if !call {
				var match pending
				matchIndex := -1
				if hasID {
					match = calls[id]
				} else {
					for i, pending := range queue {
						if pending.kind == kind {
							match, matchIndex = pending, i
							break
						}
					}
				}
				if match.part != nil && match.kind == kind {
					replies.Append(match.part)
					if !hasID {
						queue = append(queue[:matchIndex], queue[matchIndex+1:]...)
					} else {
						delete(calls, id)
					}
					continue
				}
			} else if response := idx.responses[id]; hasID && response != nil {
				inv = with(inv, "response", response)
			}
			replay := idx.take(part, id, kind, hasID)
			var expansion object
			var name string
			for _, h := range req.tools {
				expansion, err = h.expand(inv, replay)
				if err != nil {
					return nil, err
				}
				if expansion != nil {
					name = h.name
					break
				}
			}
			if expansion == nil {
				model.Append(part)
				continue
			}
			var fn object
			var sig any = j.Undefined
			if str(expansion, "callSource") == "replay" {
				fn = field(replay, "functionCall")
				sig = replay.Field("upstreamThoughtSignature")
			} else {
				fn = j.NewObject(j.M("name", name))
				fn.Assign(field(expansion, "synthesizedCall"))
			}
			model.Append(j.NewObject(j.M("functionCall", fn), j.M(signature, sig)))
			response := responsePart(fn, expansion)
			if call {
				match := pending{kind, response}
				if !hasID {
					queue = append(queue, match)
				} else {
					calls[id] = match
				}
			} else {
				replies.Append(response)
			}
		}
		flush()
	}
	return out, nil
}
