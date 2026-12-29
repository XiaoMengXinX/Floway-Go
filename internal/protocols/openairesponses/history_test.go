package openairesponses_test

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

// The framing buffers its output, which must not show for texts of any length.
func TestWriteValueLongText(t *testing.T) {
	t.Parallel()
	for _, length := range []int{4085, 4086, 4087, 4088, 4095, 4096, 4097, 8192, 100_000} {
		text := strings.Repeat("abcdefg", length/7+1)[:length]
		want := binary.BigEndian.AppendUint64([]byte{0x05, 0x04}, uint64(length))
		want = append(append(want, text...), 0x02, 0x07)
		stream := &recordingStream{}
		if err := openairesponses.WriteValue(stream, jsonx.NewArray(text, true)); err != nil {
			t.Fatal(err)
		}
		if stream.Finalize() != hex.EncodeToString(want) {
			t.Errorf("wrong bytes for a text of length %d", length)
		}
	}
}

var errBlob = errors.New("blob has no hash")

// failingHasher cannot hash blobs.
type failingHasher struct{ recordingHasher }

func (h failingHasher) NewStream(initial openairesponses.HashCheckpoint) openairesponses.HashStream {
	return failingStream{h.recordingHasher.NewStream(initial)}
}

type failingStream struct{ openairesponses.HashStream }

func (failingStream) WriteBlob(jsonx.BlobRef) error { return errBlob }

func TestHistoryReportsStreamErrors(t *testing.T) {
	t.Parallel()
	blob := jsonx.NewText(jsonx.BlobChunk(jsonx.BlobRef{FileKey: "text:x", TextByteLength: 1}))
	message := func(role string, content jsonx.Value, extra ...jsonx.Member) *jsonx.Object {
		return jsonx.NewObject(append([]jsonx.Member{
			jsonx.M("type", "message"), jsonx.M("role", role), jsonx.M("content", content),
		}, extra...)...)
	}
	for name, item := range map[string]*jsonx.Object{
		"item":                 message("user", blob),
		"assistant part":       message("assistant", jsonx.NewArray(jsonx.NewObject(jsonx.M("type", "input_image"), jsonx.M("image_url", blob)))),
		"assistant extra":      message("assistant", "x", jsonx.M("extra", blob)),
		"assistant plain text": message("assistant", blob),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			state, err := openairesponses.NewHistoryState(nil).Advance(failingHasher{}, []*jsonx.Object{item})
			if err == nil {
				// Text of the assistant is only written with the next message.
				_, err = state.Finalize(failingHasher{})
			}
			if !errors.Is(err, errBlob) {
				t.Errorf("got %v", err)
			}
		})
	}
}

// States can be continued in different ways without affecting each other.
func TestHistoryStateIsImmutable(t *testing.T) {
	t.Parallel()
	hasher := recordingHasher{}
	assistant := func(text string) []*jsonx.Object {
		return []*jsonx.Object{jsonx.NewObject(
			jsonx.M("type", "message"), jsonx.M("role", "assistant"),
			jsonx.M("content", jsonx.NewArray(
				jsonx.NewObject(jsonx.M("type", "refusal"), jsonx.M("refusal", text)),
				jsonx.NewObject(jsonx.M("type", "output_text"), jsonx.M("text", text)),
			)),
		)}
	}
	finalize := func(state *openairesponses.HistoryState) string {
		t.Helper()
		hash, err := state.Finalize(hasher)
		if err != nil {
			t.Fatal(err)
		}
		return hash
	}
	advance := func(state *openairesponses.HistoryState, text string) *openairesponses.HistoryState {
		t.Helper()
		next, err := state.Advance(hasher, assistant(text))
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	base := advance(advance(openairesponses.NewHistoryState(nil), "a"), "b")
	before := finalize(base)
	first := advance(base, "c")
	hash := finalize(first)
	advance(base, "d")
	if finalize(first) != hash || finalize(base) != before {
		t.Error("a state changed")
	}
}

func TestPendingAfterBlobError(t *testing.T) {
	h := failingHasher{}
	c := openairesponses.NewHistoryCursor(h, openairesponses.NewHistoryState(nil))
	blob := jsonx.NewText(jsonx.BlobChunk(jsonx.BlobRef{FileKey: "text:x", TextByteLength: 1}))
	if err := c.Feed(jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("role", "assistant"), jsonx.M("content", blob))); err != nil {
		t.Fatal(err)
	}
	if _, err := c.FlushAndFinalize(); !errors.Is(err, errBlob) {
		t.Fatal(err)
	}
	if _, err := c.State().Finalize(h); !errors.Is(err, errBlob) {
		t.Fatal(err)
	}
}

func TestPendingAfterNextItemFails(t *testing.T) {
	c := openairesponses.NewHistoryCursor(failingHasher{}, openairesponses.NewHistoryState(nil))
	if err := c.Feed(jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("role", "assistant"), jsonx.M("content", "first"))); err != nil {
		t.Fatal(err)
	}
	blob := jsonx.NewText(jsonx.BlobChunk(jsonx.BlobRef{FileKey: "text:x", TextByteLength: 1}))
	if err := c.Feed(jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("role", "user"), jsonx.M("content", blob))); !errors.Is(err, errBlob) {
		t.Fatal(err)
	}
	if !c.State().IsPending() {
		t.Fatal("lost pending assistant message")
	}
}
