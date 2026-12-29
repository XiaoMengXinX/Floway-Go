package httpx

import (
	"crypto/x509"
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// hostIdentity is the name that a TLS peer must prove, a DNS name or an address.
type hostIdentity struct {
	name string
	ip   netip.Addr // valid for an address
}

func parseHostIdentity(host string) (hostIdentity, error) {
	if ip, err := netip.ParseAddr(host); err == nil && ip.Zone() == "" {
		return hostIdentity{host, ip}, nil
	}
	if host == "" || strings.ContainsAny(host, ":%") || strings.ContainsFunc(host, jsonx.IsSpace) ||
		host[0] == '[' || host[len(host)-1] == ']' || allNumericLabels(host) {
		return hostIdentity{}, errors.New("Invalid TLS host identity " + host)
	}
	return hostIdentity{name: host}, nil
}

func allNumericLabels(host string) bool {
	for label := range strings.SplitSeq(host, ".") {
		if label != "" && (label[0] == '+' || label[0] == '-') {
			label = label[1:]
		}
		digits, base := label, 10
		if len(label) > 2 && strings.EqualFold(label[:2], "0x") {
			digits, base = label[2:], 16
		}
		if label != "" && !isNumber(digits, base) {
			return false
		}
	}
	return true
}

func isNumber(digits string, base int) bool {
	for i := range len(digits) {
		if _, err := strconv.ParseUint(digits[i:i+1], base, 8); err != nil {
			return false
		}
	}
	return true
}

// check applies the rules of Node.js' tls.checkServerIdentity. Unlike
// [x509.Certificate.VerifyHostname] they fall back to the common name if there
// are no DNS names, and allow a wildcard next to other characters.
func (id hostIdentity) check(certificate *x509.Certificate) error {
	if id.ip.IsValid() {
		var addresses []string
		for _, raw := range certificate.IPAddresses {
			address, _ := netip.AddrFromSlice(raw)
			if address == id.ip {
				return nil
			}
			addresses = append(addresses, address.String())
		}
		return identityError("IP: " + id.name + " is not in the cert's list: " + strings.Join(addresses, ", "))
	}
	host := strings.TrimSuffix(id.name, ".")
	matches := func(pattern string) bool { return matchHostname(host, pattern) }
	if len(certificate.DNSNames) > 0 {
		if slices.ContainsFunc(certificate.DNSNames, matches) {
			return nil
		}
		return identityError("Host: " + host + ". is not in the cert's altnames: " + subjectAltNames(certificate))
	}
	commonNames := subjectCommonNames(certificate)
	if len(commonNames) == 0 {
		return identityError("Cert does not contain a DNS name")
	}
	if slices.ContainsFunc(commonNames, matches) {
		return nil
	}
	return identityError("Host: " + host + ". is not cert's CN: " + strings.Join(commonNames, ","))
}

func identityError(reason string) error {
	return &SystemError{
		Name:    "Error",
		Code:    "ERR_TLS_CERT_ALTNAME_INVALID",
		Message: "Hostname/IP does not match certificate's altnames: " + reason,
	}
}

func subjectAltNames(certificate *x509.Certificate) string {
	var names []string
	for _, name := range certificate.DNSNames {
		names = append(names, "DNS:"+name)
	}
	for _, raw := range certificate.IPAddresses {
		names = append(names, "IP Address:"+raw.String())
	}
	return strings.Join(names, ", ")
}

func subjectCommonNames(certificate *x509.Certificate) []string {
	var names []string
	for _, attribute := range certificate.Subject.Names {
		if name, ok := attribute.Value.(string); ok && name != "" && attribute.Type.String() == "2.5.4.3" {
			names = append(names, name)
		}
	}
	return names
}

func matchHostname(host, pattern string) bool {
	pattern = strings.TrimSuffix(pattern, ".")
	hostLabels := strings.Split(strings.ToLower(host), ".")
	patternLabels := strings.Split(strings.ToLower(pattern), ".")
	if len(hostLabels) != len(patternLabels) || slices.Contains(patternLabels, "") ||
		strings.ContainsFunc(pattern, func(r rune) bool { return r < 0x21 || r > 0x7F }) ||
		!slices.Equal(hostLabels[1:], patternLabels[1:]) {
		return false
	}
	first, wildcard := hostLabels[0], patternLabels[0]
	prefix, suffix, found := strings.Cut(wildcard, "*")
	if !found || strings.Contains(wildcard, "xn--") {
		return first == wildcard
	}
	return !strings.Contains(suffix, "*") && len(patternLabels) > 2 && len(prefix)+len(suffix) <= len(first) &&
		strings.HasPrefix(first, prefix) && strings.HasSuffix(first, suffix)
}
