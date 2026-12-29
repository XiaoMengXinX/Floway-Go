package imagecommon

import (
	"context"
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	mt "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/image/mediatest"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/images"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

func TestTranslation(t *testing.T) {
	testvec.RunFile(t, "../image/testdata/vectors/executeImageResponseTranslation.json", testvec.Options{}, checkTranslation)
}

func syntheticResult(ctx context.Context, s *pipeline.StageScope, in *j.Object, trace *j.Array, cancel context.CancelFunc) (core.OperationResult, error) {
	if failure, ok := in.Object("error"); ok {
		if failure.Field("kind") == "aborted" {
			return core.AbortedErrorResult(ctx, nil), nil
		}
		h, _ := failure.Object("head")
		head := core.ResponseHead{Status: mt.Num(h, "status"), Headers: coretest.Headers(h.Field("headers"))}
		if failure.Field("kind") == "protocol" {
			return core.ProtocolErrorResult(head.Status, failure.Field("error"), head.Headers), nil
		}
		b, _ := failure.Object("body")
		return core.RawErrorResult(head, protocol.BufferedHTTPBody{Kind: protocol.BodyKind(mt.Text(b, "kind")), Value: b.Field("value"), Text: mt.Text(b, "text")}), nil
	}
	head := core.ResponseHead{Status: 201, Headers: pipeline.Headers{pipeline.Plain("x-up", "1")}}
	if scalar, ok := in.Object("scalar"); ok {
		return core.OperationOK(head, scalar), nil
	}
	stream, err := pipeline.NewStream(s, pipeline.StreamOptions{}, func(_ context.Context, _ *pipeline.StageScope, yield pipeline.Yield[string]) error {
		defer trace.Append(j.NewArray("closed"))
		for _, v := range mt.Array(in, "items").All() {
			if v == "abort" {
				cancel()
				<-ctx.Done()
				break
			}
			if o, ok := v.(*j.Object); ok {
				e, _ := o.Object("err")
				yield.Err(&protocol.StreamError{Kind: protocol.StreamErrorKind(mt.Text(e, "kind")), Message: mt.Text(e, "message")})
				break
			}
			yield.Ok(v.(string))
		}
		return nil
	})
	return core.OperationOK(head, stream), err
}

func checkTranslation(c *testvec.Case) {
	in := testvec.Arg[*j.Object](c, 0)
	ctx, cancel := context.WithCancel(c.Context())
	defer cancel()
	trace := j.NewArray()
	event := func(text string) *j.Object { return mt.Obj("text", text) }
	options := TranslationOptions[string, *j.Object]{
		TargetAPI: core.OpenAIImagesGenerations, UnwrapTargetEvent: event,
		WrapSourceEvent: func(v *j.Object) *j.Object { return mt.Obj("out", v.Field("text")) },
		TranslateError: func(status int, v any) (composition.ErrorResponse, bool) {
			o, _ := v.(*j.Object)
			return composition.ErrorResponse{Status: status + 1, Body: mt.Obj("rewritten", v)}, o.Has("known")
		},
		RenderEmptyScalarError: func(h core.ResponseHead) core.OperationResult {
			return common.ProtocolError(502, mt.Obj("empty", true), h.Headers)
		},
		ScalarToFrames: func(o *j.Object) ([]images.Frame, error) {
			var out []images.Frame
			for _, v := range mt.Array(o, "frames").All() {
				f := v.(*j.Object)
				out = append(out, images.Frame{Done: f.Field("type") == "done", Event: event(mt.Text(f, "event"))})
			}
			return out, nil
		},
		TranslateEvents: func(frames images.Frames) images.Frames {
			return func(send func(images.Frame, error) bool) {
				for frame, err := range frames {
					if err != nil {
						send(images.Frame{}, err)
						return
					}
					if frame.Done {
						trace.Append(j.NewArray("frame", "done"))
						if send(protocol.EventFrame(event("eof")), nil) && send(images.Frame{Done: true}, nil) {
							send(protocol.EventFrame(event("late")), nil)
						}
						return
					}
					text := mt.Text(frame.Event, "text")
					trace.Append(j.NewArray("frame", text))
					if in.Field("mode") == "throw" {
						send(images.Frame{}, errors.New("translator bug"))
						return
					}
					if !send(protocol.EventFrame(event("t"+text)), nil) {
						return
					}
				}
			}
		},
	}
	response := common.GatewayCoreResponse.With(common.UpstreamTranslation.Required())
	var stageDone <-chan struct{}
	tail := pipeline.MustTerminal(pipeline.TerminalDef{Name: "translate", Response: response, Execute: func(ctx context.Context, _ pipeline.Record, s *pipeline.StageScope) (pipeline.Record, error) {
		stageDone = ctx.Done()
		result, err := syntheticResult(ctx, s, in, trace, cancel)
		if err != nil {
			return pipeline.Record{}, err
		}
		return ExecuteImageResponseTranslation(s, result, options)
	}})
	compiled, err := pipeline.Compile(pipeline.MustCompose(pipeline.PipelineDef{Name: "test", Spaces: []*pipeline.Space{common.GatewaySpace}, Response: response, Stages: []pipeline.Stage{tail}}))
	if err != nil {
		c.Fatal(err)
	}
	host := pipeline.NewHost(ctx, pipeline.HostOptions{})
	call := host.Run(compiled, pipeline.Record{}, &common.GatewayServices{})
	record, err := call.Wait()
	if err != nil {
		c.Fatal(err)
	}
	meta := common.UpstreamTranslation.Get(record)
	view := mt.Obj("targetApi", meta.TargetAPI)
	if e := meta.ErrorEnvelope; e != nil {
		headers := j.NewArray()
		for _, h := range e.Headers {
			headers.Append(j.NewArray(h.Name, h.Value))
		}
		view.Set("errorEnvelope", mt.Obj("status", e.Status, "headers", headers, "body", e.Body))
	}
	result := core.Response.Get(record)
	cancelled := false
	got := mt.Obj("upstreamTranslation", view)
	if !result.OK() {
		got.Set("error", coretest.Value(result.Err))
	} else {
		got.Set("head", coretest.Value(result.Value.Head))
		items := j.NewArray()
		got.Set("items", items)
		if !in.Has("consume") || mt.Num(in, "consume") != 0 {
			stream, _ := pipeline.AsStream[*j.Object](result.Value.Body)
			r, err := stream.Open(host)
			if err != nil {
				c.Fatal(err)
			}
			for item, err := range r.All() {
				if err != nil {
					got.Set("thrown", mt.Obj("name", testvec.ErrorName(err), "message", err.Error()))
					break
				}
				items.Append(coretest.Value(item))
				if items.Len() == mt.Num(in, "abortAfter") {
					cancel()
					<-stageDone
				}
				if items.Len() == mt.Num(in, "consume") {
					if err := host.Cancel(call); err != nil {
						c.Error(err)
					}
					cancelled = true
					break
				}
			}
			if err := r.Discard(); err != nil {
				c.Error(err)
			}
		}
	}
	if !cancelled {
		if err := host.Cancel(call); err != nil {
			c.Error(err)
		}
	}
	if err := host.Close(); err != nil {
		c.Error(err)
	}
	host.DrainBackground()
	c.Check(testvec.AnyOrder(got), nil)
	c.Diff("trace", c.Raw.Field("trace"), trace)
}
