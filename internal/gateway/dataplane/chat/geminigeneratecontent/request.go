// Package geminigeneratecontent serves the Gemini model actions.
package geminigeneratecontent

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	cc "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	im "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/imagecommon"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	g "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	gemini "github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	u "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

const op = core.GeminiGenerateContent
const countOp = core.GeminiGenerateContentCountTokens
const prefix = "gateway:gemini-generate-content:"
const countPrefix = "gateway:gemini-generate-content-count-tokens:"

type object = *j.Object

func as(v any) object                       { o, _ := v.(object); return o }
func field(o object, k string) object       { return as(o.Field(k)) }
func str(o object, k string) string         { s, _ := o.String(k); return s }
func arr(o object, k string) *j.Array       { a, _ := o.Array(k); return a }
func has(o object, k string) bool           { return o.Field(k) != j.Undefined }
func with(o object, k string, v any) object { n := o.ShallowCopy(); n.Set(k, v); return n }
func without(o object, keys ...string) object {
	n := o.ShallowCopy()
	for _, k := range keys {
		n.Delete(k)
	}
	return n
}
func content(role string, parts *j.Array) object {
	return j.NewObject(j.M("role", role), j.M("parts", parts))
}
func reply(r core.OperationResult) p.Record { return p.NewRecord(core.Response.Of(r)) }
func dumpError(s *p.StageScope) {
	if d := p.ServicesOf[*c.GatewayServices](s).Dump; d != nil {
		d.Error("gateway")
	}
}

var baseURL, _ = weburl.Parse("http://localhost")

func parseURL(raw string) (model, action, message string) {
	const missing = "Missing Gemini model action."
	parsed, err := baseURL.Resolve(raw)
	if err != nil {
		return "", "", missing
	}
	_, tail, ok := strings.Cut(parsed.Pathname(), "/models/")
	if !ok || tail == "" {
		return "", "", missing
	}
	if decoded, err := url.PathUnescape(tail); err == nil && utf8.ValidString(decoded) {
		tail = decoded
	}
	i := strings.LastIndexByte(tail, ':')
	if i > 0 && i < len(tail)-1 {
		model = strings.TrimPrefix(tail[:i], "models/")
		if model != "" {
			return model, tail[i+1:], ""
		}
	}
	return "", "", "Unknown Gemini model action: " + tail
}
func parseBody(b c.HTTPRequestBody) (object, string) {
	if b.Kind != c.BodyJSON {
		return nil, "Gemini generateContent request body must be valid JSON."
	}
	o := as(b.Value)
	if o == nil {
		return nil, "Gemini generateContent request body must be a JSON object."
	}
	return o, ""
}
func extractCountTokensPayload(body object) object {
	if nested := field(body, "generateContentRequest"); nested != nil {
		body = nested
	}
	out := without(body, "model")
	if arr(out, "contents") == nil {
		out.Set("contents", j.NewArray())
	}
	return out
}
func parseStage(count bool) *p.Step {
	name := prefix + "parse-http"
	if count {
		name = countPrefix + "parse-http"
	}
	return p.MustStep(p.StepDef{Name: name, Request: p.Edge{Needs: p.Spec{c.InboundHTTPBody.Required()}, Consumes: p.Keys{c.InboundHTTPBody}, Provides: p.Spec{core.Payload.Required()}}, ShortCircuit: c.InboundHTTPResponse,
		Execute: func(_ context.Context, r p.Record, s *p.StepScope) (p.Record, error) {
			body, msg := parseBody(c.InboundHTTPBody.Get(r))
			if msg != "" {
				dumpError(&s.StageScope)
				return c.JSONErrorHTTPResponse(400, rpc(400, msg), nil), nil
			}
			var payload object
			if count {
				payload = extractCountTokensPayload(body)
			} else {
				payload = without(body, "model")
			}
			return s.Next(r.Without(c.InboundHTTPBody).With(core.Payload.Of(payload))).Wait()
		}})
}

var (
	chatPicker       = cc.ChatTargetPicker([]core.ProtocolOp{op, core.OpenAIChatCompletions, core.AnthropicMessages, core.OpenAIResponses})
	generationPicker = im.ImageTargetPicker(op, im.ImageGenerationTargetPreference)
	editPicker       = im.ImageTargetPicker(op, im.ImageEditTargetPreference)
)

func isImageTarget(t core.ProtocolOp) bool {
	return t == core.OpenAIImagesGenerations || t == core.OpenAIImagesEdits
}
func findTarget(model, payload object) (core.ProtocolOp, error) {
	if wants, err := g.ReadImageOutput(payload); err != nil {
		return "", err
	} else if wants {
		edit, err := g.HasInlineInputImages(payload)
		if err != nil {
			return "", err
		}
		picker := generationPicker
		if edit {
			picker = editPicker
		}
		if picker.CanServe(model) {
			return picker.Pick(model)
		}
	} else if u.SupportsTextOutput(model) && chatPicker.CanServe(model) {
		return chatPicker.Pick(model)
	}
	return "", nil
}
func pickTarget(model, payload object) (core.ProtocolOp, error) {
	t, err := findTarget(model, payload)
	if err == nil && t == "" {
		err = errors.New("geminiGenerateContentTargetPicker.pick called on an unroutable candidate — filter via canServe first")
	}
	return t, err
}

var filterCandidatesStage = p.MustStep(p.StepDef{Name: prefix + "filter-candidates",
	Request: p.Edge{Needs: p.Spec{c.Candidates.Required(), core.Payload.Required()}, Provides: p.Spec{c.Candidates.Required()}}, ShortCircuit: c.GatewayCoreResponse,
	Execute: func(_ context.Context, r p.Record, s *p.StepScope) (p.Record, error) {
		payload := core.ObjectPayload.Get(r)
		candidates := c.Candidates.Get(r)
		viable := make([]catalog.ModelCandidate, 0, len(candidates))
		for _, cand := range candidates {
			target, err := findTarget(cand.Model, payload)
			if err != nil {
				return p.Record{}, err
			}
			if target != "" {
				viable = append(viable, cand)
			}
		}
		if len(viable) > 0 {
			return s.Next(r.With(c.Candidates.Of(viable))).Wait()
		}
		dumpError(&s.StageScope)
		id := str(candidates[0].Model, "id")
		msg := fmt.Sprintf("Model %s is an image generation model; set generationConfig.responseModalities to include \"IMAGE\".", id)
		if wants, err := g.ReadImageOutput(payload); err != nil {
			return p.Record{}, err
		} else if wants {
			edit, err := g.HasInlineInputImages(payload)
			if err != nil {
				return p.Record{}, err
			}
			action := "generation"
			if edit {
				action = "editing"
			}
			msg = fmt.Sprintf("Model %s does not support image %s via the Gemini generateContent endpoint.", id, action)
		}
		return reply(gatewayError(400, msg, j.Undefined)), nil
	}})

func normalizeTools(payload, options object) object {
	if tools := arr(payload, "tools"); options.Field("emptyToolsToolChoiceNone") == true && tools != nil && tools.Len() == 0 {
		config, _ := jsvalue.OwnProperties(payload.Field("toolConfig"))
		return with(payload, "toolConfig", with(config, "functionCallingConfig", j.NewObject(j.M("mode", "NONE"))))
	}
	return payload
}
func hasSystem(system object) (bool, error) {
	for _, v := range arr(system, "parts").All() {
		if v == nil {
			return false, j.TypeErrorf("Cannot read properties of null (reading 'text')")
		}
		part := as(v)
		if part.Has("text") {
			if j.IsText(part.Field("text")) && j.IsTextNonEmpty(part.Field("text")) || part.Len() > 1 {
				return true, nil
			}
		} else if part.Len() > 0 {
			return true, nil
		}
	}
	return false, nil
}
func applyRoles(payload, options object) (object, error) {
	if str(options, "instructionRole") != "user" {
		return payload, nil
	}
	contents := arr(payload, "contents")
	if !has(payload, "contents") {
		return nil, j.TypeErrorf("Cannot read properties of undefined (reading '0')")
	}
	if payload.Field("contents") == nil {
		return nil, j.TypeErrorf("Cannot read properties of null (reading '0')")
	}
	if contents == nil {
		return nil, j.TypeErrorf("Cannot read properties of undefined (reading 'map')")
	}
	system := field(payload, "systemInstruction")
	insert, err := hasSystem(system)
	if err != nil {
		return nil, err
	}
	out := j.NewArray()
	if insert {
		out.Append(with(system, "role", "user"))
	}
	changed := insert
	for _, v := range contents.All() {
		if v == nil {
			return nil, j.TypeErrorf("Cannot read properties of null (reading 'role')")
		}
		switch str(as(v), "role") {
		case "system", "developer":
			v = with(as(v), "role", "user")
			changed = true
		}
		out.Append(v)
	}
	var first object
	if contents.Len() > 0 {
		first = as(contents.At(0))
	}
	if insert || contents.Len() == 0 || has(first, "role") && str(first, "role") != "user" {
		return with(with(payload, "contents", out), "systemInstruction", j.NewObject(j.M("parts", j.NewArray(j.NewObject(j.M("text", "")))))), nil
	}
	if changed {
		return with(payload, "contents", out), nil
	}
	return payload, nil
}

func fillMissingThoughtSignatures(payload, opts object) object {
	if opts.Field("geminiGenerateContentMissingThoughtSignature") == "omit" {
		return payload
	}
	contents := arr(payload, "contents")
	var out *j.Array
	for i, v := range contents.All() {
		entry := as(v)
		if str(entry, "role") != "model" {
			continue
		}
		parts := arr(entry, "parts")
		first := -1
		for k, v := range parts.All() {
			part := as(v)
			if !has(part, "functionCall") {
				continue
			}
			if str(part, "thoughtSignature") != "" {
				first = -1
				break
			}
			if first < 0 {
				first = k
			}
		}
		if first < 0 {
			continue
		}
		if out == nil {
			out = contents.ShallowCopy()
		}
		updated := parts.ShallowCopy()
		updated.Set(first, with(as(parts.At(first)), "thoughtSignature", gemini.SkipThoughtSignatureValidator))
		out.Set(i, with(entry, "parts", updated))
	}
	if out == nil {
		return payload
	}
	return with(payload, "contents", out)
}

var shapeStage = p.MustStep(p.StepDef{Name: prefix + "shape-request", Request: p.Edge{Needs: p.Spec{c.Candidate.Required(), core.RequestModel.Required(), core.Payload.Required()}, Provides: p.Spec{core.Payload.Required()}},
	Execute: func(_ context.Context, r p.Record, s *p.StepScope) (p.Record, error) {
		opts := field(core.RequestModel.Get(r), "options")
		payload, err := applyRoles(cc.PrefixCacheBreak(normalizeTools(core.ObjectPayload.Get(r), opts), opts, op), opts)
		if err != nil {
			return p.Record{}, err
		}
		payload = cc.MergeConsecutiveMessages(payload, opts, op)
		payload = fillMissingThoughtSignatures(payload, opts)
		if rules := c.Candidate.Get(r).Rules; rules != nil {
			payload, err = cc.ApplyRulesToGeminiGenerateContent(payload, rules)
			if err != nil {
				return p.Record{}, err
			}
		}
		payload = cc.ApplyMinMaxTokens(payload, opts, op)
		if payload != core.ObjectPayload.Get(r) {
			r = r.With(core.Payload.Of(payload))
		}
		return s.Next(r).Wait()
	}})
