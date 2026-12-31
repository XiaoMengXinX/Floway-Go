package composition

import (
	"context"
	"iter"
	"log/slog"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

// Frames is a stream of events of a protocol.
type Frames = iter.Seq2[common.ProtocolFrame[*jsonx.Object], error]

// Records is an output IR stream.
type Records = iter.Seq2[ir.Record, error]

// SourceProtocol is a protocol spoken by clients.
type SourceProtocol interface {
	Name() roundtrip.Protocol
	// Read converts a request. A *[shared.InputError] is the client's fault.
	Read(payload *jsonx.Object) (*SourceReading, error)
	// Recognition finds sidecars in assistant turns.
	Recognition() roundtrip.Recognition
	// WriteError returns the error body for an IR error. status is that of the
	// upstream's response.
	WriteError(payload *jsonx.Object, status int) SourceError
	// WriteEvents converts an IR stream for the client whose request was payload.
	// The conversion takes place while the result is iterated over.
	WriteEvents(payload *jsonx.Object, records Records, turns roundtrip.TurnWriter, options Options) Frames
}

type lazySource interface {
	UnspillLazyPayload(context.Context, *jsonx.Object, jsonx.BlobStore) (*jsonx.Object, error)
}

// SourceError is an error response in the client's protocol.
type SourceError struct {
	Body   *jsonx.Object
	Status int // 0 to keep that of the upstream
}

// TargetProtocol is a protocol spoken by upstreams.
type TargetProtocol interface {
	Name() roundtrip.Protocol
	// Unspill says which LazyText Write needs to look into.
	Unspill() UnspillOptions
	// Write creates a request. A *[shared.InputError] is the client's fault.
	Write(request ir.Header, turns []ir.Turn, options Options) (TargetRequest, error)
	// ReadError converts an error body; ok is false if it is not an error of the
	// protocol, in which case the client receives it as it is.
	ReadError(body jsonx.Value) (payload *jsonx.Object, ok bool)
}

// TargetRequest is a request to an upstream.
type TargetRequest struct {
	Payload *jsonx.Object
	// ReadEvents converts the stream that answers the request to IR records. It
	// may be called more than once. The conversion takes place while the result
	// is iterated over.
	ReadEvents func(frames Frames, turns roundtrip.TurnReader) Records
}

// Options parameterize a translation.
type Options struct {
	SidecarCodec                       roundtrip.SidecarCodec
	BudgetToEffort                     *jsonx.Object
	InlineChatToolMedia                bool
	OmitGeminiThoughtSignatureSentinel bool
	ChatReasoningTextField             string
	ChatSidecarCarrier                 string
	// FileStore resolves LazyText. It may be nil if there is none.
	FileStore jsonx.BlobStore
	// FallbackMaxOutputTokens is the output limit of the upstream model, for
	// targets that must state one when the client does not.
	FallbackMaxOutputTokens jsonx.Value
	// FallbackMaxOutputTokensSet distinguishes a stated limit from an unknown
	// one.
	FallbackMaxOutputTokensSet bool
	// FallbackModel is the model ID to report until the upstream names one.
	FallbackModel string
	// Logger receives warnings. Nil means slog.Default(); protocols always get a
	// logger.
	Logger *slog.Logger
}

// Trip is the translation of one request and its responses.
type Trip struct {
	// Target is the request to send to the upstream.
	Target *jsonx.Object

	source     SourceProtocol
	target     TargetProtocol
	payload    *jsonx.Object
	options    Options
	readEvents func(frames Frames, turns roundtrip.TurnReader) Records
}

// ErrorResponse is an error for the client.
type ErrorResponse struct {
	Status int
	Body   *jsonx.Object
}

// Error translates an error response of the upstream. ok is false if the client
// is to receive the original response.
func (t *Trip) Error(status int, body jsonx.Value) (response ErrorResponse, ok bool) {
	payload, ok := t.target.ReadError(body)
	if !ok {
		return ErrorResponse{}, false
	}
	written := t.source.WriteError(payload, status)
	if written.Status == 0 {
		written.Status = status
	}
	return ErrorResponse{written.Status, written.Body}, true
}

// Events translates a response stream. Frames are read as the result is
// iterated over, which can be done once.
func (t *Trip) Events(frames Frames) Frames {
	turns := roundtrip.NewCoordinator(t.source.Name(), t.target.Name(), t.options.SidecarCodec)
	return t.source.WriteEvents(t.payload, t.readEvents(frames, turns), turns, t.options)
}

// Translator translates requests between two protocols.
type Translator func(ctx context.Context, payload *jsonx.Object, options Options) (*Trip, error)

// Compose returns the translator for clients of source and upstreams of target.
// The translator does not modify payload. It returns a *[shared.InputError] if
// the request is invalid or cannot be translated.
func Compose(source SourceProtocol, target TargetProtocol) Translator {
	return func(ctx context.Context, payload *jsonx.Object, options Options) (*Trip, error) {
		if options.Logger == nil {
			options.Logger = slog.Default()
		}
		if lazy, ok := source.(lazySource); ok {
			var err error
			payload, err = lazy.UnspillLazyPayload(ctx, payload, options.FileStore)
			if err != nil {
				return nil, err
			}
		}
		reading, err := source.Read(payload)
		if err != nil {
			return nil, err
		}
		turns, err := resolveReading(reading.Turns, func(turn jsonx.Value) (jsonx.Value, bool, error) {
			return roundtrip.RestoreTurn(ctx, source.Name(), target.Name(), turn,
				options.SidecarCodec, source.Recognition(), options.FileStore)
		})
		if err != nil {
			return nil, err
		}
		turns, err = unspillTurns(ctx, turns, options.FileStore, target.Unspill())
		if err != nil {
			return nil, err
		}
		request, err := target.Write(reading.Request, turns, options)
		if err != nil {
			return nil, err
		}
		return &Trip{request.Payload, source, target, payload, options, request.ReadEvents}, nil
	}
}
