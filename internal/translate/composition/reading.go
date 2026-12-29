package composition

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
)

// SourceReading is a request as read by a source protocol.
type SourceReading struct {
	Request ir.Header
	// Turns are the steps of the conversation. A protocol with top-level
	// instructions puts them into the first one.
	Turns []SourceTurn
}

// SourceTurn is a turn of the client's request that is converted when needed.
type SourceTurn struct {
	// ToIR converts the turn, possibly to several IR turns.
	ToIR func() ([]ir.Turn, error)
	// Assistant is set for assistant turns.
	Assistant *SourceAssistantTurn
}

// SourceAssistantTurn is what it takes to restore an assistant turn.
type SourceAssistantTurn struct {
	// Turn is the turn in the form that the protocol's roundtrip.Recognition
	// takes.
	Turn jsonx.Value
	// CallIDs returns the IDs of the calls in the turn, in wire order, with
	// jsonx.Undefined for a call without one.
	CallIDs func() ([]jsonx.Value, error)
}

// resolveReading converts turns, using native assistant turns where restore
// finds one. A turn is either restored or converted, so that a turn which cannot
// be converted does no harm if it can be restored. Adjacent client turns are
// joined.
func resolveReading(turns []SourceTurn, restore func(turn jsonx.Value) (native jsonx.Value, ok bool, err error)) ([]ir.Turn, error) {
	var resolved []ir.Turn
	for _, turn := range turns {
		if turn.Assistant != nil {
			native, ok, err := restore(turn.Assistant.Turn)
			if err != nil {
				return nil, err
			}
			if ok {
				callIDs, err := turn.Assistant.CallIDs()
				if err != nil {
					return nil, err
				}
				resolved = append(resolved, ir.Turn{Kind: ir.RestoredTurn, Restored: &ir.Restored{Turn: native, SourceCallIDs: callIDs}})
				continue
			}
		}
		converted, err := turn.ToIR()
		if err != nil {
			return nil, err
		}
		for _, turn := range converted {
			if n := len(resolved); n > 0 && turn.Kind == ir.ClientTurn && resolved[n-1].Kind == ir.ClientTurn {
				resolved[n-1].Items = slices.Concat(resolved[n-1].Items, turn.Items)
				continue
			}
			resolved = append(resolved, turn)
		}
	}
	return resolved, nil
}

// Segment is a run of turns of which all or none are restored.
type Segment struct {
	// Restored is set for a segment that is a single restored turn.
	Restored *ir.Restored
	Turns    []ir.Turn
	// Leading is true for turns at the start of the conversation, where a
	// protocol may move system messages to a top-level field.
	Leading bool
}

// SegmentTurns splits a conversation at its restored turns.
func SegmentTurns(turns []ir.Turn) []Segment {
	var segments []Segment
	for i, turn := range turns {
		if turn.Kind == ir.RestoredTurn {
			segments = append(segments, Segment{Restored: turn.Restored})
			continue
		}
		if n := len(segments); n == 0 || segments[n-1].Restored != nil {
			segments = append(segments, Segment{Leading: i == 0})
		}
		last := &segments[len(segments)-1]
		last.Turns = append(last.Turns, turn)
	}
	return segments
}
