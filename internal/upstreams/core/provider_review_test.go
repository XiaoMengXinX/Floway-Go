package core

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func TestClaudeCodeEncoding(t *testing.T) {
	user := jsonx.NewObject(jsonx.M("role", "user"), jsonx.M("content", "abcd"+jsonx.FromUTF16([]uint16{0xd800})))
	payload := jsonx.NewObject(jsonx.M("messages", jsonx.NewArray(user)))
	if got, err := ComputeCcVersionFingerprint("2.1.333", payload, nil); got != "1fb" || err != nil {
		t.Fatal(got, err)
	}
	if got, err := claudeCodeSessionIDForPayload("u", payload, nil); got != "0b7f4593-873d-491b-b0a2-081e97f95249" || err != nil {
		t.Fatal(got, err)
	}
	if IsLeanPromptModel("claude-opuſ-5") || !IsLeanPromptModel("CLAUDE-OPUS-5") {
		t.Error("lean template selection")
	}
	if resemblesIdentity("You are an interactive agent that helps users" + strings.Repeat("İ", 45)) {
		t.Error("unexpected identity match")
	}
}
func TestClaudeCodeBeta(t *testing.T) {
	input := ClaudeCodeProfileInput{CountTokens: true, Model: jsonx.NewObject(jsonx.M("upstreamModelId", "haiku")), Payload: jsonx.NewObject(jsonx.M("max_tokens", jsonx.Int(1))), Headers: pipeline.Headers{pipeline.Plain("user-agent", "claude-cli/2.1.333"), pipeline.Plain("x-app", "cli"), pipeline.Plain("anthropic-version", "v")}}
	for _, beta := range []string{" ", "x\ny", "中", "valid"} {
		input.AnthropicBeta = []string{beta}
		got, err := ShapeClaudeCodeRequest(t.Context(), input)
		if (err != nil) != (beta == "x\ny" || beta == "中") || got.Shaped != (beta == "valid") {
			t.Errorf("%q: shaped %v, err %v", beta, got.Shaped, err)
		}
	}
	h := BuildClaudeCodeReshapedHeaders("haiku", ClaudeCodeReshapedHeadersOptions{AnthropicBeta: []string{"\ufeffx"}})
	if beta, _, err := h.Get("anthropic-beta"); err != nil || !strings.HasSuffix(beta, ",x") {
		t.Fatal(beta, err)
	}
}
func TestProviderDiscardErrors(t *testing.T) {
	refused := errors.New("refused")
	for _, kind := range []string{"buffered", "decode", "session"} {
		t.Run(kind, func(t *testing.T) {
			host := pipeline.NewHost(t.Context(), pipeline.HostOptions{WaitUntil: func(*pipeline.Task) error { return refused }})
			defer host.Close()
			scope := &pipeline.StageScope{Scope: host.Scope}
			bodyErr := errors.New("body")
			switch kind {
			case "buffered":
				source, err := pipeline.NewStream(scope, pipeline.StreamOptions{}, func(_ context.Context, _ *pipeline.StageScope, y pipeline.Yield[[]byte]) error {
					y.Err(bodyErr)
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := frameResponse(scope, RawResponse{Head: ResponseHead{Status: 200}, Body: &source}); err != refused {
					t.Fatal(err)
				}
			case "decode":
				source, err := pipeline.NewStream(scope, pipeline.StreamOptions{}, func(_ context.Context, _ *pipeline.StageScope, y pipeline.Yield[common.SSEFrame]) error {
					y.Ok(common.SSEFrame{})
					y.Ok(common.SSEFrame{})
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				out, err := decodeStream(scope, source, func(_ context.Context, frames iter.Seq2[common.SSEFrame, error]) iter.Seq2[int, error] {
					return func(func(int, error) bool) {
						for range frames {
							break
						}
					}
				})
				if err != nil {
					t.Fatal(err)
				}
				reader, err := out.Open(scope)
				if err != nil {
					t.Fatal(err)
				}
				if _, _, err := reader.Next(); err != refused {
					t.Fatal(err)
				}
			case "session":
				source, err := pipeline.NewStream(scope, pipeline.StreamOptions{}, func(_ context.Context, _ *pipeline.StageScope, y pipeline.Yield[*jsonx.Object]) error {
					y.Err(bodyErr)
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				out, err := new(sessionWriter).wrap(&pipeline.BranchScope{StageScope: *scope}, source)
				if err != nil {
					t.Fatal(err)
				}
				reader, err := out.Open(scope)
				if err != nil {
					t.Fatal(err)
				}
				if item, ok, err := reader.Next(); !ok || err != nil || item.Err != bodyErr {
					t.Fatal(item, ok, err)
				}
				if _, _, err := reader.Next(); err != refused {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestExplicitEmptyStageNames(t *testing.T) {
	for _, stage := range []pipeline.Stage{
		NewBuildHTTPRequestStage(AlphaSearch, BuildHTTPRequestOptions{NameSet: true}),
		NewDecodeProtocolResponseStage(AlphaSearch, DecodeResponseOptions{NameSet: true}),
		NewDecodeOpenAIResponsesStage(DecodeOpenAIResponsesOptions{NameSet: true}),
		NewNamedFilterInboundHeadersStage(""),
		NewSendResponsesWebSocketStage(SendResponsesWebSocketOptions{NameSet: true}),
	} {
		if stage.Name() != "" {
			t.Error(stage.Name())
		}
	}
}
func TestDiscardBodySourceCause(t *testing.T) {
	var discarded error
	x := responsesExchange{ctx: t.Context(), request: &capturedRequest{recorder: discardRecorder{}}, socket: WebSocketHandle{Discard: func(err error) { discarded = err }}}
	inner := sourceError("inner")
	if _, err := x.sendFailure(fmt.Errorf("outer: %w", inner)); err != inner || discarded != inner {
		t.Fatalf("error %v, discarded %v", err, discarded)
	}
}

type missingProfileStore struct {
	jsonx.BlobStore
	keys chan string
}

func (s missingProfileStore) Get(_ context.Context, key string) ([]byte, error) {
	s.keys <- key
	return nil, nil
}
func TestConcurrentProfileReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := missingProfileStore{keys: make(chan string, 3)}
		parts := jsonx.NewArray()
		for _, key := range []string{"a", "b"} {
			text := jsonx.NewText(jsonx.BlobChunk(jsonx.BlobRef{FileKey: key, Encoding: jsonx.BlobUTF8, RawByteLength: 1, TextByteLength: 1}))
			parts.Append(jsonx.NewObject(jsonx.M("type", "text"), jsonx.M("text", text)))
		}
		user := jsonx.NewObject(jsonx.M("role", "user"), jsonx.M("content", parts))
		_, err := ApplyClaudeCodeMimicry(t.Context(), jsonx.NewObject(jsonx.M("messages", jsonx.NewArray(user))), jsonx.NewObject(), "u", store)
		synctest.Wait()
		if err == nil || err.Error() != "External lazy-text blob missing: a" || len(store.keys) != 2 || <-store.keys != "a" || <-store.keys != "b" {
			t.Fatalf("reads %d, err %v", len(store.keys), err)
		}
	})
}
