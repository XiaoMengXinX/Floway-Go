// Package shared defines Vertex model IDs and their serving endpoints.
package shared

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var GenerationEndpointKeys = []string{"openaiChatCompletions", "anthropicMessages", "geminiGenerateContent"}
var endpointKeys = append(GenerationEndpointKeys, "decision")
var endpointSet = func() map[string]bool {
	keys := make(map[string]bool, len(endpointKeys))
	for _, key := range endpointKeys {
		keys[key] = true
	}
	return keys
}()

func IsEndpointKey(key string) bool { return endpointSet[key] }

type ModelID struct {
	Publisher, Model string
	HasPublisher     bool
}

func SplitModelID(id string) ModelID {
	publisher, model, ok := strings.Cut(id, "/")
	if !ok {
		return ModelID{Model: id}
	}
	return ModelID{Publisher: publisher, Model: model, HasPublisher: true}
}

func (p ModelID) valid() bool {
	return (!p.HasPublisher || jsonx.Trim(p.Publisher) != "") && jsonx.Trim(p.Model) != "" && !strings.Contains(p.Model, "/")
}

func IsValidModelID(id string) bool { return SplitModelID(id).valid() }
func assertModelID(id string) (ModelID, error) {
	p := SplitModelID(id)
	if !p.valid() {
		return p, fmt.Errorf("Vertex model id %s must be a bare model id or publisher/model", id)
	}
	return p, nil
}

func IsAnthropicModelID(id string) bool {
	p := SplitModelID(id)
	return p.valid() && (!p.HasPublisher || p.Publisher == "anthropic")
}

func AssertAnthropicPublisher(id string) (string, error) {
	p, err := assertModelID(id)
	if err != nil {
		return "", err
	}
	if p.HasPublisher && p.Publisher != "anthropic" {
		return "", fmt.Errorf("Vertex model %s is published by %s, not anthropic, so it has no Anthropic Messages surface", id, p.Publisher)
	}
	return p.Model, nil
}

// objectKeys returns the own enumerable keys of value as Object.keys does.
func objectKeys(raw any) ([]string, error) {
	if raw == nil || raw == jsonx.Undefined {
		return nil, jsonx.TypeErrorf("Cannot convert undefined or null to object")
	}
	switch value := raw.(type) {
	case *jsonx.Object:
		if value == nil {
			return nil, jsonx.TypeErrorf("Cannot convert undefined or null to object")
		}
		keys := make([]string, 0, value.Len())
		for key := range value.All() {
			keys = append(keys, key)
		}
		return keys, nil
	case *jsonx.Array:
		if value == nil {
			return nil, jsonx.TypeErrorf("Cannot convert undefined or null to object")
		}
		keys := make([]string, value.Len())
		for i := range keys {
			keys[i] = strconv.Itoa(i)
		}
		return keys, nil
	case []byte:
		keys := make([]string, len(value))
		for i := range keys {
			keys[i] = strconv.Itoa(i)
		}
		return keys, nil
	case string:
		units := jsonx.UTF16Units(value)
		keys := make([]string, len(units))
		for i := range keys {
			keys[i] = strconv.Itoa(i)
		}
		return keys, nil
	case jsonx.Number:
		if value.IsRaw() {
			return []string{"rawJSON"}, nil
		}
		return nil, nil
	}
	return nil, nil
}

func AssertManualModel(m shared.ModelConfig) error {
	id := m.Field("upstreamModelId").(string)
	p, err := assertModelID(id)
	if err != nil {
		return err
	}
	keys, err := objectKeys(m.Field("endpoints"))
	if err != nil {
		return err
	}
	var unknown []string
	for _, key := range keys {
		if !IsEndpointKey(key) {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("model %s declares %s; Vertex AI serves only %s", id, strings.Join(unknown, ", "), strings.Join(endpointKeys, ", "))
	}
	endpoints, _ := m.Field("endpoints").(*jsonx.Object)
	declared := func(key string) bool {
		v, ok := endpoints.Get(key)
		return ok && v != jsonx.Undefined
	}
	switch kind := m.Field("kind"); kind {
	case "decision":
		if len(keys) != 1 || keys[0] != "decision" || !declared("decision") {
			return fmt.Errorf("decision model %s must declare the decision endpoint alone", id)
		}
		if p.HasPublisher {
			return fmt.Errorf("decision model %s must be a bare model id", id)
		}
	case "generation":
		if declared("decision") {
			return fmt.Errorf("generation model %s declares decision; only a decision model declares the decision endpoint", id)
		}
		if declared("anthropicMessages") {
			_, err = AssertAnthropicPublisher(id)
		}
	default:
		text, err := common.ToString(kind)
		if err != nil {
			return err
		}
		return fmt.Errorf("model %s has kind %s; Vertex AI serves only generation and decision models", id, text)
	}
	return err
}
