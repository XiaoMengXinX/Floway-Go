package shared

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	dates "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func Object(v any, path string) (*j.Object, error) {
	if n, ok := v.(j.Number); ok && n.IsRaw() {
		return j.NewObject(j.M("rawJSON", n.String())), nil
	}
	o, ok := v.(*j.Object)
	if !ok {
		return nil, j.TypeErrorf("%s must be an object", path)
	}
	return o, nil
}

func String(v any, path string, allowEmpty bool) (string, error) {
	s, ok := v.(string)
	if !allowEmpty && s == "" {
		return "", j.TypeErrorf("%s must be a nonempty string", path)
	}
	if !ok {
		return "", j.TypeErrorf("%s must be a string", path)
	}
	return s, nil
}

func Number(v any, path string) (j.Number, error) {
	if _, ok := j.ReadFinite(v); !ok || j.IsRawNumber(v) {
		return j.Number{}, j.TypeErrorf("%s must be a finite number", path)
	}
	return v.(j.Number), nil
}

func Timestamp(v any, path string) (string, error) {
	s, err := String(v, path, false)
	if err != nil {
		return "", err
	}
	if _, ok := dates.ParseDate(s); !ok {
		return "", j.TypeErrorf("%s must be an ISO timestamp", path)
	}
	return s, nil
}

var WindowSeconds = map[string]*float64{"five_hour": new(18000.0), "weekly": new(604800.0), "monthly": nil}
var windowFields = []struct{ id, key string }{{"five_hour", "limit_5h"}, {"weekly", "limit_7d"}, {"monthly", "limit_month_total"}}

func ratio(v any, path string) (j.Number, error) {
	if s, ok := v.(string); ok && j.Trim(s) != "" {
		v = j.Float(zodx.ToNumber(s))
	}
	n, err := Number(v, path)
	if n.Float64() < 0 {
		return n, j.RangeErrorf("%s must be nonnegative", path)
	}
	return n, err
}

func optionalEntry(v any, path string) (*j.Object, error) {
	if v == nil || v == j.Undefined {
		return nil, nil
	}
	return Object(v, path)
}

func ReadUsage(v any) (*j.Object, error) {
	const path = "Kimi Code usages"
	body, err := Object(v, path)
	if err != nil {
		return nil, err
	}
	entries, err := Object(body.Field("usages"), path+".usages")
	if err != nil {
		return nil, err
	}
	windows := j.NewArray()
	var monthly any
	for _, f := range windowFields {
		p := path + "." + f.key
		entry, err := optionalEntry(entries.Field(f.key), p)
		if err != nil {
			return nil, err
		}
		if entry == nil {
			continue
		}
		used, err := ratio(entry.Field("used_ratio"), p+".used_ratio")
		if err != nil {
			return nil, err
		}
		reset, err := Timestamp(entry.Field("reset_time"), p+".reset_time")
		if err != nil {
			return nil, err
		}
		windows.Append(j.NewObject(j.M("id", f.id), j.M("usedRatio", used), j.M("resetsAt", reset)))
		if f.id == "monthly" {
			const code = path + ".limit_month_code"
			extra, err := optionalEntry(entries.Field("limit_month_code"), code)
			if err != nil {
				return nil, err
			}
			if extra != nil {
				monthly, err = ratio(extra.Field("used_ratio"), code+".used_ratio")
				if err != nil {
					return nil, err
				}
			}
		}
	}
	return j.NewObject(j.M("windows", windows), j.M("monthlyCodeUsedRatio", monthly)), nil
}
