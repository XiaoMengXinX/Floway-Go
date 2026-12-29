// Package vertex connects manually configured models to Vertex AI.
package vertex

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	vertexshared "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/vertex/shared"
)

const malformed = "Malformed vertex upstream config: "

var projectIDPattern = regexp.MustCompile("^(?:[a-z0-9.-]+:)?[a-z][a-z0-9-]{4,28}[a-z0-9]$")
var locationPattern = regexp.MustCompile("^[a-z][a-z0-9-]*[a-z0-9]$")

func optionalTrimmedString(v jsonx.Value, label string) (string, error) {
	if v == jsonx.Undefined {
		return "", nil
	}
	text, ok := v.(string)
	if !ok {
		return "", fmt.Errorf(malformed+"%s must be a string", label)
	}
	return jsonx.Trim(text), nil
}

type ParsedConfig struct {
	Config      *jsonx.Object
	Credentials *jsonx.Object
}

func ParseUpstreamConfig(value jsonx.Value) (ParsedConfig, error) {
	raw, ok := value.(*jsonx.Object)
	if !ok {
		return ParsedConfig{}, errors.New(malformed + "config must be an object")
	}
	text, err := optionalTrimmedString(raw.Field("credentials"), "credentials")
	if err != nil {
		return ParsedConfig{}, err
	}
	if text == "" {
		return ParsedConfig{}, errors.New(malformed + "credentials is required")
	}
	credentials, err := ParseCredentials(text)
	if err != nil {
		return ParsedConfig{}, err
	}
	location, err := optionalTrimmedString(raw.Field("location"), "location")
	if err != nil {
		return ParsedConfig{}, err
	}
	if location == "" {
		return ParsedConfig{}, errors.New(malformed + "location is required")
	}
	if !locationPattern.MatchString(location) {
		return ParsedConfig{}, fmt.Errorf(malformed+"location %s is not a Vertex AI location", location)
	}
	project, err := optionalTrimmedString(raw.Field("projectId"), "projectId")
	if err != nil {
		return ParsedConfig{}, err
	}
	if project == "" {
		project = CredentialsProjectID(credentials)
	}
	if project == "" {
		return ParsedConfig{}, errors.New(malformed + "projectId is required when the credentials name no project")
	}
	if !projectIDPattern.MatchString(project) {
		return ParsedConfig{}, fmt.Errorf(malformed+"projectId %s is not a Google Cloud project id", project)
	}
	config := jsonx.NewObject(jsonx.M("projectId", project), jsonx.M("location", location), jsonx.M("credentials", text))
	return ParsedConfig{config, credentials}, nil
}

func ParseUpstreamRecord(r *shared.UpstreamRecord) (*shared.UpstreamRecord, *jsonx.Object, error) {
	if r.Kind != "vertex" {
		return nil, nil, fmt.Errorf("Expected vertex upstream record, got %s", r.Kind)
	}
	parsed, err := ParseUpstreamConfig(r.Config)
	if err != nil {
		return nil, nil, err
	}
	record := *r
	record.Config = parsed.Config
	return &record, parsed.Credentials, nil
}

func AssertUpstreamRecord(r *shared.UpstreamRecord) (*shared.UpstreamRecord, error) {
	record, _, err := ParseUpstreamRecord(r)
	return record, err
}

var ParseUpstreamSnapshot = shared.NewSnapshotConfigReader("vertex", ParseUpstreamConfig)

func StateSurvivesConfigChange(previous, next jsonx.Value) (bool, error) {
	parsed, err := ParseUpstreamConfig(previous)
	if err != nil {
		return false, err
	}
	return parsed.Config.Field("credentials") == next.(*jsonx.Object).Field("credentials"), nil
}

func ValidateManualModels(raw jsonx.Value) ([]shared.ModelConfig, error) {
	models, err := shared.ModelsField(raw, "vertex")
	if err != nil {
		return nil, err
	}
	if len(models) == 0 {
		return nil, errors.New(malformed + "models must be a non-empty array")
	}
	for _, m := range models {
		if m.Field("kind") == "decision" && m.Has("decisionTarget") {
			return nil, errors.New(malformed + "decision target is not configurable on this upstream")
		}
	}
	for _, m := range models {
		if err := vertexshared.AssertManualModel(m); err != nil {
			return nil, fmt.Errorf(malformed+"%w", err)
		}
	}
	return models, nil
}
