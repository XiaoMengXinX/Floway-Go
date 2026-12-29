package chatcommon

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"math"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

type SidecarDomain int

const (
	TranslatedAssistantTurn SidecarDomain = iota
	OpenAIResponsesHostedToolCall
	GeminiGenerateContentHostedToolCall
)
const signatureLength = sha256.Size

type SidecarCodecFactory struct {
	key   []byte
	mu    sync.Mutex
	cache map[string]*pendingDecode
}

type pendingDecode struct {
	result func() (*j.Object, error)
}

type sidecarCodec struct {
	factory *SidecarCodecFactory
	domain  SidecarDomain
}

func NewSidecarCodecFactory(serverSecret string) (*SidecarCodecFactory, error) {
	key, err := repo.DeriveServerSecretSubkey(serverSecret, repo.SidecarDomain)
	if err != nil {
		return nil, err
	}
	return &SidecarCodecFactory{key: key, cache: make(map[string]*pendingDecode)}, nil
}

func (f *SidecarCodecFactory) CodecFor(domain SidecarDomain) roundtrip.SidecarCodec {
	return sidecarCodec{f, domain}
}

func (f *SidecarCodecFactory) sign(data []byte) []byte {
	mac := hmac.New(sha256.New, f.key)
	mac.Write(data)
	return mac.Sum(nil)
}

func (c sidecarCodec) Encode(payload any) (string, error) {
	if payload == j.Undefined {
		return "", j.TypeErrorf("Sidecar payload must not be undefined")
	}
	data, err := EncodeCBORValue(j.NewObject(j.M("domain", j.Int(int64(c.domain))), j.M("payload", payload)))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(append(c.factory.sign(data), data...)), nil
}

func hasValidDomain(o *j.Object) bool {
	f, ok := j.ReadFinite(o.Field("domain"))
	return ok && math.Trunc(f) == f
}

func (f *SidecarCodecFactory) decodeEnvelope(encoded string) (*j.Object, error) {
	buf, err := j.DecodeForgivingBase64(encoded)
	if err != nil || len(buf) < signatureLength || !hmac.Equal(buf[:signatureLength], f.sign(buf[signatureLength:])) {
		return nil, nil
	}
	v, err := decodeCBOR(buf[signatureLength:])
	if err != nil {
		return nil, err
	}
	o, ok := v.(*j.Object)
	if !ok {
		return nil, j.TypeErrorf("Authenticated sidecar envelope is invalid")
	}
	if !hasValidDomain(o) {
		return nil, j.TypeErrorf("Authenticated sidecar domain is invalid")
	}
	return o, nil
}

func (f *SidecarCodecFactory) pending(encoded string) *pendingDecode {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.cache[encoded]
	if p == nil {
		p = &pendingDecode{sync.OnceValues(func() (*j.Object, error) { return f.decodeEnvelope(encoded) })}
		f.cache[encoded] = p
	}
	return p
}

func (c sidecarCodec) Decode(encoded string) (any, bool, error) {
	f := c.factory
	for {
		p := f.pending(encoded)
		o, err := p.result()
		if err != nil || o == nil {
			return nil, false, err
		}
		domain, _ := o.Number("domain")
		if domain.Float64() != float64(c.domain) {
			return nil, false, nil
		}
		// Only the claimant may restore the mutable payload.
		f.mu.Lock()
		if f.cache[encoded] != p {
			f.mu.Unlock()
			continue
		}
		delete(f.cache, encoded)
		f.mu.Unlock()
		payload, exists := o.Get("payload")
		if !exists {
			return nil, false, j.TypeErrorf("Authenticated sidecar payload is missing")
		}
		if payload == j.Undefined {
			return nil, false, j.TypeErrorf("Authenticated sidecar payload must not be undefined")
		}
		v, err := restoreCBORValue(payload)
		return v, err == nil, err
	}
}
