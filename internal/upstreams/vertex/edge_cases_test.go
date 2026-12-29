package vertex

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestRawExpiry(t *testing.T) {
	n, _ := j.RawNumber("9007199254740993")
	entry := j.NewObject(j.M("token", "t"), j.M("expiresAt", n))
	if _, err := ReadUpstreamState(j.NewObject(j.M("accessToken", entry))); err == nil {
		t.Fatal("accepted raw expiry")
	}
}

func TestStripModelField(t *testing.T) {
	body := j.NewObject(j.M("model", "m"), j.M("__proto__", j.NewObject()), j.M("messages", j.NewArray()))
	got := stripModelField(body)
	if got.Len() != 1 || !got.Has("messages") || body.Len() != 3 {
		t.Fatal(got)
	}
}
