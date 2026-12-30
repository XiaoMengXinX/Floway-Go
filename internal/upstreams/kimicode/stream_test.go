package kimicode_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	c "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	v "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/kimicode"
)

func openMappedMessages(t *testing.T, speed string, options p.StreamOptions, produce p.Producer[*j.Object, *p.StageScope]) (*p.Reader[*j.Object], func()) {
	t.Helper()
	response := p.Spec{c.Response.Required()}
	source := p.MustTerminal(p.TerminalDef{Name: "source", Request: p.Spec{c.Payload.Required()}, Response: response,
		Execute: func(_ context.Context, _ p.Record, scope *p.StageScope) (p.Record, error) {
			stream, err := p.NewStream(scope, options, produce)
			return p.NewRecord(c.Response.Of(c.OperationOK(c.ResponseHead{Status: 200}, stream))), err
		}})
	flow, err := p.Compile(p.MustCompose(p.PipelineDef{Name: "mapping", Spaces: []*p.Space{c.AnthropicMessages.Space()},
		Request: p.Spec{c.Payload.Required()}, Response: response, Stages: []p.Stage{v.MapMessagesStreamStage, source}}))
	if err != nil {
		t.Fatal(err)
	}
	host := p.NewHost(t.Context(), p.HostOptions{})
	call := host.Run(flow, p.NewRecord(c.Payload.Of(j.NewObject(j.M("speed", speed)))), nil)
	res, err := call.Wait()
	if err != nil {
		t.Fatal(err)
	}
	stream := c.Response.Get(res).Value.Body.(p.Stream[*j.Object])
	reader, err := stream.Open(host)
	if err != nil {
		t.Fatal(err)
	}
	return reader, func() {
		if err := host.Cancel(call); err != nil {
			t.Fatal(err)
		}
		if err := reader.Discard(); err != nil {
			t.Fatal(err)
		}
		if err := host.Close(); err != nil {
			t.Fatal(err)
		}
		host.DrainBackground()
	}
}

func TestMessageStartSpeed(t *testing.T) {
	for _, tc := range []struct {
		name, speed string
		message     any
		wantMessage string
		wantError   string
	}{
		{"missing", "standard", j.Undefined, "", "Cannot read properties of undefined (reading 'usage')"},
		{"null", "fast", nil, "", "Cannot read properties of null (reading 'usage')"},
		{"empty message", "standard", j.NewObject(), `{"usage":{"speed":"standard"}}`, ""},
		{"string message", "fast", "x", `{"0":"x","usage":{"speed":"fast"}}`, ""},
		{"array usage", "fast", j.NewObject(j.M("usage", j.NewArray("a"))), `{"usage":{"0":"a","speed":"fast"}}`, ""},
		{"array message", "standard", j.NewArray("a", nil), `{"0":"a","1":null,"usage":{"speed":"standard"}}`, ""},
		{"string usage", "standard", j.NewObject(j.M("usage", "😀")), `{"usage":{"0":"\ud83d","1":"\ude00","speed":"standard"}}`, ""},
		{"object", "fast", j.NewObject(j.M("usage", j.NewObject(j.M("speed", "old"), j.M("input_tokens", j.Int(2)))), j.M("id", "m")),
			`{"usage":{"speed":"fast","input_tokens":2},"id":"m"}`, ""},
		{"unmapped speed", "turbo", j.Undefined, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event := j.NewObject(j.M("type", "message_start"))
			event.Set("message", tc.message)
			reader, closeStream := openMappedMessages(t, tc.speed, p.StreamOptions{}, func(_ context.Context, _ *p.StageScope, yield p.Yield[*j.Object]) error {
				yield.Ok(event)
				return nil
			})
			defer closeStream()
			item, ok, err := reader.Next()
			if tc.wantError != "" {
				var typeError *j.TypeError
				if ok || !errors.As(err, &typeError) || err.Error() != tc.wantError {
					t.Fatalf("read %v, ok=%t, err=%v, want TypeError %q", item, ok, err, tc.wantError)
				}
				return
			}
			if err != nil || !ok || item.Err != nil {
				t.Fatalf("read %v, err=%v", item, err)
			}
			if tc.speed == "turbo" {
				if item.Value != event {
					t.Fatal("expected original event")
				}
				return
			}
			message, err := j.Encode(item.Value.Field("message"))
			if err != nil || string(message) != tc.wantMessage {
				t.Fatalf("message = %s, err=%v, want %s", message, err, tc.wantMessage)
			}
		})
	}
}

func TestMappedStreamOwnership(t *testing.T) {
	for _, mode := range []string{"read", "cancel", "discard"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				failure := errors.New("stream failed")
				usage := j.NewObject(j.M("speed", "old"))
				event := j.NewObject(j.M("type", "message_start"), j.M("message", j.NewObject(j.M("usage", usage))))
				disposed, started := false, false
				options := p.StreamOptions{OnDisposeUnopened: func() func() error { disposed = true; return nil }}
				reader, closeStream := openMappedMessages(t, "fast", options, func(ctx context.Context, _ *p.StageScope, yield p.Yield[*j.Object]) error {
					started = true
					yield.Ok(event)
					if mode == "cancel" {
						<-ctx.Done()
						return nil
					}
					yield.Err(failure)
					return nil
				})
				if mode != "discard" {
					item, ok, err := reader.Next()
					if err != nil || !ok || item.Err != nil {
						t.Fatalf("first read %v, %v", item, err)
					}
					msg, _ := item.Value.Object("message")
					mapped, _ := msg.Object("usage")
					if mapped.Field("speed") != "fast" || usage.Field("speed") != "old" {
						t.Fatal("mapping must preserve the original event")
					}
					if mode == "read" {
						item, ok, err = reader.Next()
						if err != nil || !ok || item.Err != failure {
							t.Fatalf("last read %v, %v", item, err)
						}
					}
				}
				closeStream()
				if disposed != (mode == "discard") || started == disposed {
					t.Fatalf("started=%t, disposed=%t", started, disposed)
				}
			})
		})
	}
}
