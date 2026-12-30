package contracts

import (
	"net/netip"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const PasskeyNameMaxLength = 64

var PasskeyDeviceTypes = []string{"singleDevice", "multiDevice"}

type PasskeyOriginState struct {
	Ready                bool
	Reason, Origin, RPID string
}

func ResolvePasskeyOrigin(publicOrigin *string) PasskeyOriginState {
	if publicOrigin == nil {
		return PasskeyOriginState{Reason: "missing"}
	}
	u, issue := parsePublicOrigin(*publicOrigin)
	if issue != "" {
		return PasskeyOriginState{Reason: "missing"}
	}
	host := u.Hostname()
	if isIPAddressHostname(host) {
		return PasskeyOriginState{Reason: "ip-address"}
	}
	return PasskeyOriginState{Ready: true, Origin: u.Origin(), RPID: host}
}

func isIPAddressHostname(host string) bool {
	ip, err := netip.ParseAddr(host)
	return host[0] == '[' || err == nil && ip.Is4()
}

func (s PasskeyOriginState) Object() *j.Object {
	if !s.Ready {
		return j.NewObject(j.M("ready", false), j.M("reason", s.Reason))
	}
	return j.NewObject(j.M("ready", true), j.M("origin", s.Origin), j.M("rpId", s.RPID))
}
