package kimicode

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/kimicode/shared"
)

const Kind = "kimi-code"

func ParseConfig(v any) (*j.Object, error) {
	o, err := shared.Object(v, "Malformed kimi-code upstream config")
	if err != nil {
		return nil, err
	}
	region, _ := o.String("region")
	if region != "china" && region != "overseas" {
		return nil, j.TypeErrorf("Malformed kimi-code upstream config: region must be china or overseas")
	}
	key, err := shared.String(o.Field("apiKey"), "Malformed kimi-code upstream config: apiKey", false)
	if err != nil {
		return nil, err
	}
	return j.NewObject(j.M("region", region), j.M("apiKey", key)), nil
}

func AssertRecord(record *s.UpstreamRecord) (*s.UpstreamRecord, error) {
	if record.Kind != Kind {
		return nil, j.TypeErrorf("Expected kimi-code upstream record, got %s", record.Kind)
	}
	c, err := ParseConfig(record.Config)
	if err != nil {
		return nil, err
	}
	copy := *record
	copy.Config = c
	return &copy, nil
}

var ConfigFromSnapshot = s.NewSnapshotConfigReader(Kind, ParseConfig)

func StateSurvivesConfigChange(previous, next any) (bool, error) {
	prev, err := ParseConfig(previous)
	if err != nil {
		return false, err
	}
	current, _ := next.(*j.Object)
	return prev.Field("apiKey") == current.Field("apiKey"), nil
}
