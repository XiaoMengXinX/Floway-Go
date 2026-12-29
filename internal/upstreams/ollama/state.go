package ollama

import (
	"slices"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/ollama/shared"
)

var (
	stateKeys       = []string{"usageProbe", "account"}
	accountKeys     = []string{"fetchedAt", "plan", "name", "email"}
	probeKeys       = []string{"attemptedAt", "observation", "error"}
	observationKeys = []string{"fetchedAt", "data"}
)

const statePath = "OllamaUpstreamState"

func closedObject(v any, path string, keys []string) (*j.Object, error) {
	if j.IsRawNumber(v) {
		return nil, j.TypeErrorf("%s has unexpected key 'rawJSON'", path)
	}
	o, ok := v.(*j.Object)
	if !ok {
		return nil, j.TypeErrorf("%s must be a plain object", path)
	}
	for k := range o.All() {
		if !slices.Contains(keys, k) {
			return nil, j.TypeErrorf("%s has unexpected key '%s'", path, k)
		}
	}
	return o, nil
}

func assertUnixMs(v any, path string) error {
	if _, ok := j.ReadFinite(v); !ok || j.IsRawNumber(v) {
		return j.TypeErrorf("%s must be a finite number", path)
	}
	return nil
}

func assertOptionalString(v any, path string) error {
	if _, ok := v.(string); !ok && v != nil && v != j.Undefined {
		return j.TypeErrorf("%s must be a string", path)
	}
	return nil
}

func assertObservation(v any) error {
	const path = statePath + ".usageProbe.observation"
	o, err := closedObject(v, path, observationKeys)
	if err != nil {
		return err
	}
	if err = assertUnixMs(o.Field("fetchedAt"), path+".fetchedAt"); err != nil {
		return err
	}
	_, err = shared.ReadAccountUsage(o.Field("data"))
	return err
}

func assertProbe(v any) error {
	const path = statePath + ".usageProbe"
	p, err := closedObject(v, path, probeKeys)
	if err != nil {
		return err
	}
	if err = assertUnixMs(p.Field("attemptedAt"), path+".attemptedAt"); err != nil {
		return err
	}
	if obs, _ := p.Get("observation"); obs != nil && obs != j.Undefined {
		if err = assertObservation(obs); err != nil {
			return err
		}
	}
	return assertOptionalString(p.Field("error"), path+".error")
}

func assertAccount(v any) error {
	const path = statePath + ".account"
	a, err := closedObject(v, path, accountKeys)
	if err != nil {
		return err
	}
	if err = assertUnixMs(a.Field("fetchedAt"), path+".fetchedAt"); err != nil {
		return err
	}
	for _, k := range accountKeys[1:] {
		if err = assertOptionalString(a.Field(k), path+"."+k); err != nil {
			return err
		}
	}
	return nil
}

func AssertUpstreamState(v any) error {
	o, err := closedObject(v, statePath, stateKeys)
	if err != nil {
		return err
	}
	if p, _ := o.Get("usageProbe"); p != nil && p != j.Undefined {
		if err = assertProbe(p); err != nil {
			return err
		}
	}
	if a, _ := o.Get("account"); a != nil && a != j.Undefined {
		return assertAccount(a)
	}
	return nil
}

func EmptyUpstreamState() *j.Object { return j.NewObject(j.M("usageProbe", nil), j.M("account", nil)) }
func ReadUpstreamState(v any) (*j.Object, error) {
	state := EmptyUpstreamState()
	if v == nil || v == j.Undefined {
		return state, nil
	}
	if err := AssertUpstreamState(v); err != nil {
		return nil, err
	}
	raw := v.(*j.Object)
	for _, key := range stateKeys {
		o, ok := raw.Object(key)
		if !ok {
			continue
		}
		keys := probeKeys
		if key == "account" {
			keys = accountKeys
		}
		entry := j.NewObject()
		for _, field := range keys {
			value, _ := o.Get(field)
			if value == j.Undefined {
				value = nil
			}
			entry.Set(field, value)
		}
		state.Set(key, entry)
	}
	return state, nil
}
