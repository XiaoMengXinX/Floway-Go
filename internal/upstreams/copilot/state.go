package copilot

import (
	"slices"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/copilot/shared"
)

var stateKeys = []string{"knownModels", "copilotToken", "quotaSnapshot", "seat"}
var tokenKeys = []string{"token", "expiresAt", "baseUrl"}
var snapshotKeys = []string{"fetchedAt", "data"}

func stateObject(v any) *j.Object {
	if n, ok := v.(j.Number); ok && n.IsRaw() {
		return j.NewObject(j.M("rawJSON", n.String()))
	}
	o, _ := v.(*j.Object)
	return o
}

func isFiniteNumber(v any) bool {
	_, ok := j.ReadFinite(v)
	return ok && !j.IsRawNumber(v)
}

func checkKeys(o *j.Object, path string, keys []string) error {
	if o == nil {
		return j.TypeErrorf("%s must be a plain object", path)
	}
	if keys != nil {
		for k := range o.All() {
			if !slices.Contains(keys, k) {
				return j.TypeErrorf("%s has unexpected key '%s'", path, k)
			}
		}
	}
	return nil
}

func assertToken(o *j.Object, path string) error {
	if err := checkKeys(o, path, tokenKeys); err != nil {
		return err
	}
	if text(o, "token") == "" {
		return j.TypeErrorf("%s.token must be a non-empty string", path)
	}
	if !isFiniteNumber(o.Field("expiresAt")) {
		return j.TypeErrorf("%s.expiresAt must be a finite number", path)
	}
	if text(o, "baseUrl") == "" {
		return j.TypeErrorf("%s.baseUrl must be a non-empty string", path)
	}
	return nil
}

func assertSnapshot(o *j.Object, slot, path string) error {
	keys := snapshotKeys
	field := "data"
	if slot == "knownModels" {
		keys = nil
		field = "models"
	}
	if err := checkKeys(o, path, keys); err != nil {
		return err
	}
	if !isFiniteNumber(o.Field("fetchedAt")) {
		return j.TypeErrorf("%s.fetchedAt must be a finite number", path)
	}
	data := stateObject(o.Field(field))
	if data == nil {
		return j.TypeErrorf("%s.%s must be a plain object", path, field)
	}
	if slot != "quotaSnapshot" {
		return nil
	}
	q := stateObject(data.Field("quotas"))
	if q == nil {
		return j.TypeErrorf("%s.data.quotas must be a plain object", path)
	}
	for id, x := range q.All() {
		d := stateObject(x)
		if d == nil {
			return j.TypeErrorf("%s.data.quotas.%s must be a plain object", path, id)
		}
		e, ok := d.Number("entitlement")
		u, b := d.Bool("unlimited")
		if !ok || j.IsRawNumber(e) || !b {
			return j.TypeErrorf("%s.data.quotas.%s must include numeric entitlement and boolean unlimited", path, id)
		}
		if err := shared.AssertCanonicalQuotaUnlimited(e.Float64(), u); err != nil {
			return err
		}
	}
	return nil
}

func AssertUpstreamState(raw any) error {
	o := stateObject(raw)
	const root = "CopilotUpstreamState"
	if err := checkKeys(o, root, stateKeys); err != nil {
		return err
	}
	for _, slot := range stateKeys {
		v := o.Field(slot)
		if v == nil || v == j.Undefined {
			continue
		}
		path := root + "." + slot
		var err error
		if slot == "copilotToken" {
			err = assertToken(stateObject(v), path)
		} else {
			err = assertSnapshot(stateObject(v), slot, path)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func EmptyUpstreamState() *j.Object {
	o := j.NewObject()
	for _, k := range stateKeys {
		o.Set(k, nil)
	}
	return o
}

func ReadUpstreamState(raw any) (*j.Object, error) {
	out := EmptyUpstreamState()
	if raw == nil || raw == j.Undefined {
		return out, nil
	}
	if err := AssertUpstreamState(raw); err != nil {
		return nil, err
	}
	for key, val := range stateObject(raw).All() {
		if val != j.Undefined {
			out.Set(key, val)
		}
	}
	return out, nil
}
