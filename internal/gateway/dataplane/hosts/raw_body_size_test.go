package hosts

import (
	"io"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

func TestRawBodyReadSize(t *testing.T) {
	for _, tc := range []struct {
		name   string
		length int64
		want   []int
	}{
		{"short", 7, []int{7}},
		{"understated", 1, []int{1, 1, 32768}},
		{"unknown", -1, []int{32768}},
		{"zero", 0, []int{32768}},
		{"large", 1 << 40, []int{32768}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := pipeline.NewHost(t.Context(), pipeline.HostOptions{})
			defer host.DrainBackground()
			defer host.Close()
			r := mockRequest(t.Context(), "POST")
			r.ContentLength = tc.length
			r.Body = io.NopCloser(strings.NewReader("payload"))
			var o inboundOffload
			raw, err := o.rawBody(host, r)
			if err != nil {
				t.Fatal(err)
			}
			reader, err := raw.Open(&host.Scope)
			if err != nil {
				t.Fatal(err)
			}
			var got strings.Builder
			for _, size := range tc.want {
				item, ok, err := reader.Next()
				if err != nil || !ok || item.Err != nil || cap(item.Value) != size {
					t.Fatalf("chunk=%v ok=%v err=%v capacity=%d want %d", item, ok, err, cap(item.Value), size)
				}
				got.Write(item.Value)
			}
			if _, ok, err := reader.Next(); ok || err != nil || got.String() != "payload" {
				t.Fatalf("body=%q ok=%v err=%v", got.String(), ok, err)
			}
		})
	}
}
