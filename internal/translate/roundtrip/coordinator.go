package roundtrip

import (
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// TurnReader is what the target reader of a stream reports to.
type TurnReader interface {
	Builder() *ReferenceBuilder
	// OnAssistantTurn reports the finished native turn of a choice, before the
	// record that ends the choice. fieldState is its tree of *[ReadField].
	OnAssistantTurn(choice int, turn, fieldState jsonx.Value)
}

// TurnWriter creates sidecars for the source writer of a stream.
type TurnWriter interface {
	Builder() *ReferenceBuilder
	// EncodeSidecar returns the sidecar for a choice that has ended. turn is the
	// source turn without the sidecar, digest its digest, contentState its tree of
	// *[EmittedField] and textPlacements the positions of its text parts.
	EncodeSidecar(choice int, digest []byte, turn, contentState jsonx.Value, textPlacements TextPlacements) (string, error)
}

// Coordinator connects the reader and the writer of a stream. It is both a
// [TurnReader] and a [TurnWriter].
type Coordinator struct {
	source, target Protocol
	codec          SidecarCodec
	builder        *ReferenceBuilder
	turns          map[int]nativeTurn
}

type nativeTurn struct{ turn, fieldState jsonx.Value }

// NewCoordinator returns a coordinator for one stream.
func NewCoordinator(source, target Protocol, codec SidecarCodec) *Coordinator {
	return &Coordinator{source, target, codec, NewReferenceBuilder(), map[int]nativeTurn{}}
}

// Builder implements [TurnReader] and [TurnWriter].
func (c *Coordinator) Builder() *ReferenceBuilder { return c.builder }

// OnAssistantTurn implements [TurnReader].
func (c *Coordinator) OnAssistantTurn(choice int, turn, fieldState jsonx.Value) {
	c.turns[choice] = nativeTurn{turn, fieldState}
}

// EncodeSidecar implements [TurnWriter].
func (c *Coordinator) EncodeSidecar(choice int, digest []byte, turn, contentState jsonx.Value, textPlacements TextPlacements) (string, error) {
	native, ok := c.turns[choice]
	if !ok {
		return "", fmt.Errorf("Missing native assistant turn for choice %d", choice)
	}
	placements, err := EmittedFieldPlacements(turn, contentState, textPlacements)
	if err != nil {
		return "", err
	}
	targetTurn, hashes, err := referenceTurn(native.turn, native.fieldState, c.builder, placements)
	if err != nil {
		return "", err
	}
	return encodeSidecar(c.codec, &sidecar{
		Version: SidecarVersion, Source: c.source, Target: c.target,
		TargetTurn: targetTurn, ReferencedContentHashes: hashes, SourceTurnDigest: digest,
	})
}
