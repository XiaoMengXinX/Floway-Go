package azure

import (
	"errors"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func ParseUpstreamConfig(raw jsonx.Value) (*jsonx.Object, error) {
	config, ok := raw.(*jsonx.Object)
	if !ok {
		return nil, errors.New("Malformed azure upstream config: config must be an object")
	}
	endpoint, err := EndpointField(config.Field("endpoint"), "azure upstream config: endpoint")
	if err != nil {
		return nil, err
	}
	key, err := shared.NonEmptyStringField(config.Field("apiKey"), "azure upstream config: apiKey")
	if err != nil {
		return nil, err
	}
	return jsonx.NewObject(jsonx.M("endpoint", endpoint), jsonx.M("apiKey", key)), nil
}

func AssertUpstreamRecord(record *shared.UpstreamRecord) (*shared.UpstreamRecord, error) {
	if record.Kind != "azure" {
		return nil, fmt.Errorf("Expected azure upstream record, got %s", record.Kind)
	}
	config, err := ParseUpstreamConfig(record.Config)
	if err != nil {
		return nil, err
	}
	r := *record
	r.Config = config
	return &r, nil
}

var ParseConfigFromSnapshot = shared.NewSnapshotConfigReader("azure", ParseUpstreamConfig)

func ValidateManualModels(raw jsonx.Value) ([]shared.ModelConfig, error) {
	models, err := shared.ModelsField(raw, "azure")
	if err != nil {
		return nil, err
	}
	if len(models) == 0 {
		return nil, errors.New("Malformed azure upstream config: models must be a non-empty array")
	}
	for _, m := range models {
		if m.Field("kind") == "rerank" {
			return nil, errors.New("Malformed azure upstream config: rerank models require a custom upstream")
		}
	}
	for _, m := range models {
		if m.Field("kind") == "decision" && m.Has("decisionTarget") {
			return nil, errors.New("Malformed azure upstream config: decision target is not configurable on this upstream")
		}
	}
	return models, nil
}
