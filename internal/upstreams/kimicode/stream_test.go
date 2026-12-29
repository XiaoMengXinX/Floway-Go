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

func TestMappedStreamOwnership(t *testing.T) {
	for _, mode := range []string{"read", "cancel", "discard"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				failure := errors.New("stream failed")
				usage := j.NewObject(j.M("speed", "old"))
				event := j.NewObject(j.M("type", "message_start"), j.M("message", j.NewObject(j.M("usage", usage))))
				disposed, started := false, false
				response := p.Spec{c.Response.Required()}
				source := p.MustTerminal(p.TerminalDef{Name: "source", Request: p.Spec{c.Payload.Required()}, Response: response,
					Execute: func(_ context.Context, _ p.Record, scope *p.StageScope) (p.Record, error) {
						stream, err := p.NewStream(scope, p.StreamOptions{OnDisposeUnopened: func() func() error { disposed = true; return nil }},
							func(ctx context.Context, _ *p.StageScope, yield p.Yield[*j.Object]) error {
								started = true
								yield.Ok(event)
								if mode == "cancel" {
									<-ctx.Done()
									return nil
								}
								yield.Err(failure)
								return nil
							})
						return p.NewRecord(c.Response.Of(c.OperationOK(c.ResponseHead{Status: 200}, stream))), err
					}})
				flow, err := p.Compile(p.MustCompose(p.PipelineDef{Name: "mapping", Spaces: []*p.Space{c.AnthropicMessages.Space()},
					Request: p.Spec{c.Payload.Required()}, Response: response, Stages: []p.Stage{v.MapMessagesStreamStage, source}}))
				if err != nil {
					t.Fatal(err)
				}
				host := p.NewHost(t.Context(), p.HostOptions{})
				call := host.Run(flow, p.NewRecord(c.Payload.Of(j.NewObject(j.M("speed", "fast")))), nil)
				res, err := call.Wait()
				if err != nil {
					t.Fatal(err)
				}
				stream := c.Response.Get(res).Value.Body.(p.Stream[*j.Object])
				reader, err := stream.Open(host)
				if err != nil {
					t.Fatal(err)
				}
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
				if disposed != (mode == "discard") || started == disposed {
					t.Fatalf("started=%t, disposed=%t", started, disposed)
				}
			})
		})
	}
}
