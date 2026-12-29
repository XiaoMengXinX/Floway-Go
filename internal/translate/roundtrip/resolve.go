package roundtrip

import (
	"context"
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Recognition finds and checks sidecars in the assistant turns of a source
// protocol.
type Recognition interface {
	// Inspect returns everything in a turn that may be a sidecar, in the order of
	// the turn.
	Inspect(turn jsonx.Value) ([]Carrier, error)
	// VerifyTurnDigest is as described at [MaterialFunc.VerifyTurnDigest]. The
	// turn contains no LazyText.
	VerifyTurnDigest(turn jsonx.Value, digest []byte, version int) (bool, error)
	// CollectCandidates returns the contents of a turn that can be referenced:
	// text values, which may be LazyText, and objects.
	CollectCandidates(turn jsonx.Value) ([]jsonx.Value, error)
}

// Carrier is a place in a turn that may hold a sidecar.
type Carrier struct {
	Data string
	// WithoutSidecar returns a copy of the turn without the carrier.
	WithoutSidecar func() (jsonx.Value, error)
}

// RestoreTurn recovers the native turn of the target protocol from an assistant
// turn that a client of the source protocol has sent. ok is false if the turn
// has no sidecar for the target or was changed by the client; it has to be
// translated by way of the IR then. store may be nil.
func RestoreTurn(ctx context.Context, source, target Protocol, turn jsonx.Value, codec SidecarCodec, recognition Recognition, store jsonx.BlobStore) (native jsonx.Value, ok bool, err error) {
	carriers, err := recognition.Inspect(turn)
	if err != nil {
		return nil, false, err
	}
	var recognized *sidecar
	var carrier Carrier
	for _, candidate := range carriers {
		decoded, err := decodeSidecar(codec, source, candidate.Data)
		if err != nil {
			return nil, false, err
		}
		if decoded == nil {
			continue
		}
		if recognized != nil {
			return nil, false, errors.New("Assistant turn has multiple recognized round-trip sidecars")
		}
		recognized, carrier = decoded, candidate
	}
	if recognized == nil || recognized.Target != target {
		return nil, false, nil
	}

	visible, err := carrier.WithoutSidecar()
	if err != nil {
		return nil, false, err
	}
	cache := &jsonx.BlobCache{}
	unspilled, err := jsonx.UnspillAll(ctx, visible, store, cache)
	if err != nil {
		return nil, false, err
	}
	unchanged, err := recognition.VerifyTurnDigest(unspilled, recognized.SourceTurnDigest, recognized.Version)
	if err != nil || !unchanged {
		return nil, false, err
	}
	candidates, err := recognition.CollectCandidates(visible)
	if err != nil {
		return nil, false, err
	}
	native, err = restoreTurn(ctx, target, candidates, recognized.TargetTurn, recognized.ReferencedContentHashes, store, cache)
	return native, err == nil, err
}
