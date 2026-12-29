package copilot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const knownModelTTL = 86400000

func EmptyKnownModels() *j.Object {
	return j.NewObject(j.M("fetchedAt", j.Int(0)), j.M("models", j.NewObject()))
}

// parsedString converts a parsed JSON value as JavaScript's String() does.
func parsedString(v any) (string, error) {
	switch v := v.(type) {
	case j.Number:
		return j.FormatFloat(v.Float64()), nil
	case *j.Array:
		items := make([]string, 0, v.Len())
		for _, item := range v.All() {
			if item == nil || item == j.Undefined {
				items = append(items, "")
				continue
			}
			text, err := parsedString(item)
			if err != nil {
				return "", err
			}
			items = append(items, text)
		}
		return strings.Join(items, ","), nil
	case *j.Object:
		if v != nil && v.Has("toString") {
			return "", j.TypeErrorf("Cannot convert object to primitive value")
		}
		return "[object Object]", nil
	}
	return common.ToString(v)
}

// parsedNumber converts a parsed JSON value as JavaScript's Number() does.
func parsedNumber(v any) (float64, error) {
	if n, ok := v.(j.Number); ok {
		return n.Float64(), nil
	}
	if a, ok := v.(*j.Array); ok {
		text, err := parsedString(a)
		if err != nil {
			return 0, err
		}
		return zodx.ToNumber(text), nil
	}
	if o, ok := v.(*j.Object); ok && o != nil && o.Has("toString") {
		return 0, j.TypeErrorf("Cannot convert object to primitive value")
	}
	return zodx.ToNumber(v), nil
}

func propertyReadFailure(v any, property string) error {
	if v == nil {
		return j.TypeErrorf("Cannot read properties of null (reading '%s')", property)
	}
	if v == j.Undefined {
		return j.TypeErrorf("Cannot read properties of undefined (reading '%s')", property)
	}
	return nil
}

func readEntryField(entry any, property string) (any, error) {
	if err := propertyReadFailure(entry, property); err != nil {
		return nil, err
	}
	if o, ok := entry.(*j.Object); ok && o != nil {
		return o.Field(property), nil
	}
	return j.Undefined, nil
}

func objectValues(v any) ([]any, error) {
	if v == nil || v == j.Undefined {
		return nil, j.TypeErrorf("Cannot convert undefined or null to object")
	}
	switch v := v.(type) {
	case *j.Object:
		if v == nil {
			return nil, j.TypeErrorf("Cannot convert undefined or null to object")
		}
		var out []any
		for _, item := range v.All() {
			out = append(out, item)
		}
		return out, nil
	case *j.Array:
		if v == nil {
			return nil, j.TypeErrorf("Cannot convert undefined or null to object")
		}
		return v.Items(), nil
	case string:
		units := j.UTF16Units(v)
		out := make([]any, len(units))
		for i, unit := range units {
			out[i] = j.FromUTF16([]uint16{unit})
		}
		return out, nil
	case j.Number, bool:
		return nil, nil
	default:
		return nil, nil
	}
}

func normalizeParsedJSON(v any) any {
	switch v := v.(type) {
	case j.Number:
		return j.Float(v.Float64())
	case *j.Array:
		if v == nil {
			return nil
		}
		out := j.NewArray()
		for _, item := range v.All() {
			out.Append(normalizeParsedJSON(item))
		}
		return out
	case *j.Object:
		if v == nil {
			return nil
		}
		out := j.NewObject()
		for key, value := range v.All() {
			out.Set(key, normalizeParsedJSON(value))
		}
		return out
	}
	return v
}

func jsStringCodePoints(s string) []any {
	units := j.UTF16Units(s)
	var out []any
	for i := 0; i < len(units); i++ {
		end := i + 1
		if i+1 < len(units) && units[i] >= 0xD800 && units[i] < 0xDC00 && units[i+1] >= 0xDC00 && units[i+1] <= 0xDFFF {
			end = i + 2
		}
		out = append(out, j.FromUTF16(units[i:end]))
		i = end - 1
	}
	return out
}

func ProjectKnownModels(known *j.Object, now int64) (*j.Array, error) {
	var models any = j.Undefined
	if known != nil {
		models = known.Field("models")
	}
	entries, err := objectValues(models)
	if err != nil {
		return nil, err
	}
	out := j.NewArray()
	for _, entry := range entries {
		lastSeen, err := readEntryField(entry, "lastSeenAt")
		if err != nil {
			return nil, err
		}
		value, err := parsedNumber(lastSeen)
		if err != nil {
			return nil, err
		}
		if float64(now)-value < knownModelTTL {
			snapshot, err := readEntryField(entry, "snapshot")
			if err != nil {
				return nil, err
			}
			out.Append(normalizeParsedJSON(snapshot))
		}
	}
	return out, nil
}

func spreadKnownModels(out *j.Object, raw any) {
	switch raw := raw.(type) {
	case *j.Object:
		if raw == nil {
			return
		}
		for key, item := range raw.All() {
			out.Set(key, normalizeParsedJSON(item))
		}
	case *j.Array:
		if raw == nil {
			return
		}
		for i, item := range raw.All() {
			out.Set(strconv.Itoa(i), normalizeParsedJSON(item))
		}
	case string:
		for i, unit := range j.UTF16Units(raw) {
			out.Set(strconv.Itoa(i), j.FromUTF16([]uint16{unit}))
		}
	}
}

func MergeKnownModels(prev, response *j.Object, now int64) (*j.Object, error) {
	models := j.NewObject()
	if prev != nil {
		spreadKnownModels(models, prev.Field("models"))
	}
	var data any = j.Undefined
	if response != nil {
		data = response.Field("data")
	}
	var items []any
	switch d := data.(type) {
	case *j.Array:
		if d != nil {
			items = d.Items()
		}
	case string:
		items = jsStringCodePoints(d)
	default:
		return nil, j.TypeErrorf("response.data is not iterable")
	}
	for _, item := range items {
		id, err := readEntryField(item, "id")
		if err != nil {
			return nil, err
		}
		key, err := parsedString(id)
		if err != nil {
			return nil, err
		}
		if key == "__proto__" && !models.Has(key) {
			continue
		}
		models.Set(key, j.NewObject(j.M("snapshot", normalizeParsedJSON(item)), j.M("lastSeenAt", j.Int(now))))
	}
	for _, key := range append([]string(nil), models.Keys()...) {
		entry := models.Field(key)
		lastSeen, err := readEntryField(entry, "lastSeenAt")
		if err != nil {
			return nil, err
		}
		value, err := parsedNumber(lastSeen)
		if err != nil {
			return nil, err
		}
		if float64(now)-value >= knownModelTTL {
			models.Delete(key)
			continue
		}
		if _, raw := lastSeen.(j.Number); raw {
			if o, ok := entry.(*j.Object); ok && o != nil {
				normalized := o.ShallowCopy()
				normalized.Set("lastSeenAt", j.Float(value))
				models.Set(key, normalized)
			}
		}
	}
	return j.NewObject(j.M("fetchedAt", j.Int(now)), j.M("models", models)), nil
}

func tokenErrorResponse(e *TokenFetchError) (*httpx.Response, error) {
	h := &httpx.Headers{}
	for _, line := range e.Head.Headers {
		h.Append(line.Name, line.Reveal())
	}
	res := &httpx.Response{Status: e.Status, Headers: h}
	var b []byte
	var ct string
	switch e.Body.Kind {
	case common.BodyNone:
		return res, nil
	case common.BodyText:
		b = []byte(e.Body.Text)
		ct = "text/plain;charset=UTF-8"
	case common.BodyBytes:
		b = e.Body.Bytes
	case common.BodyJSON:
		var err error
		b, err = j.Encode(e.Body.Value)
		if err != nil {
			return nil, err
		}
		ct = "application/json"
	}
	if ct != "" && !h.Has("content-type") {
		h.Set("content-type", ct)
	}
	res.Body = io.NopCloser(bytes.NewReader(b))
	return res, nil
}

func parseModelsResponse(raw any) (*j.Object, bool, error) {
	o := obj(raw)
	_, ok := o.String("object")
	data := array(o, "data")
	if !ok || data == nil {
		return nil, false, nil
	}
	for _, m := range data.All() {
		if _, ok := obj(m).String("id"); !ok {
			return nil, false, nil
		}
	}
	return o, true, nil
}

func FetchModels(ctx context.Context, auth Auth, fetch httpx.Fetcher, repo *core.RuntimeRepo) (*j.Object, error) {
	return core.FetchUpstreamModels(func() (*httpx.Response, error) {
		acquired, err := AcquireToken(ctx, auth, fetch, repo, TokenOptions{})
		if err != nil {
			var failure *TokenFetchError
			if errors.As(err, &failure) {
				return tokenErrorResponse(failure)
			}
			return nil, err
		}
		return fetch(ctx, text(acquired.Token, "baseUrl")+"/models", httpx.FetchInit{Method: "GET", Headers: BuildModelAccessHeaders(text(acquired.Token, "token"))})
	}, parseModelsResponse)
}

func GetModels(ctx context.Context, record *s.UpstreamRecord, req core.ModelsRequest) ([]s.Model, error) {
	r, err := AssertUpstreamRecord(record)
	if err != nil {
		return nil, err
	}
	row, err := req.Repo.Upstreams.GetByID(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, fmt.Errorf("Copilot upstream %s disappeared mid-request", r.ID)
	}
	state, err := ReadUpstreamState(row.State)
	if err != nil {
		return nil, err
	}
	res, err := FetchModels(ctx, authFor(r.ID, row.Version, obj(r.Config)), req.Fetcher, req.Repo)
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	merged, err := MergeKnownModels(child(state, "knownModels"), res, now)
	if err != nil {
		return nil, err
	}
	err = req.Repo.Upstreams.SaveState(ctx, r.ID, func(raw any, _ int64) (any, error) {
		current, err := ReadUpstreamState(raw)
		if err != nil {
			return nil, err
		}
		updated, err := MergeKnownModels(child(current, "knownModels"), res, now)
		if err != nil {
			return nil, err
		}
		current.Set("knownModels", updated)
		return current, nil
	})
	if err != nil {
		consoleWarn("Failed to persist Copilot known-models for "+r.ID+":", err)
	}
	projected, err := ProjectKnownModels(merged, now)
	if err != nil {
		return nil, err
	}
	return finalizeModels(projected, r.OptionOverrides)
}
