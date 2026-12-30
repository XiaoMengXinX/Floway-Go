package custom

import "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"

func parseCreatedAt(text string) (int64, bool) {
	t, ok := shared.ParseDate(text)
	return t.Unix(), ok
}
