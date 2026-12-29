package shared

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const headerPrefix = "anthropic-ratelimit-"

func RateLimitedUntil(snapshot *j.Object, now float64, modelID ...string) *string {
	data, _ := snapshot.Object("data")
	if data.Field("status") != "rejected" {
		return nil
	}
	var latest *string
	consider := func(o *j.Object) {
		if o.Field("status") != "rejected" {
			return
		}
		text, ok := o.String("reset")
		if !ok {
			return
		}
		if t, ok := s.ParseDate(text); ok && float64(t.UnixMilli()) > now {
			now = float64(t.UnixMilli())
			latest = &text
		}
	}
	five, _ := data.Object("fiveHour")
	seven, _ := data.Object("sevenDay")
	consider(five)
	consider(seven)
	claim := data.Field("representativeClaim")
	if claim == "five_hour" || claim == "seven_day" || len(modelID) > 0 && snapshot.Field("modelId") == modelID[0] {
		consider(data)
	}
	return latest
}

func collectRaw(headers pipeline.Headers) (*j.Object, error) {
	var merged httpx.Headers
	for _, line := range headers {
		name := strings.ToLower(line.Name)
		if !strings.HasPrefix(name, headerPrefix) {
			continue
		}
		value, err := line.Value()
		if err != nil {
			return nil, err
		}
		merged.Append(name, strings.Trim(value, " \t\r\n"))
	}
	raw := j.NewObject()
	for _, line := range merged.Lines() {
		raw.Set(line.Name, line.Value)
	}
	return raw, nil
}

func parseNumber(raw any) any {
	if raw == nil {
		return nil
	}
	n := zodx.ToNumber(raw)
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return nil
	}
	return j.Float(n)
}

func parseUnixSecondsToISO(raw any) (any, error) {
	n, ok := parseNumber(raw).(j.Number)
	if !ok {
		return nil, nil
	}
	ms := n.Float64() * 1000
	if math.Abs(ms) > 8.64e15 {
		return nil, j.RangeErrorf("Invalid time value")
	}
	t := time.UnixMilli(int64(ms)).UTC()
	year := fmt.Sprintf("%04d", t.Year())
	if t.Year() < 0 || t.Year() > 9999 {
		year = fmt.Sprintf("%+07d", t.Year())
	}
	return year + t.Format("-01-02T15:04:05.000Z"), nil
}

func parseBoolean(raw any) any {
	str, _ := raw.(string)
	switch strings.ToLower(str) {
	case "true":
		return true
	case "false":
		return false
	}
	return nil
}

type quotaHeaders struct{ raw *j.Object }

func (h quotaHeaders) get(key string) any {
	v, _ := h.raw.Get(headerPrefix + "unified-" + key)
	return v
}

func (h quotaHeaders) window(prefix string) (any, error) {
	status, reset, usage := h.get(prefix+"status"), h.get(prefix+"reset"), h.get(prefix+"utilization")
	var extra any
	switch prefix {
	case "overage-":
		extra = h.get(prefix + "disabled-reason")
	case "7d-":
		extra = h.get(prefix + "surpassed-threshold")
	}
	if status == nil && reset == nil && usage == nil && extra == nil {
		return nil, nil
	}
	iso, err := parseUnixSecondsToISO(reset)
	if err != nil {
		return nil, err
	}
	window := j.NewObject(j.M("status", status), j.M("reset", iso), j.M("utilization", parseNumber(usage)))
	switch prefix {
	case "overage-":
		window.Set("disabledReason", extra)
	case "7d-":
		window.Set("surpassedThreshold", parseBoolean(extra))
	}
	return window, nil
}

func ParseQuotaHeaders(headers pipeline.Headers) (*j.Object, error) {
	raw, err := collectRaw(headers)
	if err != nil {
		return nil, err
	}
	h := quotaHeaders{raw}
	reset, err := parseUnixSecondsToISO(h.get("reset"))
	if err != nil {
		return nil, err
	}
	var available any
	if f := h.get("fallback"); f != nil {
		available = f == "available"
	}
	result := j.NewObject(j.M("status", h.get("status")), j.M("reset", reset), j.M("fallbackAvailable", available),
		j.M("fallbackPercentage", parseNumber(h.get("fallback-percentage"))), j.M("representativeClaim", h.get("representative-claim")))
	for _, w := range []struct{ key, prefix string }{{"overage", "overage-"}, {"fiveHour", "5h-"}, {"sevenDay", "7d-"}} {
		value, err := h.window(w.prefix)
		if err != nil {
			return nil, err
		}
		result.Set(w.key, value)
	}
	result.Set("raw", h.raw)
	return result, nil
}

func isRecord(v any) bool        { return j.IsObject(v) || j.IsRawNumber(v) }
func isFiniteNumber(v any) bool  { _, ok := j.ReadFinite(v); return ok && !j.IsRawNumber(v) }
func isStringOrNull(v any) bool  { _, ok := v.(string); return ok || v == nil }
func isBooleanOrNull(v any) bool { _, ok := v.(bool); return ok || v == nil }
func isNumberOrNull(v any) bool  { return v == nil || isFiniteNumber(v) }

func assertStatus(raw any, path string) error {
	if !isRecord(raw) {
		return j.TypeErrorf("%s must be a plain object", path)
	}
	o, _ := raw.(*j.Object)
	for _, key := range []string{"status", "reset"} {
		if !isStringOrNull(o.Field(key)) {
			return j.TypeErrorf("%s.%s must be a string or null", path, key)
		}
	}
	return nil
}

func assertWindow(raw any, path string) error {
	if err := assertStatus(raw, path); err != nil {
		return err
	}
	o, _ := raw.(*j.Object)
	if !isNumberOrNull(o.Field("utilization")) {
		return j.TypeErrorf("%s.utilization must be a number or null", path)
	}
	return nil
}

func AssertQuotaSnapshot(raw any, path string) error {
	if err := assertStatus(raw, path); err != nil {
		return err
	}
	o, _ := raw.(*j.Object)
	if !isBooleanOrNull(o.Field("fallbackAvailable")) {
		return j.TypeErrorf("%s.fallbackAvailable must be boolean or null", path)
	}
	if !isNumberOrNull(o.Field("fallbackPercentage")) {
		return j.TypeErrorf("%s.fallbackPercentage must be number or null", path)
	}
	if !isStringOrNull(o.Field("representativeClaim")) {
		return j.TypeErrorf("%s.representativeClaim must be a string or null", path)
	}
	for _, key := range []string{"overage", "fiveHour", "sevenDay"} {
		v := o.Field(key)
		if v == nil {
			continue
		}
		if err := assertWindow(v, path+"."+key); err != nil {
			return err
		}
		w, _ := v.(*j.Object)
		if key == "overage" && !isStringOrNull(w.Field("disabledReason")) {
			return j.TypeErrorf("%s.overage.disabledReason must be a string or null", path)
		}
		if key == "sevenDay" && !isBooleanOrNull(w.Field("surpassedThreshold")) {
			return j.TypeErrorf("%s.sevenDay.surpassedThreshold must be boolean or null", path)
		}
	}
	if !isRecord(o.Field("raw")) {
		return j.TypeErrorf("%s.raw must be a plain object", path)
	}
	return nil
}
