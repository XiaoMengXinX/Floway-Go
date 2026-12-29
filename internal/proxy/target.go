package proxy

import (
	"fmt"
	"math"
	"net/netip"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Target is the address to which a proxy is asked to connect. Host is ASCII, and
// IPv6 addresses have no brackets.
type Target struct {
	Host string
	Port int
}

// maxDomainBytes is the longest name that fits the one-byte length of an
// address in all protocols except HTTP.
const maxDomainBytes = 255

func (t Target) validate(protocol string, maxHostBytes int) error {
	if err := validateTargetPort(float64(t.Port), protocol); err != nil {
		return err
	}
	return validateTargetHost(t.Host, protocol, maxHostBytes)
}

func validateTargetPort(port float64, protocol string) error {
	if port < 1 || port > 65535 || math.Trunc(port) != port {
		return newDialError(StageConfig, fmt.Sprintf("%s: target port must be 1..65535, got %s", protocol, jsonx.FormatFloat(port)), nil)
	}
	return nil
}

// validateTargetHost checks a host for use in a proxy protocol. maxBytes is 0 if
// there is no limit.
func validateTargetHost(host, protocol string, maxBytes int) error {
	invalid := func(format string, args ...any) error {
		return newDialError(StageConfig, protocol+": target host "+fmt.Sprintf(format, args...), nil)
	}
	if host == "" {
		return invalid("is empty")
	}
	for _, r := range host {
		if r > 0x7f {
			return invalid("must be ASCII (punycode IDN before dial): %s", host)
		}
		if r < 0x21 || r == 0x7f {
			return invalid("contains a forbidden byte 0x%02x", r)
		}
	}
	if maxBytes > 0 && len(host) > maxBytes {
		return invalid("too long (%d bytes; ATYP domain is 1-byte length-prefixed, max %d)", len(host), maxBytes)
	}
	return nil
}

// addressTypes are the numbers a protocol gives to the types of addresses.
type addressTypes struct{ v4, domain, v6 byte }

var socksAddressTypes = addressTypes{v4: 1, domain: 3, v6: 4}

// appendAddress appends host with its type. A name must have at most
// [maxDomainBytes].
func appendAddress(dst []byte, host string, types addressTypes) []byte {
	if ip, ok := parseIPLiteral(host); ok {
		if ip.Is4() {
			return append(append(dst, types.v4), ip.AsSlice()...)
		}
		return append(append(dst, types.v6), ip.AsSlice()...)
	}
	return append(append(dst, types.domain, byte(len(host))), host...)
}

func parseIPLiteral(host string) (netip.Addr, bool) {
	ip, err := netip.ParseAddr(host)
	return ip, err == nil && ip.Zone() == ""
}

func formatHostForURI(host string) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

func appendPort(dst []byte, port int) []byte { return append(dst, byte(port>>8), byte(port)) }

// appendSOCKSAddress appends the address and port of t as SOCKS5 and the
// protocols modelled on it write them.
func (t Target) appendSOCKSAddress(dst []byte, protocol string) ([]byte, error) {
	if err := validateTargetPort(float64(t.Port), protocol); err != nil {
		return nil, err
	}
	return appendPort(appendAddress(dst, t.Host, socksAddressTypes), t.Port), nil
}
