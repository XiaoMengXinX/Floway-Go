package roundtrip

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Protocol identifies a protocol in sidecars.
type Protocol string

const (
	OpenAIChatCompletions Protocol = "openaiChatCompletions"
	OpenAIResponses       Protocol = "openaiResponses"
	AnthropicMessages     Protocol = "anthropicMessages"
	GeminiGenerateContent Protocol = "geminiGenerateContent"
)

// SidecarVersion is the version of new sidecars. All versions from 1 on can be
// read.
const SidecarVersion = 4

// SidecarCodec signs and encodes sidecars. It must preserve *[TaggedValue],
// []byte and raw numbers.
type SidecarCodec interface {
	Encode(payload jsonx.Value) (string, error)
	// Decode returns a value that the caller may modify. ok is false for text
	// that is not a sidecar of this gateway; an error means that a sidecar with
	// a valid signature is broken.
	Decode(encoded string) (payload jsonx.Value, ok bool, err error)
}

// TaggedValue is a value with a CBOR tag that the codec does not interpret.
type TaggedValue struct {
	Tag   uint64
	Value jsonx.Value
}

// sidecar is the content of a sidecar.
type sidecar struct {
	Version int
	Source  Protocol // the client's
	Target  Protocol // the upstream's
	// TargetTurn is the native turn, in which *[ContentReference] stands for
	// text that is found in the source turn: an assistant message for Chat
	// Completions and Messages, an array of input items for Responses, and an
	// array of contents for Gemini.
	TargetTurn jsonx.Value
	// ReferencedContentHashes are the hashes that references point to by index.
	// It is nil if there are none.
	ReferencedContentHashes [][]byte
	SourceTurnDigest        []byte
}

// encodeSidecar returns the encoded form of a sidecar.
func encodeSidecar(codec SidecarCodec, s *sidecar) (string, error) {
	envelope := jsonx.NewObject(
		jsonx.M("v", jsonx.Int(int64(s.Version))),
		jsonx.M("source", string(s.Source)),
		jsonx.M("target", string(s.Target)),
		jsonx.M("targetTurn", tagContentReferences(s.TargetTurn)),
	)
	if s.ReferencedContentHashes != nil {
		hashes := jsonx.NewArray()
		for _, hash := range s.ReferencedContentHashes {
			hashes.Append(hash)
		}
		envelope.Set("referencedContentHashes", hashes)
	}
	envelope.Set("sourceTurnDigest", s.SourceTurnDigest)
	return codec.Encode(envelope)
}

// decodeSidecar decodes data if it is a sidecar that was given to clients of the
// source protocol, and returns nil otherwise.
func decodeSidecar(codec SidecarCodec, source Protocol, data string) (*sidecar, error) {
	payload, ok, err := codec.Decode(data)
	if err != nil || !ok {
		return nil, err
	}
	payload, err = untagContentReferences(payload)
	if err != nil {
		return nil, err
	}
	envelope, _ := payload.(*jsonx.Object)
	if name, ok := envelope.String("source"); !ok {
		return nil, jsonx.TypeErrorf("Authenticated assistant-turn sidecar envelope is invalid")
	} else if Protocol(name) != source {
		return nil, nil
	}
	return parseEnvelope(envelope)
}

func parseEnvelope(envelope *jsonx.Object) (*sidecar, error) {
	source, _ := envelope.String("source")
	target, _ := envelope.String("target")
	s := &sidecar{Source: Protocol(source), Target: Protocol(target), TargetTurn: envelope.Field("targetTurn")}
	var ok bool
	if s.Version, ok = readVersion(envelope.Field("v")); !ok {
		return nil, jsonx.TypeErrorf("Assistant-turn sidecar version is unsupported")
	}
	if !s.Source.isKnown() {
		return nil, jsonx.TypeErrorf("Assistant-turn sidecar source is invalid")
	}
	if !s.Target.isKnown() {
		return nil, jsonx.TypeErrorf("Assistant-turn sidecar target is invalid")
	}
	if err := checkTargetTurn(s.Target, s.TargetTurn); err != nil {
		return nil, err
	}
	if hashes, exists := envelope.Get("referencedContentHashes"); exists {
		if s.ReferencedContentHashes, ok = readHashes(hashes); !ok {
			return nil, jsonx.TypeErrorf("Assistant-turn sidecar referenced contents are invalid")
		}
	}
	if s.SourceTurnDigest, ok = envelope.Field("sourceTurnDigest").([]byte); !ok {
		return nil, jsonx.TypeErrorf("Assistant-turn sidecar turn digest is invalid")
	}
	return s, nil
}

// readVersion returns the value of a supported version number.
func readVersion(value jsonx.Value) (int, bool) {
	number, ok := value.(jsonx.Number)
	if !ok || number.IsRaw() {
		return 0, false
	}
	version, ok := number.SafeInteger()
	return int(version), ok && version >= 1 && version <= SidecarVersion
}

func (p Protocol) isKnown() bool {
	switch p {
	case OpenAIChatCompletions, OpenAIResponses, AnthropicMessages, GeminiGenerateContent:
		return true
	}
	return false
}

func checkTargetTurn(target Protocol, turn jsonx.Value) error {
	message, _ := turn.(*jsonx.Object)
	role, _ := message.String("role")
	switch target {
	case OpenAIChatCompletions:
		if role != "assistant" {
			return jsonx.TypeErrorf("Chat Completions assistant turn is invalid")
		}
	case AnthropicMessages:
		if _, ok := message.Array("content"); role != "assistant" || !ok {
			return jsonx.TypeErrorf("Messages assistant turn is invalid")
		}
	default:
		if _, ok := turn.(*jsonx.Array); !ok {
			return jsonx.TypeErrorf("%s assistant turn is invalid", target)
		}
	}
	return nil
}

func readHashes(value jsonx.Value) ([][]byte, bool) {
	array, ok := value.(*jsonx.Array)
	if !ok {
		return nil, false
	}
	hashes := make([][]byte, array.Len())
	for i, item := range array.All() {
		if hashes[i], ok = item.([]byte); !ok {
			return nil, false
		}
	}
	return hashes, true
}
