package chatcommon

import (
	"runtime"
	"sync"
	"weak"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Values live as long as their keys. A value must not retain its key.
type identityMap[K, V any] struct {
	mu      sync.Mutex
	entries map[weak.Pointer[K]]V
}

func (m *identityMap[K, V]) load(key *K, create func() (V, error)) (V, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := weak.Make(key)
	if v, ok := m.entries[k]; ok {
		return v, nil
	}
	v, err := create()
	if err != nil {
		return v, err
	}
	if m.entries == nil {
		m.entries = make(map[weak.Pointer[K]]V)
	}
	m.entries[k] = v
	runtime.AddCleanup(key, func(k weak.Pointer[K]) {
		m.mu.Lock()
		delete(m.entries, k)
		m.mu.Unlock()
	}, k)
	return v, nil
}

var sidecarCodecFactoryCache identityMap[common.GatewayAuth, *SidecarCodecFactory]
var affinityCodecCache identityMap[common.GatewayAuth, *AffinityCodec]

func SidecarCodecFactoryFor(auth *common.GatewayAuth) (*SidecarCodecFactory, error) {
	return sidecarCodecFactoryCache.load(auth, func() (*SidecarCodecFactory, error) { return NewSidecarCodecFactory(auth.APIKey.ServerSecret) })
}

func AffinityCodecFor(auth *common.GatewayAuth) (*AffinityCodec, error) {
	return affinityCodecCache.load(auth, func() (*AffinityCodec, error) { return NewAffinityCodec(auth.APIKey.ServerSecret) })
}

type OpaqueBlobAffinity struct {
	OriginalValue *string
	SyntheticItem bool
	Compatibility *j.Object
}

type OpaqueBlobAffinitySlots map[string]*OpaqueBlobAffinity

var opaqueBlobAffinity = new(j.Symbol("floway.opaqueBlobAffinity"))

func HasOpaqueBlobAffinity(value *j.Object) bool {
	_, ok := value.Symbol(opaqueBlobAffinity)
	return ok
}

func ReadOpaqueBlobAffinitySlots(value *j.Object) OpaqueBlobAffinitySlots {
	raw, _ := value.Symbol(opaqueBlobAffinity)
	slots, _ := raw.(OpaqueBlobAffinitySlots)
	return slots
}

func WithOpaqueBlobAffinity(value *j.Object, slots OpaqueBlobAffinitySlots) *j.Object {
	out := value.ShallowCopy()
	out.SetSymbol(opaqueBlobAffinity, slots)
	return out
}

func StripOpaqueBlobAffinity(value *j.Object) *j.Object {
	if !HasOpaqueBlobAffinity(value) {
		return value
	}
	out := value.ShallowCopy()
	out.DeleteSymbol(opaqueBlobAffinity)
	return out
}
