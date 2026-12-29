package ollama

import (
	"errors"
	"fmt"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

const Kind = "ollama"
const malformed = "Malformed ollama upstream config: "

func baseURLField(v any) (string, error) {
	text, _ := v.(string)
	text = j.Trim(text)
	if text == "" {
		return "", errors.New(malformed + "baseUrl must be a non-empty string")
	}
	u, err := weburl.Parse(text)
	if err != nil || u.Protocol() != "http:" && u.Protocol() != "https:" {
		return "", errors.New(malformed + "baseUrl must be an http(s) URL")
	}
	return text, nil
}

func apiKeyField(v any) (string, error) {
	if v == nil || v == j.Undefined {
		return "", nil
	}
	key, ok := v.(string)
	if !ok {
		return "", errors.New(malformed + "apiKey must be a string")
	}
	return j.Trim(key), nil
}

func cloudUsageField(v any) (bool, error) {
	if v == nil || v == j.Undefined {
		return false, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, errors.New(malformed + "cloudUsage must be a boolean")
	}
	return b, nil
}

func ParseConfig(v any) (*j.Object, error) {
	o, ok := v.(*j.Object)
	if !ok && !j.IsRawNumber(v) {
		return nil, errors.New(malformed + "config must be an object")
	}
	key, err := apiKeyField(o.Field("apiKey"))
	if err != nil {
		return nil, err
	}
	base, err := baseURLField(o.Field("baseUrl"))
	if err != nil {
		return nil, err
	}
	usage, err := cloudUsageField(o.Field("cloudUsage"))
	if err != nil {
		return nil, err
	}
	c := j.NewObject(j.M("baseUrl", base))
	if key != "" {
		c.Set("apiKey", key)
	}
	c.Set("cloudUsage", usage)
	return c, nil
}

var ConfigFromSnapshot = s.NewSnapshotConfigReader(Kind, ParseConfig)

func AssertRecord(record *s.UpstreamRecord) (*s.UpstreamRecord, error) {
	if record.Kind != Kind {
		return nil, fmt.Errorf("Expected ollama upstream record, got %s", record.Kind)
	}
	config, err := ParseConfig(record.Config)
	if err != nil {
		return nil, err
	}
	copy := *record
	copy.Config = config
	return &copy, nil
}

func ValidateManualModels(v any) ([]s.ModelConfig, error) {
	if v == nil || v == j.Undefined {
		v = j.NewArray()
	}
	models, err := s.ModelsField(v, Kind)
	if err != nil {
		return nil, err
	}
	for _, model := range models {
		endpoints, _ := model.Object("endpoints")
		if model.Field("kind") == "rerank" || s.KindForEndpoints(endpoints) == s.Rerank {
			return nil, errors.New(malformed + "rerank models require a custom upstream")
		}
	}
	for _, model := range models {
		if model.Has("decisionTarget") {
			return nil, errors.New(malformed + "decision target is not configurable on this upstream")
		}
	}
	return models, nil
}

func sameRemoteConnection(a, b *s.UpstreamRecord) (bool, error) {
	previous, err := AssertRecord(a)
	if err != nil {
		return false, err
	}
	current, err := AssertRecord(b)
	if err != nil {
		return false, err
	}
	prev, next := previous.Config.(*j.Object), current.Config.(*j.Object)
	return prev.Field("baseUrl") == next.Field("baseUrl") && prev.Field("apiKey") == next.Field("apiKey"), nil
}
