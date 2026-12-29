package common_test

import (
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func BenchmarkSSEChat128(b *testing.B) {
	const delta = `{"choices":[{"index":0,"delta":{"content":"你"}}]}`
	const event = "data: " + delta + "\n\n"
	wire := strings.Repeat(event, 128)
	b.Run("Parse", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(wire)))
		ctx := b.Context()
		for b.Loop() {
			count := 0
			for frame, err := range common.ParseSSEStream(ctx, io.NopCloser(strings.NewReader(wire))) {
				if err != nil || frame.Data != delta {
					b.Fatalf("frame %v, error %v", frame, err)
				}
				count++
			}
			if count != 128 {
				b.Fatalf("got %d frames", count)
			}
		}
	})
	b.Run("Serialize", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(wire)))
		frame := common.NewSSEFrame(delta)
		for b.Loop() {
			for range 128 {
				got, err := frame.Serialize()
				if err != nil || got != event {
					b.Fatalf("wire %q, error %v", got, err)
				}
			}
		}
	})
}

func TestSSEConsecutiveBlocks(t *testing.T) {
	const wire = "\uFEFFevent: ignored\r\n\r\ndata:\n\n" +
		"event: 名\r\ndata\r\ndata:  你 \r\ndata:\r\n\r\n" +
		"{\r\n  \"error\": \"ouch\"\r\n}\r\n\r\ndata: tail\xf0\x9f"
	want := []common.SSEFrame{
		common.NewSSEFrame(""),
		common.NewNamedSSEFrame("\n 你 \n", "名"),
		common.NewSSERawFrame("{\n  \"error\": \"ouch\"\n}"),
		common.NewSSEFrame("tail�"),
	}
	for i := 0; i <= len(wire); i++ {
		got := decodeAll(t, wire[:i], wire[i:])
		if !slices.Equal(got, want) {
			t.Fatalf("split at byte %d: got %s, want %s", i, describe(got), describe(want))
		}
	}
}

func TestSSESerializeWire(t *testing.T) {
	const payload = "  {\"text\": \"你好\"}  "
	for _, tc := range []struct {
		frame common.SSEFrame
		want  string
	}{
		{common.NewNamedSSEFrame(payload, "delta"), "event: delta\ndata: " + payload + "\n\n"},
		{common.NewSSECommentFrame(payload), ": " + payload + "\n\n"},
		{common.NewSSERawFrame(payload), payload},
		{common.NewSSEFrame("x\ry\r\nz\n"), "data: x\ndata: y\ndata: z\ndata: \n\n"},
	} {
		if got, err := tc.frame.Serialize(); err != nil || got != tc.want {
			t.Fatalf("got %q, %v, want %q", got, err, tc.want)
		}
	}
}
