package coretest

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/rerank"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

// Markers decodes the markers that the vectors of upstreams have in addition to
// those of package testvec.
var Markers = testvec.Markers{
	"$secret": func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
		value, err := d.Decode(marker.Field("$secret"))
		text, _ := value.(string)
		return pipeline.NewSecret(text), err
	},
}

// Value converts a Go value to the form in which vectors write it. Streams are
// not read. Types it does not know are converted by testvec.Normalize.
func Value(v any) any {
	switch v := v.(type) {
	case nil:
		return nil
	case []byte:
		return bytesValue(v)
	case time.Time:
		return object("$time", true)
	case pipeline.Secret[string]:
		return object("$secret", v.Reveal())
	case pipeline.Headers:
		list := jsonx.NewArray()
		for _, header := range v {
			var value any = header.Reveal()
			if header.IsSecret() {
				value = object("$secret", value)
			}
			list.Append(jsonx.NewArray(header.Name, value))
		}
		return list
	case []httpx.HeaderLine:
		list := jsonx.NewArray()
		for _, line := range v {
			list.Append(jsonx.NewArray(line.Name, line.Value))
		}
		return list
	case core.ResponseHead:
		return object("status", v.Status, "headers", v.Headers)
	case *core.ResponseHead:
		return Value(*v)
	case common.BufferedHTTPBody:
		body := object("kind", string(v.Kind))
		switch v.Kind {
		case common.BodyJSON:
			body.Set("value", Value(v.Value))
		case common.BodyText:
			body.Set("text", v.Text)
		case common.BodyBytes:
			body.Set("bytes", Value(v.Bytes))
		}
		return body
	case common.HTTPRequestBody:
		return object("kind", string(v.Kind), "value", v.Value)
	case common.SSEFrame:
		frame := object("type", string(v.Type))
		if v.Event != jsonx.Undefined {
			frame.Set("event", v.Event)
		}
		frame.Set("data", v.Data)
		return frame
	case openaicommon.StreamItem:
		return object("frame", v.Frame, "event", v.Event)
	case openaiaudio.SpeechItem:
		if v.Event == nil {
			return object("kind", "audio", "chunk", v.Bytes)
		}
		return object("kind", "sse", "frame", v.Frame, "event", v.Event)
	case *decision.Response:
		return decisionValue(v)
	case *rerank.Response:
		results := jsonx.NewArray()
		for _, r := range v.Results {
			item := object("index", r.Index, "relevanceScore", r.RelevanceScore)
			if r.Document != nil {
				item.Set("document", r.Document)
			}
			if r.Embedding != nil {
				item.Set("embedding", r.Embedding)
			}
			results.Append(item)
		}
		result := object("raw", v.Raw, "results", results)
		if v.ID != nil {
			result.Set("id", *v.ID)
		}
		if v.Model != "" {
			result.Set("model", v.Model)
		}
		if v.TotalTokens != nil {
			result.Set("totalTokens", Value(v.TotalTokens))
		}
		if v.SearchUnits != nil {
			result.Set("searchUnits", Value(v.SearchUnits))
		}
		return result
	case core.OperationResponse:
		return object("head", v.Head, "body", v.Body)
	case core.RawResponse:
		if v.Body == nil {
			return object("head", v.Head, "body", nil)
		}
		return object("head", v.Head, "body", *v.Body)
	case core.FramedResponse:
		switch {
		case v.Failure != nil:
			return object("kind", "body-error", "head", v.Head, "error", failure(v.Failure))
		case v.Events != nil:
			return object("kind", "ok", "head", v.Head, "body", object("kind", "sse", "stream", *v.Events))
		case v.Head.Status < 200 || v.Head.Status > 299:
			return object("kind", "error-body", "head", v.Head, "body", v.Body)
		}
		return object("kind", "ok", "head", v.Head, "body", v.Body)
	case *core.ResponsesConnectionState:
		return object("upstreamModelId", v.UpstreamModelID, "requestPropsHash", v.RequestPropsHash, "prefixHash", v.PrefixHash,
			"prefixLength", v.PrefixLength, "responseId", v.ResponseID, "durable", v.Durable)
	case core.ResponsesSessionRecord:
		return object("upstreamId", v.UpstreamID, "prefixHash", v.PrefixHash, "responseId", v.ResponseID,
			"parentPrefixHash", v.ParentPrefixHash, "expiresAt", v.ExpiresAt)
	case *core.ModelsResponse:
		if v == nil {
			return nil
		}
		return object("status", v.Status, "headers", v.Headers, "body", v.Body)
	case core.CloseReason:
		return string(v)
	case *core.OperationError, *core.TransportFailure:
		return failure(v.(error))
	case *pipeline.Thrown:
		return Value(v.Value)
	case error:
		return object("$error", errorObject(v))
	case *jsonx.Array:
		list := jsonx.NewArray()
		for _, item := range v.All() {
			list.Append(Value(item))
		}
		return list
	case *jsonx.Object:
		if v == nil {
			return nil
		}
		converted := jsonx.NewObject()
		for key, value := range v.All() {
			converted.Set(key, Value(value))
		}
		return converted
	case pipeline.Resource:
		return v
	}
	if result, ok := resultValue(v); ok {
		return result
	}
	normalized := testvec.Normalize(v)
	if reflect.TypeOf(normalized) == reflect.TypeOf(v) {
		return normalized
	}
	return Value(normalized)
}

func object(pairs ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i < len(pairs); i += 2 {
		o.Set(pairs[i].(string), Value(pairs[i+1]))
	}
	return o
}

func bytesValue(data []byte) any {
	if utf8.Valid(data) {
		return object("$utf8", string(data))
	}
	return object("$bytes", base64.StdEncoding.EncodeToString(data))
}

// resultValue converts a pipeline.Result of any type.
func resultValue(v any) (any, bool) {
	if !pipeline.IsResult(v) {
		return nil, false
	}
	fields := reflect.ValueOf(v)
	if fields.Kind() != reflect.Struct {
		return nil, false
	}
	if err, _ := fields.FieldByName("Err").Interface().(error); err != nil {
		return object("ok", false, "error", failure(err)), true
	}
	return object("ok", true, "value", fields.FieldByName("Value").Interface()), true
}

// failure converts the error of a failed result.
func failure(err error) any {
	kind, cause := "", error(nil)
	o := jsonx.NewObject()
	switch err := err.(type) {
	case *core.TransportFailure:
		kind, cause = string(err.Kind), err.Cause
	case *core.OperationError:
		kind, cause = string(err.Kind), err.Cause
		if err.Head != nil {
			o.Set("head", Value(*err.Head))
		}
		switch err.Kind {
		case core.FailureProtocol:
			o.Set("error", Value(err.Protocol))
		case core.FailureRaw:
			o.Set("body", Value(err.Body))
		}
	case *common.StreamError:
		kind, cause = string(err.Kind), err.Cause
		if err.Kind == common.StreamParse || err.Kind == common.StreamIncomplete {
			o.Set("message", err.Message)
			if err.Raw != "" {
				o.Set("raw", err.Raw)
			}
			if err.Cause != nil {
				o.Set("cause", Value(err.Cause))
			}
		}
	default:
		return Value(err)
	}
	o.Set("kind", kind)
	switch {
	case kind == string(core.FailureAborted) && cause != nil:
		o.Set("reason", Value(cause))
	case kind == string(core.FailureTransport):
		if nested, ok := cause.(*core.TransportFailure); ok {
			o.Set("error", failure(nested))
		} else {
			o.Set("error", Value(cause))
		}
	}
	return o
}

// Only fields in the wire error contract are observable.
var errorFields = map[string]string{
	"Status": "status", "StatusText": "statusText", "ContentType": "contentType",
	"BodySnippet": "bodySnippet", "Headers": "headers", "Body": "body", "RetryAfter": "retryAfter",
	"TimeoutMs": "timeoutMs", "BodyByteLength": "bodyByteLength", "MaxMessageBytes": "maxMessageBytes",
	"HTTPResponse": "httpResponse", "DisplayResponse": "displayResponse",
}

func errorObject(err error) *jsonx.Object {
	o := object("name", testvec.ErrorName(err), "message", err.Error())
	if fields := reflect.Indirect(reflect.ValueOf(err)); fields.Kind() == reflect.Struct {
		for i := range fields.NumField() {
			field := fields.Type().Field(i)
			name, ok := errorFields[field.Name]
			if !ok {
				continue
			}
			if e, ok := err.(*core.ContractError); ok && name == "headers" && e.Headers == nil {
				o.Set(name, object("$undefined", true))
			} else {
				o.Set(name, Value(fields.Field(i).Interface()))
			}
		}
	}
	if _, ok := err.(*httpx.AbortError); ok {
		return o
	}
	switch cause := errors.Unwrap(err).(type) {
	case nil:
	case *pipeline.Thrown:
		o.Set("cause", object("thrown", cause.Value))
	default:
		o.Set("cause", errorObject(cause))
	}
	return o
}

// comparer compares converted values with what a vector expects. It remembers the
// values of placeholders.
type comparer struct{ placeholders map[string]string }

var (
	placeholder  = regexp.MustCompile(`<(uuid|uuidv7|random):\d+>`)
	placeholders = map[string]string{
		"uuid":   `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`,
		"uuidv7": `[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}`,
		"random": `[0-9a-f]{32}`,
	}
)

// diff returns "" if got agrees with want, which is a raw value of a vector.
func (c *comparer) diff(path string, want, got any) string {
	mismatch := func() string { return fmt.Sprintf("%s:\n  want %s\n  got  %s", path, render(want), render(got)) }
	switch want := expand(want).(type) {
	case string:
		text, ok := got.(string)
		if !ok || !c.matchText(want, text) {
			return mismatch()
		}
	case *jsonx.Array:
		list, ok := got.(*jsonx.Array)
		if !ok {
			return mismatch()
		}
		for i := range min(want.Len(), list.Len()) {
			if d := c.diff(fmt.Sprintf("%s[%d]", path, i), want.At(i), list.At(i)); d != "" {
				return d
			}
		}
		if want.Len() != list.Len() {
			return fmt.Sprintf("%s: want %d items, got %d\n  want %s\n  got  %s", path, want.Len(), list.Len(), render(want), render(got))
		}
	case *jsonx.Object:
		if want.Has("$utf16") || want.Has("$lazyText") || want.Has("$json") {
			decoder := testvec.Decoder{Expected: true}
			expected, err := decoder.Decode(want)
			if err != nil {
				return err.Error()
			}
			if d := testvec.Diff(expected, got); d != "" {
				return path + ": " + d
			}
			return ""
		}
		o, ok := got.(*jsonx.Object)
		if !ok {
			return mismatch()
		}
		for key, value := range want.All() {
			member, ok := o.Get(key)
			if !ok {
				return fmt.Sprintf("%s: missing %q\n  want %s\n  got  %s", path, key, render(want), render(got))
			}
			if d := c.diff(path+"."+key, value, member); d != "" {
				return d
			}
		}
		for key := range o.All() {
			if !want.Has(key) {
				return fmt.Sprintf("%s: unexpected %q\n  want %s\n  got  %s", path, key, render(want), render(got))
			}
		}
	default:
		if testvec.Diff(want, got) != "" {
			return mismatch()
		}
	}
	return ""
}

// expand resolves the markers that are another way to write a value.
func expand(v any) any {
	o, ok := v.(*jsonx.Object)
	if !ok || o.Len() != 1 {
		return v
	}
	if token, ok := o.String("$rawNumber"); ok {
		number, err := jsonx.RawNumber(token)
		if err != nil {
			panic(err)
		}
		return number
	}
	if repeat, ok := o.Array("$repeat"); ok {
		text, count := repeat.At(0).(string), repeat.At(1).(jsonx.Number)
		return strings.Repeat(text, int(count.Float64()))
	}
	return v
}

func (c *comparer) matchText(want, got string) bool {
	if want == got {
		return true
	}
	found := placeholder.FindAllStringIndex(want, -1)
	if found == nil {
		return false
	}
	var pattern strings.Builder
	var names []string
	end := 0
	for _, at := range found {
		name := want[at[0]:at[1]]
		pattern.WriteString(regexp.QuoteMeta(want[end:at[0]]))
		end = at[1]
		kind, _, _ := strings.Cut(strings.Trim(name, "<>"), ":")
		if value, known := c.placeholders[name]; known {
			pattern.WriteString("(" + regexp.QuoteMeta(value) + ")")
		} else {
			pattern.WriteString("(" + placeholders[kind] + ")")
		}
		names = append(names, name)
	}
	pattern.WriteString(regexp.QuoteMeta(want[end:]))
	match := regexp.MustCompile(`(?s)^` + pattern.String() + `$`).FindStringSubmatch(got)
	if match == nil {
		return false
	}
	for i, name := range names {
		if value, known := c.placeholders[name]; known && value != match[i+1] {
			return false
		}
		if name != "" {
			c.placeholders[name] = match[i+1]
		}
	}
	return true
}

func render(v any) string {
	if o, ok := v.(*jsonx.Object); ok && o == nil {
		return "null"
	}
	encoded, err := jsonx.Encode(v)
	if err != nil {
		return fmt.Sprintf("%#v", v)
	}
	if const1K := 1500; len(encoded) > const1K {
		encoded = append(bytes.Clone(encoded[:const1K]), "..."...)
	}
	return string(encoded)
}

// unorderedDiff compares lists regardless of order.
func (c *comparer) unorderedDiff(path string, want, got []any) string {
	rest := slices.Clone(got)
	for _, item := range want {
		i := slices.IndexFunc(rest, func(candidate any) bool { return c.diff(path, item, candidate) == "" })
		if i < 0 {
			return fmt.Sprintf("%s: missing %s\n  got %s", path, render(item), render(jsonx.NewArray(got...)))
		}
		rest = slices.Delete(rest, i, i+1)
	}
	if len(rest) > 0 {
		return fmt.Sprintf("%s: unexpected %s", path, render(jsonx.NewArray(rest...)))
	}
	return ""
}

// Check compares the result or thrown error of a vector using the upstream
// representations of secrets, bytes and nested errors.
func Check(c *testvec.Case, got any, err error) {
	c.Helper()
	want := c.Raw.Field("result")
	if expected, ok := c.Raw.Object("error"); ok {
		if err == nil {
			c.Fatalf("expected %s, got %s", render(expected), render(Value(got)))
		}
		want, got = expected, errorObject(err)
	} else if err != nil {
		c.Fatalf("unexpected error: %v", err)
	}
	cmp := comparer{make(map[string]string)}
	if d := cmp.diff("result", want, Value(got)); d != "" {
		c.Error(d)
	}
}

func decisionValue(v *decision.Response) *jsonx.Object {
	answers := jsonx.NewArray()
	for _, a := range v.Answers {
		item := object("name", a.Name, "type", a.Type)
		switch a.Type {
		case "noul":
			item.Set("noul", a.Noul)
		case "choice", "score":
			if a.Type == "choice" {
				item.Set("choice", a.Choice)
			} else {
				item.Set("score", a.Score)
			}
			item.Set("confidence", a.Confidence)
			probs := jsonx.NewArray()
			for _, p := range a.Probabilities {
				entry := object("value", p.Value, "probability", p.Probability)
				if p.Label != nil {
					entry.Set("label", *p.Label)
				}
				probs.Append(entry)
			}
			item.Set("probabilities", probs)
			if a.Legend != nil {
				item.Set("legend", a.Legend)
			}
		}
		answers.Append(item)
	}
	u := v.Usage
	usage := jsonx.NewObject()
	for k, n := range map[string]*float64{"inputTokens": u.InputTokens, "cachedTokens": u.CachedTokens, "cacheWriteTokens": u.CacheWriteTokens, "outputTokens": u.OutputTokens} {
		if n != nil {
			usage.Set(k, jsonx.Float(*n))
		}
	}
	result := object("raw", v.Raw, "answers", answers, "usage", usage)
	if v.Model != nil {
		result.Set("model", *v.Model)
	}
	if v.Blocked != nil {
		blocked := object("reason", v.Blocked.Reason)
		if v.Blocked.Message != nil {
			blocked.Set("message", *v.Blocked.Message)
		}
		result.Set("blocked", blocked)
	}
	return result
}

// CheckSteps compares asynchronous observations after each action has settled.
// Completions from independent goroutines can arrive in either order.
func CheckSteps(c *testvec.Case, steps *jsonx.Array) {
	c.Helper()
	expected, _ := c.Raw.Array("result")
	if steps.Len() != expected.Len() {
		c.Fatalf("want %d steps, got %d", expected.Len(), steps.Len())
	}
	cmp := comparer{make(map[string]string)}
	for i, v := range steps.All() {
		want := expected.At(i).(*jsonx.Array)
		got := Value(v).(*jsonx.Array)
		label := fmt.Sprintf("step %d (%s)", i, render(want.At(0)))
		if d := cmp.diff(label, want.At(0), got.At(0)); d != "" {
			c.Error(d)
		}
		if d := cmp.unorderedDiff(label, want.Items()[1:], got.Items()[1:]); d != "" {
			c.Error(d)
		}
	}
}
