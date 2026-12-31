package pipeline

import (
	"context"
	"fmt"
	"maps"
	"reflect"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// RunCallOptions controls cancellation for a run.
type RunCallOptions struct {
	Signal             context.Context
	ParentAbortPending bool // as in CallOptions, ignored with an explicit Signal
}

// CallOptions applies to one downstream subtree. A nil map inherits services.
type CallOptions struct {
	Signal   context.Context
	Services map[string]any
	// ServiceSnapshot supplies a typed overlay already merged by the host.
	// Like Services, it is local to one subtree and requires a provides marker.
	ServiceSnapshot any
	// ParentAbortPending marks a synchronous child started before the JS
	// parent delivers a queued abort. It only affects AbortSinceStart.
	ParentAbortPending bool
}

// ServiceSpec declares read and override markers for a step or branch.
type ServiceSpec struct{ Needs, Provides any }

func normalizeStageServices(raw any, label string) (bool, error) {
	var fields *jsonx.Object
	switch v := raw.(type) {
	case ServiceSpec:
		fields = jsonx.NewObject()
		if v.Needs != nil {
			fields.Define("needs", v.Needs)
		}
		if v.Provides != nil {
			fields.Define("provides", v.Provides)
		}
	case *jsonx.Object:
		fields = v
	case map[string]any:
		if v != nil {
			fields = jsonx.NewObject()
			for k, value := range v {
				fields.Define(k, value)
			}
		}
	default:
		return false, validateServiceMarker(raw, label)
	}
	if fields == nil {
		return false, validateServiceMarker(raw, label)
	}
	for key, marker := range fields.All() {
		if key != "needs" && key != "provides" {
			return false, fmt.Errorf("Unknown key %q in %s", key, label)
		}
		if marker != jsonx.Undefined && marker != Service() {
			return false, fmt.Errorf("Invalid services.%s marker in %s; call service<S>()", key, label)
		}
	}
	return fields.Field("provides") == Service(), nil
}

func (e *entry) overrideServices(node *stageNode, options CallOptions) error {
	overrides := options.Services
	if overrides == nil && options.ServiceSnapshot == nil {
		return nil
	}
	if !node.providesServices {
		return fmt.Errorf("Stage %q cannot override services without declaring services.provides", node.name)
	}
	if options.ServiceSnapshot != nil {
		e.services = options.ServiceSnapshot
		return nil
	}
	switch base := e.services.(type) {
	case *jsonx.Object:
		merged := base.ShallowCopy()
		for k, v := range overrides {
			merged.Define(k, v)
		}
		e.services = merged
	case map[string]any:
		merged := make(map[string]any, len(base)+len(overrides))
		maps.Copy(merged, base)
		maps.Copy(merged, overrides)
		e.services = merged
	case nil:
		e.services = maps.Clone(overrides)
	default:
		// Native stages share typed service structs, including embedded services.
		value := reflect.ValueOf(base)
		src := reflect.Indirect(value)
		dst := reflect.New(src.Type())
		dst.Elem().Set(src)
		for key, v := range overrides {
			field := dst.Elem().FieldByName(key)
			if v == nil {
				field.SetZero()
			} else {
				field.Set(reflect.ValueOf(v))
			}
		}
		if value.Kind() == reflect.Pointer {
			e.services = dst.Interface()
		} else {
			e.services = dst.Elem().Interface()
		}
	}
	return nil
}
