// Package upstreammeta reads upstream-specific metadata shared by data plane routes.
package upstreammeta

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

// ReadChatGPTSupportsDisabledReasoning distinguishes an absent flag from false.
func ReadChatGPTSupportsDisabledReasoning(kind string, data jsonx.Value) (*bool, error) {
	o, _ := data.(*jsonx.Object)
	if kind != "chatgpt" || !o.Has("supportsDisabledReasoning") {
		return nil, nil
	}
	flag, ok := o.Bool("supportsDisabledReasoning")
	if !ok {
		return nil, jsonx.TypeErrorf("Invalid supportsDisabledReasoning flag")
	}
	return &flag, nil
}
