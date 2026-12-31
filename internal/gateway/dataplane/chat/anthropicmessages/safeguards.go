package anthropicmessages

import (
	"context"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	up "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const dangerousToolUse = "dangerous_tool_use"
const missingClassifier = `No accessible Decision or chat model matched "Anthropic safeguards classifier models" in Floway client settings (check model rules and API key upstream access, or set the option to Off).`

type classifierModel struct {
	id       string
	decision bool
}

func resolveClassifiers(ctx context.Context, services *common.GatewayServices) ([]classifierModel, error) {
	auth := services.Auth
	listing, err := catalog.NewReader(services.GatewayRepo).LoadModelListingCatalog(ctx, catalog.Subject{ID: auth.User.ID, IsAdmin: auth.User.IsAdmin}, auth.UpstreamIDs)
	if err != nil {
		return nil, err
	}
	var ids []string
	models := map[string]classifierModel{}
	add := func(m *j.Object) {
		id := str(m, "id")
		if _, ok := models[id]; ok {
			return
		}
		decision := child(m, "endpoints").Has("decision")
		if !decision && !up.SupportsTextChat(m) {
			return
		}
		models[id] = classifierModel{id, decision}
		ids = append(ids, id)
	}
	for _, m := range catalog.MergeAliasesIntoModels(listing.AliasInput(true)) {
		add(m)
	}
	for _, e := range listing.CallerAddressable {
		if e.Unlisted {
			add(e.Model)
		}
	}
	matched, err := contracts.MatchModelPatterns(ctx, ids, auth.ClientSettings.AnthropicMessagesSafeguardsModels.Value)
	if err != nil {
		return nil, err
	}
	var out []classifierModel
	for _, match := range matched {
		out = append(out, models[match.ModelID])
	}
	return out, nil
}

type safeguards struct {
	services *common.GatewayServices
	models   []classifierModel
	native   bool
	context  safeguardContext
}

var classifierResolver func(core.ProtocolOp) (*p.Compiled, error)

// SetClassifierResolver connects classifier calls to the current compiled graph.
func SetClassifierResolver(resolve func(core.ProtocolOp) (*p.Compiled, error)) {
	classifierResolver = resolve
}

func safeguardStage() *p.Step {
	fields := p.Spec{core.Payload.Required(), core.AnthropicBeta.Required()}
	return p.MustStep(p.StepDef{
		Name:         "gateway:anthropic-messages:shim-safeguards",
		Request:      p.Edge{Needs: fields.With(core.RequestModel.Required()), Provides: fields},
		ShortCircuit: common.GatewayCoreResponse, Response: responseEdge,
		Execute: func(ctx context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
			services := p.ServicesOf[*common.GatewayServices](scope)
			if len(services.Auth.ClientSettings.AnthropicMessagesSafeguardsModels.Value) == 0 {
				return scope.Next(req).Wait()
			}
			payload := core.ObjectPayload.Get(req)
			var item *j.Object
			remaining := j.NewArray()
			for _, v := range array(payload.Field("safeguards")).Items() {
				if object(v).Field("type") == dangerousToolUse {
					if item == nil {
						item = object(v)
					}
				} else {
					remaining.Append(v)
				}
			}
			if item == nil {
				return scope.Next(req).Wait()
			}
			model := core.RequestModel.Get(req)
			target, err := generatePicker.Pick(model)
			if err != nil {
				return p.Record{}, err
			}
			s := safeguards{services: services, native: target == generate && child(model, "options").Field("anthropicMessagesSafeguards") == "native"}
			if !s.native {
				s.models, err = resolveClassifiers(ctx, services)
				if err != nil {
					return p.Record{}, err
				}
				if len(s.models) == 0 {
					return p.NewRecord(core.Response.Of(common.ProtocolError(400, errorEvent(invalidRequest, missingClassifier, nil), nil))), nil
				}
				if remaining.Len() == 0 {
					payload = payload.ShallowCopyWithout("safeguards")
				} else {
					payload = with(payload, "safeguards", remaining)
				}
				var beta []string
				for _, v := range core.AnthropicBeta.Get(req) {
					if !strings.HasPrefix(strings.ToLower(v), "dangerous-tool-use-") {
						beta = append(beta, v)
					}
				}
				req = req.With(core.ObjectPayload.Of(payload), core.AnthropicBeta.Of(beta))
			}
			s.context.environment = environmentContext(item)
			s.context.history, err = summarizeHistory(ctx, array(payload.Field("messages")), services.FileStore)
			if err != nil {
				return p.Record{}, err
			}
			return wrapResponse(scope.Next(req), func(source chat.EventStream) (chat.EventStream, error) {
				return p.NewStream(&scope.StageScope, p.StreamOptions{MoveResources: []p.Resource{source}}, func(ctx context.Context, producer *p.StageScope, y p.Yield[*j.Object]) error {
					return s.rewrite(ctx, producer, source, y)
				})
			})
		},
	})
}

type toolReview struct {
	id, name string
	input    any
	partial  strings.Builder
}

type reviewBlocks struct {
	positions map[int64]int
	calls     []*toolReview
	last      *toolReview
}

func (r *reviewBlocks) observe(event *j.Object) {
	index, valid := j.ReadSafeInteger(event.Field("index"))
	if !valid || index < 0 {
		return
	}
	switch event.Field("type") {
	case "content_block_start":
		b := child(event, "content_block")
		r.last = nil
		if b.Field("type") != "tool_use" {
			return
		}
		input, _ := b.Get("input")
		r.last = &toolReview{id: str(b, "id"), name: str(b, "name"), input: input}
		if pos, exists := r.positions[index]; exists {
			r.calls[pos] = r.last
			return
		}
		r.positions[index] = len(r.calls)
		r.calls = append(r.calls, r.last)
	case "content_block_delta":
		delta := child(event, "delta")
		if pos, exists := r.positions[index]; exists && delta.Field("type") == "input_json_delta" {
			r.calls[pos].partial.WriteString(str(delta, "partial_json"))
		}
	}
}

func (s *safeguards) rewrite(ctx context.Context, producer *p.StageScope, source chat.EventStream, y p.Yield[*j.Object]) error {
	reader, err := source.Open(producer)
	if err != nil {
		return err
	}
	defer reader.Discard()
	blocks := reviewBlocks{positions: map[int64]int{}}
	done := false
	for item, err := range reader.AllContext(ctx) {
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		if item.Err != nil {
			y(item)
			return nil
		}
		event := item.Value
		if !done {
			if event.Field("type") != "message_delta" {
				blocks.observe(event)
			} else {
				delta := child(event, "delta")
				if stop, ok := delta.String("stop_reason"); ok {
					done = true
					if stop != "max_tokens" {
						blocks.last = nil
					}
					event, err = s.inject(ctx, producer, event, blocks.calls, blocks.last)
					if ctx.Err() != nil {
						return nil
					}
					if err != nil {
						return err
					}
				}
			}
		}
		y.Ok(event)
	}
	return nil
}

func (s *safeguards) inject(ctx context.Context, scope *p.StageScope, event *j.Object, calls []*toolReview, truncated *toolReview) (*j.Object, error) {
	delta := child(event, "delta")
	results := j.NewArray()
	for _, v := range array(delta.Field("safeguard_results")).Items() {
		result := object(v)
		if result == nil {
			continue
		}
		if result.Field("type") != dangerousToolUse {
			results.Append(result)
		} else if s.native && child(result, "status").Field("type") == "available" {
			return event, nil
		}
	}
	var pending []*toolReview
	uses := j.NewObject()
	for _, call := range calls {
		var err error
		if call.partial.Len() > 0 {
			call.input, err = j.Parse(call.partial.String())
		}
		if err != nil || call == truncated {
			uses.Set(call.id, unavailable("truncated"))
			continue
		}
		pending = append(pending, call)
	}
	if len(pending) > 0 {
		if s.native {
			models, err := resolveClassifiers(ctx, s.services)
			if err != nil {
				return nil, err
			}
			s.models = models
		}
		evaluated, err := s.classify(ctx, scope, pending)
		if err != nil {
			return nil, err
		}
		uses.Assign(evaluated)
	}
	status := j.NewObject(j.M("type", "available"), j.M("tool_uses", uses))
	results.Append(j.NewObject(j.M("type", dangerousToolUse), j.M("status", status)))
	return with(event, "delta", with(delta, "safeguard_results", results)), nil
}
