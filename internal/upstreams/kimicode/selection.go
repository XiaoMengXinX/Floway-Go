package kimicode

import (
	"fmt"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type Selection struct {
	ModelID any
	Lane    string
}

func SelectModel(m s.Model, fast bool) (*Selection, error) {
	upstreamData := m.Field("upstreamData")
	if fast {
		data, err := common.ReadableObject(upstreamData, "fastModelId")
		if err != nil {
			return nil, err
		}
		if id := data.Field("fastModelId"); id != j.Undefined {
			return &Selection{id, "fast"}, nil
		}
	}
	data, err := common.ReadableObject(upstreamData, "standardModelId")
	if err != nil {
		return nil, err
	}
	if id := data.Field("standardModelId"); id != j.Undefined {
		return &Selection{id, "standard"}, nil
	}
	return nil, nil
}

func fastModeRequired(m s.Model, setting string) error {
	return fmt.Errorf("'%s' is only available with fast mode selected; set `%s`.", m.Field("id"), setting)
}

func SelectOpenAIModel(m s.Model, tier any) (*Selection, error) {
	t, _ := tier.(string)
	choice, err := SelectModel(m, common.IsFastServiceTier(t))
	if err != nil {
		return nil, err
	}
	if choice == nil {
		return nil, fastModeRequired(m, `service_tier: "priority"`)
	}
	return choice, nil
}

func SelectMessagesModel(m s.Model, speed any) (*Selection, error) {
	choice, err := SelectModel(m, speed == "fast")
	if err != nil {
		return nil, err
	}
	if speed == "fast" && (choice == nil || choice.Lane != "fast") {
		return nil, fmt.Errorf("'%s' does not support fast mode; omit `speed` or set `speed: \"standard\"`.", m.Field("id"))
	}
	if choice == nil {
		return nil, fastModeRequired(m, `speed: "fast"`)
	}
	return choice, nil
}
