package common_test

import (
	"context"
	"errors"
	"io"
	"iter"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func chunksOf(chunks ...string) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		for _, chunk := range chunks {
			if !yield([]byte(chunk), nil) {
				return
			}
		}
	}
}

func decodeAll(t *testing.T, chunks ...string) []common.SSEFrame {
	t.Helper()
	var frames []common.SSEFrame
	for frame, err := range common.DecodeSSEFrames(chunksOf(chunks...)) {
		if err != nil {
			t.Fatal(err)
		}
		frames = append(frames, frame)
	}
	return frames
}

func describe(frames []common.SSEFrame) string {
	var out strings.Builder
	for _, frame := range frames {
		event := "none"
		if name, ok := frame.Event.(string); ok {
			event = jsonx.Quote(name)
		}
		out.WriteString(string(frame.Type) + " " + event + " " + jsonx.Quote(frame.Data) + "\n")
	}
	return out.String()
}

func TestDecodeSSEFramesIgnoresChunkBoundaries(t *testing.T) {
	t.Parallel()
	pieces := []string{
		"data: a", "data:", "data", "event: x", "event:", "event", "id: 1", ": note", "{", `{"a":1}`, " {", "[", "}",
		"\n", "\n", "\n", "\r", "\r\n", "\r\n", "\uFEFF", "\u00EF\u00BB\u00BF", "\u0085", "\u2028", "你好", "😀",
		"\xF0\x9F\x98", "\xED\xA0\x80", "\xC3", "\x80", "\xFF", ":", " ", "x",
	}
	random := rand.New(rand.NewPCG(1, 2))
	for range 20000 {
		var text strings.Builder
		for range random.IntN(14) {
			text.WriteString(pieces[random.IntN(len(pieces))])
		}
		want := describe(decodeAll(t, text.String()))
		var chunks []string
		for rest := text.String(); rest != ""; {
			n := 1 + random.IntN(min(4, len(rest)))
			chunks = append(chunks, rest[:n])
			rest = rest[n:]
		}
		if got := describe(decodeAll(t, chunks...)); got != want {
			t.Fatalf("%q in chunks %q:\n%swant\n%s", text.String(), chunks, got, want)
		}
	}
}

func TestDecodeSSEFramesDeliversBeforeReadingOn(t *testing.T) {
	t.Parallel()
	pulled := 0
	source := func(yield func([]byte, error) bool) {
		for _, chunk := range []string{"data: 1\n\ndata: 2\n\n", "data: 3\n\n"} {
			pulled++
			if !yield([]byte(chunk), nil) {
				return
			}
		}
	}
	var at []int
	for range common.DecodeSSEFrames(source) {
		at = append(at, pulled)
	}
	if !slices.Equal(at, []int{1, 1, 2}) {
		t.Errorf("frames were delivered after chunks %v", at)
	}
}

func TestDecodeSSEFramesDoesNotRetainChunks(t *testing.T) {
	t.Parallel()
	buffer := make([]byte, 0, 16)
	source := func(yield func([]byte, error) bool) {
		for _, chunk := range []string{"data: ab", "cd\nda", "ta: ef\n\n"} {
			buffer = append(buffer[:0], chunk...)
			if !yield(buffer, nil) {
				return
			}
			clear(buffer)
		}
	}
	for frame := range common.DecodeSSEFrames(source) {
		if frame.Data != "abcd\nef" {
			t.Errorf("got %q", frame.Data)
		}
	}
}

func TestParseSSEStreamCancelledWhileReading(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reader, writer := io.Pipe()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go io.WriteString(writer, "data: a\n\ndata: lost")
		time.AfterFunc(time.Second, cancel)

		var got []common.SSEFrame
		for frame, err := range common.ParseSSEStream(ctx, reader) {
			if err != nil {
				t.Error(err)
			}
			got = append(got, frame)
		}
		if describe(got) != "sse none \"a\"\n" {
			t.Errorf("got %s", describe(got))
		}
		if _, err := writer.Write([]byte("x")); !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("body is still open: %v", err)
		}
	})
}

// finalReader returns its content together with io.EOF, which io.Reader allows.
type finalReader struct{ content string }

func (r *finalReader) Read(buffer []byte) (int, error) { return copy(buffer, r.content), io.EOF }
func (r *finalReader) Close() error                    { return nil }

func TestParseSSEStreamDataWithEOF(t *testing.T) {
	t.Parallel()
	read := func(cancelAfterFirst bool) string {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var got []common.SSEFrame
		for frame := range common.ParseSSEStream(ctx, &finalReader{"data: a\n\ndata: b"}) {
			got = append(got, frame)
			if cancelAfterFirst {
				cancel()
			}
		}
		return describe(got)
	}
	if got := read(false); got != "sse none \"a\"\nsse none \"b\"\n" {
		t.Errorf("got %s", got)
	}
	if got := read(true); got != "sse none \"a\"\n" {
		t.Errorf("after cancellation got %s", got)
	}
}

func TestDecodeTargetStreamFramesCallbackError(t *testing.T) {
	t.Parallel()
	failure := errors.New("callback")
	closed := false
	source := func(yield func(common.SSEFrame, error) bool) {
		closed = !yield(common.NewSSEFrame("{}"), nil)
	}
	options := common.TargetStreamOptions{OnSSEFrame: func(common.SSEFrame) error { return failure }}
	for _, err := range common.DecodeTargetStreamFrames(t.Context(), source, options) {
		if err != failure {
			t.Errorf("got %v", err)
		}
	}
	if !closed {
		t.Error("source was not closed")
	}
}

func TestDecodeTargetStreamFramesErrorNames(t *testing.T) {
	t.Parallel()
	raw := common.NewSSERawFrame("{bad")
	raw.Event = "ignored"
	for _, test := range []struct {
		frame common.SSEFrame
		where string
	}{
		{common.NewNamedSSEFrame("{bad", "x"), ` for event "x"`},
		{common.NewNamedSSEFrame("{bad", ""), ""},
		{common.NewSSEFrame("{bad"), ` for event "fallback"`},
		{raw, ` for event "fallback"`},
	} {
		source := func(yield func(common.SSEFrame, error) bool) { yield(test.frame, nil) }
		options := common.TargetStreamOptions{Protocol: "Test", MalformedJSONEventName: "fallback", RawFrames: true}
		for _, err := range common.DecodeTargetStreamFrames(t.Context(), source, options) {
			if want := "Malformed upstream Test SSE JSON" + test.where + ": {bad"; err == nil || err.Error() != want {
				t.Errorf("got %v, want %s", err, want)
			}
		}
	}
}

func TestSerializeNamedFrame(t *testing.T) {
	t.Parallel()
	const line = "SSE event name cannot contain CR or LF"
	const conversion = "Cannot convert object to primitive value"
	for name, want := range map[string]string{
		`"x"`: "event: x\n", `5`: "event: 5\n", `true`: "event: true\n", `[]`: "event: \n", `[1,2]`: "event: 1,2\n",
		`[null]`: "event: \n", `{}`: "event: [object Object]\n", `""`: "", `0`: "", `null`: "", `false`: "",
		`["\n"]`: line, `1.0`: conversion, `0.0`: conversion, `[1.0]`: conversion, `{"toString":1}`: conversion,
	} {
		value, err := jsonx.Parse(name)
		if err != nil {
			t.Fatal(err)
		}
		text, err := common.NewNamedSSEFrame("a", value).Serialize()
		if want == line || want == conversion {
			if err == nil || err.Error() != want {
				t.Errorf("%s: got %q, %v", name, text, err)
			}
		} else if err != nil || text != want+"data: a\n\n" {
			t.Errorf("%s: got %q, %v", name, text, err)
		}
	}
}

func TestTextAccumulator(t *testing.T) { // not parallel, which AllocsPerRun requires
	const high, low = "\xED\xA0\xBD", "\xED\xB8\x80"
	for _, parts := range [][]string{
		{"", "a", "", "b"},
		{"하", "한", "글"},
		{"a" + high, low + "b"},
		{high, high, low, low},
		{high, "", low},
	} {
		var text common.TextAccumulator
		for _, part := range parts {
			text.Append(part)
		}
		if want := jsonx.Concat(parts...); text.String() != want {
			t.Errorf("%q: got %q, want %q", parts, text.String(), want)
		}
	}
	var korean common.TextAccumulator
	korean.Append(strings.Repeat("하", 100_000))
	if n := testing.AllocsPerRun(1000, func() { korean.Append("하") }); n > 1 {
		t.Errorf("%v allocations per appended character", n)
	}
}

func TestStringOf(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		`null`: "null", `true`: "true", `1.0`: "1.0", `1.5`: "1.5", `"x"`: "x", `{"a":1}`: "[object Object]", `[]`: "",
		`[1,null,"a",[2,3],{}]`: "1,,a,2,3,[object Object]",
	} {
		value, err := jsonx.Parse(text)
		if err != nil {
			t.Fatal(err)
		}
		if got := common.StringOf(value); got != want {
			t.Errorf("%s: got %q, want %q", text, got, want)
		}
	}
	if got := common.StringOf(jsonx.Undefined); got != "undefined" {
		t.Errorf("undefined: got %q", got)
	}
}

func TestAbortedStreamErrorMapsCancellationReason(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := common.AbortedStreamError(ctx)
	var abort *httpx.AbortError
	if !errors.As(err.Cause, &abort) || abort.Name != "AbortError" || err.Cause.Error() != "This operation was aborted" {
		t.Fatalf("cancelled reason = %#v", err.Cause)
	}
	deadline, cancelDeadline := context.WithDeadline(context.Background(), time.Unix(0, 0))
	cancelDeadline()
	err = common.AbortedStreamError(deadline)
	var timeout *httpx.AbortError
	if !errors.As(err.Cause, &timeout) || timeout.Name != "TimeoutError" || err.Cause.Error() != "The operation was aborted due to timeout" {
		t.Fatalf("timeout reason = %#v", err.Cause)
	}
	reason := errors.New("client disconnected")
	custom, cancelCustom := context.WithCancelCause(context.Background())
	cancelCustom(reason)
	err = common.AbortedStreamError(custom)
	if !errors.Is(err, reason) || err.Cause != reason {
		t.Fatalf("custom reason = %#v", err.Cause)
	}
	active := common.AbortedStreamError(context.Background())
	if active.Cause != nil {
		t.Fatalf("active context reason = %#v", active.Cause)
	}
}
