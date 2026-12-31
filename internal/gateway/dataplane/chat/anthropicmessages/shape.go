package anthropicmessages

import (
	"context"
	"regexp"
	"slices"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	translation "github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const billingBeta = "claude-code-20250219"

var billingLine = regexp.MustCompile("x-anthropic-billing-header[^\n]*")
var billingHash = regexp.MustCompile("(?i)cch=[0-9a-f]{5,};?")

func stripBillingText(s string) string {
	return j.Trim(billingHash.ReplaceAllString(billingLine.ReplaceAllString(s, ""), ""))
}

func stripBilling(payload *j.Object, beta []string, options *j.Object) (*j.Object, []string, error) {
	if options.Field("anthropicMessagesStripBillingAttribution") != true {
		return payload, beta, nil
	}
	beta = slices.DeleteFunc(slices.Clone(beta), func(s string) bool { return s == billingBeta })
	var system any = j.Undefined
	switch v := payload.Field("system").(type) {
	case string:
		if t := stripBillingText(v); t != "" {
			system = t
		}
	case *j.Array:
		blocks := j.NewArray()
		for _, item := range v.Items() {
			b := object(item)
			if text, ok := b.String("text"); ok {
				b = with(b, "text", stripBillingText(text))
			}
			keep, err := translation.IsTextNonEmpty(b.Field("text"))
			if err != nil {
				return nil, nil, err
			}
			if keep {
				blocks.Append(b)
			}
		}
		if blocks.Len() > 0 {
			system = blocks
		}
	default:
		return payload, beta, nil
	}
	out := with(payload, "system", j.Undefined)
	out.Set("system", system)
	return out, beta, nil
}

func normalizeEmptyTools(o, options *j.Object) *j.Object {
	if tools, ok := o.Array("tools"); ok && tools.Len() == 0 && options.Field("emptyToolsToolChoiceNone") == true {
		return with(o, "tool_choice", j.NewObject(j.M("type", "none")))
	}
	return o
}

var serverToolResults = map[string]bool{"advisor_tool_result": true, "bash_code_execution_tool_result": true, "code_execution_tool_result": true, "text_editor_code_execution_tool_result": true, "tool_search_tool_result": true, "web_fetch_tool_result": true, "web_search_tool_result": true}

func assistantEndsInResult(m *j.Object) bool {
	a, _ := m.Array("content")
	return m.Field("role") == "assistant" && a.Len() > 0 && serverToolResults[str(object(a.At(a.Len()-1)), "type")]
}

func directiveOnly(m *j.Object) bool {
	a, ok := m.Array("content")
	return ok && a.Len() == 0 && present(m.Field("output_config"))
}

func disallowedSystems(messages *j.Array) map[int]bool {
	bad := map[int]bool{}
	for i := 0; i < messages.Len(); {
		if object(messages.At(i)).Field("role") != "system" {
			i++
			continue
		}
		first := i
		for i < messages.Len() && object(messages.At(i)).Field("role") == "system" {
			i++
		}
		if first > 0 {
			prev := object(messages.At(first - 1))
			if (prev.Field("role") == "user" || assistantEndsInResult(prev)) && (i == messages.Len() || object(messages.At(i)).Field("role") == "assistant") {
				continue
			}
		}
		for k := first; k < i; k++ {
			if !directiveOnly(object(messages.At(k))) {
				bad[k] = true
			}
		}
	}
	return bad
}

func userMessage(content any) *j.Object {
	return j.NewObject(j.M("role", "user"), j.M("content", content))
}

func hasSystem(v any) (bool, error) {
	if v == j.Undefined {
		return false, nil
	}
	if a, ok := v.(*j.Array); ok {
		return a.Len() > 0, nil
	}
	return translation.IsTextNonEmpty(v)
}

func applyRoles(o, opts *j.Object) (*j.Object, error) {
	user := opts.Field("instructionRole") == "user"
	mode := str(opts, "inlineSystem")
	if !user && mode != "rewrite-all" && mode != "rewrite-disallowed" {
		return o, nil
	}
	original, _ := o.Array("messages")
	messages := original
	var bad map[int]bool
	if !user && mode == "rewrite-disallowed" {
		bad = disallowedSystems(messages)
	}
	out := o
	if user {
		sys := o.Field("system")
		insert, err := hasSystem(sys)
		if err != nil {
			return nil, err
		}
		if (insert || messages.Len() == 0 || object(messages.At(0)).Field("role") != "user") && sys != "" {
			out = with(out, "system", "")
		}
		if insert {
			messages = j.NewArray(userMessage(sys))
			messages.Append(original.Items()...)
		}
	}
	for i, v := range messages.Items() {
		m := object(v)
		if m.Field("role") == "system" && (bad == nil || bad[i]) {
			if messages == original {
				messages = messages.ShallowCopy()
			}
			messages.Set(i, userMessage(m.Field("content")))
		}
	}
	if messages != original {
		out = with(out, "messages", messages)
	}
	return out, nil
}

var shapeStage = p.MustStep(p.StepDef{
	Name:    "gateway:anthropic-messages:shape-request",
	Request: p.Edge{Needs: p.Spec{common.Candidate.Required(), core.RequestModel.Required(), core.Payload.Required()}, Provides: p.Spec{core.Payload.Required()}},
	Execute: func(_ context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		orig := core.ObjectPayload.Get(req)
		opts := child(core.RequestModel.Get(req), "options")
		payload, err := applyRoles(chat.PrefixCacheBreak(normalizeEmptyTools(orig, opts), opts, generate), opts)
		if err != nil {
			return p.Record{}, err
		}
		payload = chat.MergeConsecutiveMessages(payload, opts, generate)
		if rules := common.Candidate.Get(req).Rules; rules != nil {
			payload, err = chat.ApplyRulesToAnthropicMessages(payload, rules)
			if err != nil {
				return p.Record{}, err
			}
		}
		payload = chat.ApplyMinMaxTokens(payload, opts, generate)
		if payload != orig {
			req = req.With(core.ObjectPayload.Of(payload))
		}
		return s.Next(req).Wait()
	}})

var betaFields = p.Spec{core.Payload.Required(), core.AnthropicBeta.Required()}
var billingStage = p.MustStep(p.StepDef{
	Name:    "gateway:anthropic-messages:strip-billing-attribution",
	Request: p.Edge{Needs: betaFields.With(core.RequestModel.Required()), Provides: betaFields},
	Execute: func(_ context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		opts := child(core.RequestModel.Get(req), "options")
		payload, beta, err := stripBilling(core.ObjectPayload.Get(req), core.AnthropicBeta.Get(req), opts)
		if err != nil {
			return p.Record{}, err
		}
		return s.Next(req.With(core.ObjectPayload.Of(payload), core.AnthropicBeta.Of(beta))).Wait()
	}})
