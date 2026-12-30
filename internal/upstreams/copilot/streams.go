package copilot

import (
	"context"
	"fmt"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type eventEmitter = p.Emitter[*j.Object]
type transform func(*j.Object, *eventEmitter) error

var responseEdge = p.Edge{Needs: p.Spec{core.Response.Required()}, Provides: p.Spec{core.Response.Required()}}

func transformResponse(req p.Record, scope *p.StepScope, fn transform) (p.Record, error) {
	res, err := scope.Next(req).Wait()
	if err != nil || fn == nil {
		return res, err
	}
	result := core.Response.Get(res)
	if !result.OK() {
		return res, nil
	}
	stream, err := p.TransformStream(scope, result.Value.Body.(p.Stream[*j.Object]), fn)
	if err != nil {
		return p.Record{}, err
	}
	return res.With(core.Response.Of(core.OperationOK(result.Value.Head, stream))), nil
}

var speedStage = p.MustStep(p.StepDef{
	Name:         "copilot:anthropic-messages:handle-speed",
	Request:      p.Edge{Needs: p.Spec{core.RequestModel.Required(), core.Payload.Required()}},
	Response:     responseEdge,
	ShortCircuit: p.Spec{core.Response.Required()},
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		m := core.RequestModel.Get(req)
		models, err := RawModelsForEndpoint(m, core.AnthropicMessages)
		if err != nil {
			return p.Record{}, err
		}
		if models.Len() == 0 {
			return p.Record{}, missingEndpoint(m, core.AnthropicMessages)
		}
		if core.ObjectPayload.Get(req).Field("speed") != "fast" {
			return scope.Next(req).Wait()
		}
		if !ModelSupportsFastVariant(models) {
			return p.NewRecord(core.Response.Of(invalidRequest(fmt.Sprintf("'%s' does not support the `speed` parameter.", text(m, "id")), nil))), nil
		}
		return transformResponse(req, scope, func(event *j.Object, out *eventEmitter) error {
			if event.Field("type") == "message_start" {
				message := event.Field("message")
				if err := propertyReadFailure(message, "usage"); err != nil {
					return err
				}
				m := obj(message)
				event = with(event, "message", with(m, "usage", with(child(m, "usage"), "speed", "fast")))
			}
			out.Emit(event)
			return nil
		})
	},
})

var thinkingStage = p.MustStep(p.StepDef{
	Name:     "copilot:anthropic-messages:normalize-thinking",
	Request:  p.Edge{Needs: p.Spec{core.RequestModel.Required(), core.Payload.Required()}, Provides: p.Spec{core.Payload.Required()}},
	Response: responseEdge,
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		body, omit := PromoteThinkingDisplay(core.ObjectPayload.Get(req), text(core.RequestModel.Get(req), "upstreamModelId"))
		var fn transform
		if omit {
			fn = func(event *j.Object, out *eventEmitter) error {
				e, err := OmitThinkingText(event)
				if err != nil {
					return err
				}
				if e != nil {
					out.Emit(e)
				}
				return nil
			}
		}
		return transformResponse(req.With(core.Payload.Of(body)), scope, fn)
	},
})

var betaStage = p.MustStep(p.StepDef{
	Name:    "copilot:normalize-anthropic-beta",
	Request: p.Edge{Needs: p.Spec{core.AnthropicBeta.Required(), core.Payload.Required()}, Provides: p.Spec{core.AnthropicBeta.Required()}},
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		return scope.Next(req.With(core.AnthropicBeta.Of(NormalizeAnthropicBeta(core.AnthropicBeta.Get(req), core.ObjectPayload.Get(req))))).Wait()
	},
})

var interactionStage = p.MustStep(p.StepDef{
	Name:    "copilot:anthropic-messages:apply-identity",
	Request: p.Edge{Needs: p.Spec{core.RequestModel.Required(), core.Payload.Required(), core.OutboundHTTPHeaders.Required()}, Provides: p.Spec{core.OutboundHTTPHeaders.Required()}},
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		userID, _ := child(core.ObjectPayload.Get(req), "metadata").String("user_id")
		h := ApplyAnthropicClaudeCodeIdentityHeaders(core.OutboundHTTPHeaders.Get(req), text(core.RequestModel.Get(req), "upstreamModelId"), userID)
		return scope.Next(req.With(core.OutboundHTTPHeaders.Of(h))).Wait()
	},
})

var contextErrorStage = p.MustStep(p.StepDef{
	Name:     "copilot:anthropic-messages:rewrite-context-error",
	Response: responseEdge,
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		res, err := scope.Next(req).Wait()
		if err != nil {
			return res, err
		}
		if e := core.OperationErrorOf(core.Response.Get(res)); e != nil {
			if next := RewriteContextWindowError(e); next != nil {
				res = res.With(core.Response.Of(p.Err[core.OperationResponse](next)))
			}
		}
		return res, nil
	},
})

var itemIDStage = p.MustStep(p.StepDef{
	Name:     "copilot:openai-responses:apply-item-id-membrane",
	Request:  p.Edge{Needs: p.Spec{core.Payload.Required(), core.Action.Required()}, Provides: p.Spec{core.Payload.Required()}},
	Response: responseEdge,
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		body, err := RestoreInputItemIDs(core.ObjectPayload.Get(req))
		if err != nil {
			return p.Record{}, err
		}
		state := NewStreamItemIDState()
		normalize := state.NormalizeStreamEvent
		if core.Action.Get(req) == core.ActionCompact {
			normalize = state.NormalizeCompactionStreamEvent
		}
		return transformResponse(req.With(core.Payload.Of(body)), scope, func(event *j.Object, out *eventEmitter) error {
			next, err := normalize(event)
			if err != nil {
				return err
			}
			out.Emit(next)
			return nil
		})
	},
})

const chatWhitespaceMessage = "Copilot tool call arguments contained excessive consecutive whitespace, indicating a degenerate response."
const responsesWhitespaceMessage = "Tool call arguments contained excessive whitespace, indicating a degenerate response."
const responsesWhitespaceLogMessage = "Copilot: infinite whitespace detected in OpenAI Responses function call arguments, aborting stream"

func chatOverflow(event *j.Object, counts map[[2]int64]int) (bool, error) {
	if chat.IsErrorEvent(event) {
		return false, nil
	}
	choices, ok := event.Array("choices")
	if !ok {
		if s, ok := event.String("choices"); ok {
			// The first character of a nonempty string has no delta.
			if s == "" {
				return false, nil
			}
			return false, propertyReadFailure(j.Undefined, "tool_calls")
		}
		return false, j.TypeErrorf("chunk.choices is not iterable")
	}
	for _, c := range choices.All() {
		delta, err := readEntryField(c, "delta")
		if err != nil {
			return false, err
		}
		if err := propertyReadFailure(delta, "tool_calls"); err != nil {
			return false, err
		}
		calls := obj(delta).Field("tool_calls")
		tools, ok := calls.(*j.Array)
		if !ok {
			if _, str := calls.(string); str || !jsvalue.Truthy(calls) {
				continue
			}
			return false, j.TypeErrorf("toolCalls is not iterable")
		}
		for _, v := range tools.All() {
			fn, err := readEntryField(v, "function")
			if err != nil {
				return false, err
			}
			args := text(obj(fn), "arguments")
			if args == "" {
				continue
			}
			i, err := j.RequireNonNegativeSafeInteger(obj(c).Field("index"), "Chat Completions choice index")
			if err != nil {
				return false, err
			}
			k, err := j.RequireNonNegativeSafeInteger(obj(v).Field("index"), "Chat Completions tool call index")
			if err != nil {
				return false, err
			}
			key := [2]int64{i, k}
			count, over := CheckWhitespaceOverflow(args, counts[key])
			if over {
				return true, nil
			}
			counts[key] = count
		}
	}
	return false, nil
}

func guardStage(op core.ProtocolOp) *p.Step {
	var needs p.Spec
	if op == core.OpenAIResponses {
		needs = p.Spec{core.Action.Required()}
	}
	return p.MustStep(p.StepDef{
		Name:         "copilot:" + op.Slug() + ":guard-whitespace",
		Request:      p.Edge{Needs: needs},
		Response:     responseEdge,
		ShortCircuit: core.OperationResponseSpec,
		Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
			if op == core.OpenAIResponses && core.Action.Get(req) == core.ActionCompact {
				return scope.Next(req).Wait()
			}
			call := scope.Next(req)
			res, err := call.Wait()
			if err != nil {
				return res, err
			}
			result := core.Response.Get(res)
			if !result.OK() {
				return res, nil
			}
			source := result.Value.Body.(p.Stream[*j.Object])
			// Stop reading the upstream when the guard terminates generation.
			stream, err := p.NewStream(&scope.StageScope, p.StreamOptions{MoveCalls: []*p.Call{call}}, func(_ context.Context, producer *p.StageScope, yield p.Yield[*j.Object]) (err error) {
				reader, err := source.Open(producer)
				if err != nil {
					return err
				}
				defer func() {
					if e := producer.Cancel(call); e != nil {
						err = e
					}
				}()
				counts := map[[2]int64]int{}
				for item, err := range reader.All() {
					if err != nil {
						return err
					}
					if !item.OK() {
						yield(item)
						return nil
					}
					event := item.Value
					if op == core.OpenAIChatCompletions {
						over, err := chatOverflow(event, counts)
						if err != nil {
							return err
						}
						if over {
							yield.Err(&common.StreamError{Kind: common.StreamIncomplete, Message: chatWhitespaceMessage})
							return nil
						}
					} else if event.Field("type") == "response.function_call_arguments.delta" {
						i, err := j.RequireNonNegativeSafeInteger(event.Field("output_index"), "OpenAI Responses output_index")
						if err != nil {
							return err
						}
						key := [2]int64{i, 0}
						n, over := CheckWhitespaceOverflow(text(event, "delta"), counts[key])
						counts[key] = n
						if over {
							producer.Log().Warn(responsesWhitespaceLogMessage)
							yield.Ok(j.NewObject(j.M("type", "error"), j.M("message", responsesWhitespaceMessage), j.M("code", "api_error")))
							return nil
						}
					}
					yield(item)
				}
				return nil
			})
			if err != nil {
				return p.Record{}, err
			}
			return res.With(core.Response.Of(core.OperationOK(result.Value.Head, stream))), nil
		},
	})
}
