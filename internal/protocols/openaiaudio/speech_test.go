package openaiaudio

import (
	"context"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func TestDecodeSpeechStream(t *testing.T) {
	const delta = `{"type":"speech.audio.delta","audio":"abc"}`
	for _, tc := range []struct {
		name, terminal    string
		sealed, shouldErr bool
		count             int
	}{
		{"speech done", `{"type":"speech.audio.done"}`, true, false, 2},
		{"in-band error", `{"error":{"message":"bad audio"}}`, true, false, 2},
		{"SSE DONE is incomplete", "[DONE]", true, true, 1},
		{"unframed EOF is incomplete", "", false, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			count, reachedEOF, gotErr := 0, false, false
			source := func(yield func(common.SSEFrame, error) bool) {
				if !yield(common.NewSSEFrame(delta), nil) {
					return
				}
				if tc.terminal != "" && !yield(common.NewSSEFrame(tc.terminal), nil) {
					return
				}
				reachedEOF = true
			}
			for item, err := range DecodeSpeechStream(context.Background(), source) {
				if err != nil {
					gotErr = true
					continue
				}
				if count == 0 && !IsSpeechDelta(item.Event) {
					t.Fatal("missing speech delta")
				}
				count++
			}
			if count != tc.count || gotErr != tc.shouldErr || reachedEOF == tc.sealed {
				t.Fatalf("count %d, error %v, read to EOF %v", count, gotErr, reachedEOF)
			}
		})
	}
}
