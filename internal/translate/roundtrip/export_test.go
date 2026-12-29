package roundtrip

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

var (
	TagContentReferences   = tagContentReferences
	UntagContentReferences = untagContentReferences
	DigestMaterial         = digestMaterial
	VerifyMaterial         = verifyMaterial
	ReferenceTurn          = referenceTurn
	ReplaySpans            = replaySpans
	ErrMissingReference    = errMissingReference
)

func ReadVersion(value jsonx.Value) bool {
	_, ok := readVersion(value)
	return ok
}

// DecodeSidecar returns the members of a sidecar, or nil if it is foreign.
func DecodeSidecar(codec SidecarCodec, source Protocol, data string) (*jsonx.Object, error) {
	s, err := decodeSidecar(codec, source, data)
	if s == nil || err != nil {
		return nil, err
	}
	envelope := jsonx.NewObject(
		jsonx.M("v", jsonx.Int(int64(s.Version))),
		jsonx.M("source", string(s.Source)),
		jsonx.M("target", string(s.Target)),
		jsonx.M("targetTurn", s.TargetTurn),
		jsonx.M("sourceTurnDigest", s.SourceTurnDigest),
	)
	if s.ReferencedContentHashes != nil {
		envelope.Set("referencedContentHashes", s.ReferencedContentHashes)
	}
	return envelope, nil
}

func RestoreReferences(ctx context.Context, protocol Protocol, candidates []jsonx.Value, targetTurn jsonx.Value, hashes [][]byte, store jsonx.BlobStore) (jsonx.Value, error) {
	return restoreTurn(ctx, protocol, candidates, targetTurn, hashes, store, &jsonx.BlobCache{})
}
