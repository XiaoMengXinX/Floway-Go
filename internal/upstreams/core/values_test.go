package core_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

func obj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}
func str(v any) string        { s, _ := v.(string); return s }
func raw(v any) *jsonx.Object { o, _ := v.(*jsonx.Object); return o }
func num(v any) float64       { n, _ := v.(jsonx.Number); return n.Float64() }
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
func stringPtr(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}
func thrown(v any) error {
	if v == jsonx.Undefined {
		return nil
	}
	return &pipeline.Thrown{Value: v}
}
func head(v any) *core.ResponseHead {
	o := raw(v)
	if o == nil {
		return nil
	}
	return &core.ResponseHead{Status: int(num(o.Field("status"))), Headers: coretest.Headers(o.Field("headers"))}
}
func buffered(v any) common.BufferedHTTPBody {
	o := raw(v)
	data, _ := o.Field("bytes").([]byte)
	return common.BufferedHTTPBody{Kind: common.BodyKind(str(o.Field("kind"))), Text: str(o.Field("text")), Bytes: data, Value: o.Field("value")}
}
func operation(o *jsonx.Object) *core.OperationError {
	return &core.OperationError{Kind: core.FailureKind(str(o.Field("kind"))), Head: head(o.Field("head")), Protocol: o.Field("error")}
}
func valueVector(c *testvec.Case) {
	a, b := c.Arg(0), c.Arg(1)
	o := raw(a)
	symbol, _ := c.Raw.String("symbol")
	var got any
	var err error
	switch symbol {
	case "MAX_OPAQUE_TRAILER_BYTES":
		got = core.MaxOpaqueTrailerBytes
	case "UPSTREAM_RESPONSES_PREFIX_HASH_DOMAIN":
		got = core.ResponsesPrefixHashDomain
	case "PROTOCOL_OPS":
		ops := jsonx.NewObject()
		for _, op := range core.ProtocolOps {
			stream, scalar, decode := core.OpInfoForTest(op)
			ops.Set(string(op), obj("slug", op.Slug(), "stream", stream, "scalar", scalar, "error", decode))
		}
		got = ops
	case "uint16be":
		got = core.TestUint16BE(testvec.IntArg(c, 0))
	case "concatBytes":
		var parts [][]byte
		for _, part := range c.Args() {
			parts = append(parts, part.([]byte))
		}
		got = bytes.Join(parts, nil)
	case "decodeOpaqueValue":
		v := core.DecodeOpaqueValue(str(a))
		got = obj("bytes", v.Bytes, "origin", v.Origin)
	case "encodeOpaqueValue":
		got, err = (core.OpaqueValue{Bytes: a.([]byte), Origin: core.OpaqueOrigin(str(b))}).Encode()
	case "appendOpaqueTrailer":
		if n, ok := a.(jsonx.Number); ok {
			value, e := core.AppendOpaqueTrailer(nil, make([]byte, int(n.Float64())))
			got, err = len(value), e
		} else {
			var orig *core.OpaqueValue
			if o != nil {
				orig = &core.OpaqueValue{Bytes: o.Field("bytes").([]byte), Origin: core.OpaqueOrigin(str(o.Field("origin")))}
			}
			got, err = core.AppendOpaqueTrailer(orig, b.([]byte))
		}
	case "splitOpaqueTrailer":
		minimum := 1
		if b != jsonx.Undefined {
			minimum = testvec.IntArg(c, 1)
		}
		if orig, trailer, ok := core.SplitOpaqueTrailer(str(a), minimum); ok {
			got = obj("original", orig, "trailer", trailer)
		}
	case "parseMetadataUserID":
		if id, ok := core.ParseClaudeCodeUserID(str(a)); ok {
			got = obj("deviceId", id.DeviceID, "sessionId", id.SessionID, "accountUuid", id.AccountUUID, "isNewFormat", id.IsNewFormat)
		}
	case "isClaudeCodeShapedRequest":
		headers := coretest.Headers(o.Field("headers"))
		payload := raw(o.Field("body"))
		got, err = core.IsClaudeCodeRequest(headers, payload, str(o.Field("upstreamModelId")))
	case "formatBufferedBodySnippet":
		limit := core.SnippetChars
		if b != jsonx.Undefined {
			limit = testvec.IntArg(c, 1)
		}
		got = core.FormatBodySnippet(buffered(a), limit)
	case "parseBufferedHttpBody":
		if data, ok := a.([]byte); ok {
			got = core.ParseBufferedBody(data, str(b))
		} else {
			got = core.ParseBufferedBody(str(a), str(b))
		}
	case "decodeJsonObjectFromBufferedBody":
		v, e := core.DecodeJSONObject(buffered(a), *head(b))
		got = pipeline.Result[*jsonx.Object]{Value: v, Err: e}
	case "decodeProtocolErrorBody":
		got = core.DecodeProtocolErrorBody(core.ProtocolOp(str(a)), *head(b), buffered(c.Arg(2)))
	case "abortedError", "abortedHttpTransportFailure":
		ctx, cancel := context.WithCancelCause(c.Context())
		defer cancel(nil)
		if o.Field("aborted") == true {
			cancel(thrown(o.Field("reason")))
		}
		if symbol == "abortedError" {
			got = core.AbortedErrorResult(ctx, thrown(b))
		} else {
			got = core.AbortedFailure(ctx, thrown(b))
		}
	case "operationOk":
		got = core.OperationOK(*head(a), b)
	case "protocolError":
		got = core.ProtocolErrorResult(int(num(a)), b, coretest.Headers(c.Arg(2)))
	case "rawError":
		got = core.RawErrorResult(*head(a), buffered(b))
	case "transportError":
		got = core.TransportErrorResult(errors.New("boom"), head(a))
	case "operationErrorFromTransportFailure":
		failure := &core.TransportFailure{Kind: core.FailureKind(str(o.Field("kind"))), Cause: thrown(o.Field("reason"))}
		if failure.Kind == core.FailureTransport {
			failure.Cause = errors.New("boom")
		}
		got = core.OperationErrorFrom(failure, head(b))
	case "isUnauthorizedOperationResponse":
		var result core.OperationResult
		if o.Field("ok") == false {
			result.Err = operation(raw(o.Field("error")))
		}
		got = core.IsUnauthorized(result)
	case "classifyOpenAIResponsesPreviousResponseMismatch":
		got = core.ClassifyPreviousResponseMismatch(operation(o))
	case "extractOpenAIResponsesErrorCode":
		got = nullable(core.ResponsesErrorCode(operation(o)))
	case "extractUpstreamResponseId":
		got = nullable(core.TestResponseID(o))
	case "handshakeHeadersForFirstTurn":
		got = core.TestFirstHeaders(core.TestWireLines(coretest.Headers(a)))
	case "parsePreStreamErrorHead":
		got = core.TestFrameHead(o)
	case "parseJsonObjectFrame":
		v, message, cause := core.ParseFrameForTest(str(a))
		if message == "" {
			got = pipeline.Ok(v)
		} else {
			failure := obj("message", message)
			if cause != nil {
				failure.Set("cause", cause)
			}
			got = obj("ok", false, "error", failure)
		}
	case "toWebSocketUrl":
		got, err = core.ToWebSocketURL(str(a))
	case "computeUpstreamResponsesExpiresAt":
		got = core.ResponsesExpiresAt(num(a), num(b))
	case "outputItemsToReplayableInputItems":
		items, ok, e := core.ReplayableInputItems(a.(*jsonx.Array).Items())
		err = e
		if ok {
			got = items
		}
	case "computeOpenAIResponsesRequestPropsHash":
		got, err = core.ResponsesRequestPropsHash(coretest.Hasher{}, o)
	case "computeUpstreamResponsesPrefixSeed":
		h := coretest.Hasher{}
		state, e := core.ResponsesPrefixSeed(h, str(a), str(b))
		if e != nil {
			c.Fatal(e)
		}
		_, err = state.Finalize(checkpointHasher{h, func(data []byte) { got = hex.EncodeToString(data) }})
	case "createGracefulInterruptController":
		var controller core.GracefulInterruptController
		off := map[string]func(){}
		events := jsonx.NewArray()
		for _, cmd := range c.Args() {
			action, id, _ := strings.Cut(str(cmd), " ")
			switch action {
			case "register":
				off[id] = controller.Register(func(cb core.InterruptCallbacks) {
					events.Append(id)
					if id == "h2" {
						cb.OnRejected()
					}
				})
			case "unregister":
				off[id]()
			case "trigger":
				handled := controller.Trigger(core.InterruptCallbacks{OnRejected: func() { events.Append("rejected") }})
				events.Append(jsonx.NewArray("trigger", handled))
			}
		}
		got = events
	default:
		c.Fatalf("unknown symbol %q", symbol)
	}
	coretest.Check(c, got, err)
}

type checkpointHasher struct {
	coretest.Hasher
	save func([]byte)
}

func (h checkpointHasher) Finalize(cp openairesponses.HashCheckpoint) string {
	h.save(cp.([]byte))
	return h.Hasher.Finalize(cp)
}

func prefixVector(c *testvec.Case) {
	items := []*jsonx.Object{}
	for _, item := range testvec.Arg[*jsonx.Array](c, 0).All() {
		items = append(items, raw(item))
	}
	symbol, _ := c.Raw.String("symbol")
	if symbol == "findLastCompactionIndex" {
		c.Check(core.LastCompactionIndex(items), nil)
		return
	}
	h := coretest.Hasher{}
	state, err := core.ResponsesPrefixSeed(h, "scope", "m")
	if err != nil {
		c.Fatal(err)
	}
	result := jsonx.NewObject()
	if symbol == "scanOpenAIResponsesPrefixCandidates" {
		scan, err := core.ScanResponsesPrefixes(h, state, items)
		if err != nil {
			c.Check(nil, err)
			return
		}
		candidates := jsonx.NewArray()
		hashes := []string{}
		for _, candidate := range scan.Candidates {
			candidates.Append(obj("splitIndex", candidate.SplitIndex, "prefixHash", candidate.PrefixHash))
			hashes = append(hashes, candidate.PrefixHash)
		}
		if _, lazy := c.Raw.Array("result"); lazy {
			c.Check(hashes, nil)
			return
		}
		hash, err := scan.State.Finalize(h)
		if err != nil {
			c.Fatal(err)
		}
		result = obj("candidatesDesc", candidates, "hashedThroughIndex", scan.HashedThrough, "hashAtHashedThrough", hash)
		state, items = scan.State, items[scan.HashedThrough:]
	}
	state, err = state.Advance(h, items)
	if err != nil {
		c.Check(nil, err)
		return
	}
	hash, err := state.Finalize(h)
	if symbol == "advanceUpstreamResponsesPrefixHashMany" {
		c.Check(hash, err)
		return
	}
	result.Set("hashOfAll", hash)
	c.Check(result, err)
}
