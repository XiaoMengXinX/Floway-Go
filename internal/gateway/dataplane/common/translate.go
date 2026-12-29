package common

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type TranslateErrorOptions struct {
	TargetAPI            string
	TranslateError       func(int, jsonx.Value) (composition.ErrorResponse, bool)
	FallbackErrorBody    func(int, string) *jsonx.Object
	FallbackEmptyMessage *string
}

func TranslateUpstreamError(e *core.OperationError, o TranslateErrorOptions) (pipeline.Record, error) {
	meta := UpstreamTranslationMeta{TargetAPI: o.TargetAPI}
	result := func(r core.OperationResult) pipeline.Record {
		return pipeline.NewRecord(core.Response.Of(r), UpstreamTranslation.Of(meta))
	}
	unchanged := pipeline.Err[core.OperationResponse](e)
	if e.Kind == core.FailureTransport || e.Kind == core.FailureAborted {
		return result(unchanged), nil
	}
	head := *e.Head
	headers, err := head.Headers.PlainEntries()
	if err != nil {
		return pipeline.Record{}, err
	}
	body := e.Body
	if e.Kind == core.FailureProtocol {
		body = protocol.BufferedHTTPBody{Kind: protocol.BodyJSON, Value: e.Protocol}
	}
	raw, _, err := SerializeBufferedHTTPResponseBody(body)
	if err != nil {
		return pipeline.Record{}, err
	}
	envelope := &ErrorEnvelope{Status: head.Status, Body: raw, Headers: make([]contracts.DumpHeader, len(headers))}
	for i, h := range headers {
		envelope.Headers[i] = contracts.DumpHeader{Name: h[0], Value: h[1]}
	}
	meta.ErrorEnvelope = envelope
	if body.Kind == protocol.BodyJSON && body.Value != jsonx.Undefined {
		if rewritten, ok := o.TranslateError(head.Status, body.Value); ok {
			return result(ProtocolError(rewritten.Status, rewritten.Body, head.Headers)), nil
		}
	}
	if o.FallbackErrorBody != nil {
		var text string
		switch {
		case e.Kind == core.FailureProtocol:
			text = string(raw)
		case body.Kind == protocol.BodyText:
			text = jsonx.Trim(body.Text)
		default:
			text = core.FormatBodySnippet(body, core.SnippetChars)
		}
		if text == "" {
			text = "Upstream request failed."
			if o.FallbackEmptyMessage != nil {
				text = *o.FallbackEmptyMessage
			}
		}
		return result(ProtocolError(head.Status, o.FallbackErrorBody(head.Status, text), head.Headers)), nil
	}
	if e.Kind == core.FailureProtocol {
		return result(core.RawErrorResult(head, body)), nil
	}
	return result(unchanged), nil
}

type TranslateStreamOptions[T, U any] struct {
	TranslateEvents   func(composition.Frames) composition.Frames
	UnwrapTargetEvent func(T) *jsonx.Object
	WrapSourceEvent   func(*jsonx.Object) U
}

type gatewayProducer[S any] interface {
	pipeline.ProducerScope[S]
	Services() any
	Log() *pipeline.Logger
}

func BridgeTranslatedStream[T, U any, S gatewayProducer[S]](scope S, target pipeline.Stream[T], o TranslateStreamOptions[T, U]) (pipeline.Stream[U], error) {
	return pipeline.NewStream(scope, pipeline.StreamOptions{MoveResources: []pipeline.Resource{target}}, func(ctx context.Context, producer S, yield pipeline.Yield[U]) error {
		reader, err := target.Open(producer)
		if err != nil {
			return err
		}
		defer reader.Discard()
		dump := pipeline.ServicesOf[*GatewayServices](producer).Dump
		var sourceErr error
		targetDrained := false
		frames := func(send func(protocol.ProtocolFrame[*jsonx.Object], error) bool) {
			for item, err := range reader.All() {
				if err != nil {
					send(protocol.ProtocolFrame[*jsonx.Object]{}, err)
					return
				}
				if item.Err != nil {
					sourceErr = item.Err
					return
				}
				if ctx.Err() != nil {
					return
				}
				event := o.UnwrapTargetEvent(item.Value)
				if dump != nil {
					dump.UpstreamFrame(dumpEvent(event))
				}
				if !send(protocol.EventFrame(event), nil) {
					return
				}
			}
			targetDrained = true
			if ctx.Err() != nil {
				return
			}
			if dump != nil {
				dump.UpstreamFrame(jsonx.NewObject(jsonx.M("type", "done")))
			}
			send(protocol.DoneFrame[*jsonx.Object](), nil)
		}
		// A translator can fail at EOF after the source already reported its own failure.
		defer func() {
			if value := recover(); value != nil {
				if sourceErr != nil {
					yield.Err(sourceErr)
				} else if ctx.Err() == nil {
					panic(value)
				}
			}
		}()
		for frame, err := range o.TranslateEvents(frames) {
			if sourceErr != nil || ctx.Err() != nil {
				break
			}
			if err != nil {
				return err
			}
			if frame.Done {
				break
			}
			yield.Ok(o.WrapSourceEvent(frame.Event))
		}
		if sourceErr != nil {
			yield.Err(sourceErr)
			return nil
		}
		// Finish target metering before publishing EOF. Only frames consumed by
		// the translator belong in the upstream dump.
		for !targetDrained && ctx.Err() == nil {
			_, ok, err := reader.Next()
			if err != nil && ctx.Err() == nil {
				return err
			}
			if !ok {
				break
			}
		}
		return nil
	})
}
