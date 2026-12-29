package chatcommon

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"math"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const ivBytes = 12

var affinityDataKeys = []string{"version", "origin", "syntheticItem", "affinity", "opaqueBlobCompatibilityIdentity"}
var affinityTargetKeys = []string{"upstreamId", "modelId", "rules"}
var compatibilityIdentityKeys = []string{"upstreamId", "key"}

type AffinityCodec struct{ gcm cipher.AEAD }
type AffinityWrapOptions struct{ SyntheticItem bool }

func NewAffinityCodec(serverSecret string) (*AffinityCodec, error) {
	key, err := repo.DeriveServerSecretSubkey(serverSecret, repo.AffinityDomain)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &AffinityCodec{gcm}, nil
}

func authenticatedCarrierData(domain string, original []byte) ([]byte, error) {
	domain = j.ToWellFormed(domain)
	if len(domain) > math.MaxUint16 {
		return nil, j.RangeErrorf("Affinity carrier domain exceeds the 2-byte length marker")
	}
	b := make([]byte, 2, 2+len(domain)+len(original))
	binary.BigEndian.PutUint16(b, uint16(len(domain)))
	return append(append(b, domain...), original...), nil
}

func (t AffinityTarget) object() *j.Object {
	o := j.NewObject(j.M("upstreamId", t.UpstreamID), j.M("modelId", t.ModelID))
	if t.Rules != nil {
		o.Set("rules", t.Rules)
	}
	return o
}

func (c *AffinityCodec) Wrap(value *string, identity AffinityIdentity, domain string, opts AffinityWrapOptions) (string, error) {
	if opts.SyntheticItem && value != nil {
		return "", j.TypeErrorf("A synthetic affinity item cannot carry an original value")
	}
	var original *core.OpaqueValue
	var raw []byte
	data := j.NewObject(j.M("version", j.Int(2)))
	if value != nil {
		original = new(core.DecodeOpaqueValue(*value))
		raw = original.Bytes
		data.Set("origin", string(original.Origin))
	}
	if opts.SyntheticItem {
		data.Set("syntheticItem", true)
	}
	data.Set("affinity", identity.AffinityTarget.object())
	data.Set("opaqueBlobCompatibilityIdentity", identity.Compatibility)
	aad, err := authenticatedCarrierData(domain, raw)
	if err != nil {
		return "", err
	}
	plain, err := j.Encode(data)
	if err != nil {
		return "", err
	}
	iv := make([]byte, ivBytes, ivBytes+len(plain)+c.gcm.Overhead())
	rand.Read(iv)
	encrypted := c.gcm.Seal(iv, iv, plain, aad)
	if len(encrypted) > core.MaxOpaqueTrailerBytes {
		return "", j.RangeErrorf("Encrypted affinity data exceeds the 2-byte length marker")
	}
	return core.AppendOpaqueTrailer(original, encrypted)
}

func hasOnlyKeys(o *j.Object, keys []string) bool {
	for k := range o.All() {
		if !slices.Contains(keys, k) {
			return false
		}
	}
	return true
}

func isRecord(v any) bool { _, ok := v.(*j.Object); return ok }
func parseAffinityData(v any) (DecodedAffinityBlob, bool) {
	var invalid DecodedAffinityBlob
	o, ok := v.(*j.Object)
	if !ok || !hasOnlyKeys(o, affinityDataKeys) {
		return invalid, false
	}
	if n, ok := o.Number("version"); !ok || n.Float64() != 2 {
		return invalid, false
	}
	a := object(o, "affinity")
	id := object(o, "opaqueBlobCompatibilityIdentity")
	if a == nil || id == nil || !hasOnlyKeys(a, affinityTargetKeys) || !hasOnlyKeys(id, compatibilityIdentityKeys) {
		return invalid, false
	}
	if o.Has("origin") {
		switch o.Field("origin") {
		case "base64", "base64url", "raw":
		default:
			return invalid, false
		}
	}
	if o.Has("syntheticItem") && (o.Field("syntheticItem") != true || o.Has("origin")) {
		return invalid, false
	}
	u, uok := a.String("upstreamId")
	m, mok := a.String("modelId")
	if !uok || !mok || a.Has("rules") && !isRecord(a.Field("rules")) {
		return invalid, false
	}
	_, hasID := id.String("upstreamId")
	if text(id, "key") == "" || id.Has("upstreamId") && !hasID {
		return invalid, false
	}
	return DecodedAffinityBlob{Kind: "owned", Version: 2, Origin: core.OpaqueOrigin(text(o, "origin")), SyntheticItem: o.Has("syntheticItem"), Affinity: AffinityTarget{u, m, object(a, "rules")}, Compatibility: id}, true
}

func (c *AffinityCodec) Unwrap(value, domain string) (DecodedAffinityBlob, error) {
	foreign := DecodedAffinityBlob{Kind: "foreign", Value: &value}
	original, encrypted, ok := core.SplitOpaqueTrailer(value, ivBytes+c.gcm.Overhead())
	if !ok {
		return foreign, nil
	}
	aad, err := authenticatedCarrierData(domain, original)
	if err != nil {
		return DecodedAffinityBlob{}, err
	}
	plain, err := c.gcm.Open(nil, encrypted[:ivBytes], encrypted[ivBytes:], aad)
	if err != nil {
		return foreign, nil
	}
	s, err := j.DecodeUTF8(plain)
	if err != nil {
		return foreign, nil
	}
	data, err := j.Parse(strings.TrimPrefix(s, "\uFEFF"))
	if err != nil {
		return foreign, nil
	}
	d, ok := parseAffinityData(data)
	if !ok {
		return foreign, nil
	}
	if d.Origin == "" {
		if len(original) != 0 {
			return foreign, nil
		}
	} else {
		v, err := (core.OpaqueValue{Origin: d.Origin, Bytes: original}).Encode()
		if err != nil {
			return DecodedAffinityBlob{}, err
		}
		d.Value = &v
	}
	return d, nil
}
