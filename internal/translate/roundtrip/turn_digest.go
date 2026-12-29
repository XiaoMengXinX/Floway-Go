package roundtrip

import (
	"bytes"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// MaterialFunc projects a source turn onto what its digest covers, as defined
// by the given version of the format. The order of members is significant.
type MaterialFunc func(turn jsonx.Value, version int) (jsonx.Value, error)

// ComputeTurnDigest returns the digest of a turn for a new sidecar.
func (materialOf MaterialFunc) ComputeTurnDigest(turn jsonx.Value) ([]byte, error) {
	if jsonx.ContainsLazyText(turn) {
		return nil, jsonx.TypeErrorf("Turn contains spilled LazyText; unspill before computing turn digest")
	}
	material, err := materialOf(turn, SidecarVersion)
	if err != nil {
		return nil, err
	}
	return digestMaterial(material)
}

// VerifyTurnDigest reports whether digest is that of the turn in a version of
// the format. It is false for unknown versions.
func (materialOf MaterialFunc) VerifyTurnDigest(turn jsonx.Value, digest []byte, version int) (bool, error) {
	if jsonx.ContainsLazyText(turn) {
		return false, jsonx.TypeErrorf("Turn contains spilled LazyText; unspill before verifying turn digest")
	}
	if version < 1 || version > SidecarVersion {
		return false, nil
	}
	material, err := materialOf(turn, version)
	if err != nil {
		return false, err
	}
	return verifyMaterial(material, digest)
}

func digestMaterial(material jsonx.Value) ([]byte, error) {
	if jsonx.ContainsLazyText(material) {
		return nil, jsonx.TypeErrorf("Replay material contains spilled LazyText; unspill before computing turn digest")
	}
	text, err := jsonx.Encode(material)
	if err != nil || material == jsonx.Undefined {
		return nil, jsonx.TypeErrorf("Replay material is not JSON-serializable")
	}
	return HashContent(string(text)), nil
}

func verifyMaterial(material jsonx.Value, digest []byte) (bool, error) {
	computed, err := digestMaterial(material)
	return bytes.Equal(computed, digest), err
}

// GroupMaterials groups materials so that a digest does not depend on how items
// of different kinds are interleaved. It returns an array of [bucket, materials]
// pairs, sorted by bucket. bucketOf may be nil, which means the "type" of the
// material.
func GroupMaterials(materials []*jsonx.Object, bucketOf func(material *jsonx.Object) jsonx.Value) *jsonx.Array {
	buckets := map[jsonx.Value]*jsonx.Array{}
	var names []jsonx.Value
	for _, material := range materials {
		name := material.Field("type")
		if bucketOf != nil {
			name = bucketOf(material)
		}
		if buckets[name] == nil {
			buckets[name] = jsonx.NewArray()
			names = append(names, name)
		}
		buckets[name].Append(material)
	}
	// Missing types keep their own bucket and compare equal to string keys.
	slices.SortStableFunc(names, func(a, b jsonx.Value) int {
		left, lok := a.(string)
		right, rok := b.(string)
		if lok && rok {
			return jsonx.Compare(left, right)
		}
		return 0
	})
	groups := jsonx.NewArray()
	for _, name := range names {
		groups.Append(jsonx.NewArray(name, buckets[name]))
	}
	return groups
}
