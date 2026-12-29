package httpx

import (
	"crypto/tls"
	"slices"

	utls "github.com/refraction-networking/utls"
)

// helloConn writes the prefix and the first TLS record in one operation.
type helloConn struct {
	transportConn
	prefix            []byte
	sent, writeFailed bool
}

func (c *helloConn) Write(p []byte) (int, error) {
	if c.sent {
		return c.transportConn.Write(p)
	}
	c.sent = true
	first := slices.Concat(c.prefix, p)
	// The userspace profile uses the TLS 1.2 legacy record version.
	first[len(c.prefix)+2] = 3
	n, err := c.transportConn.Write(first)
	c.writeFailed = err != nil
	return max(0, n-len(c.prefix)), err
}

func userspaceClient(conn *helloConn, config *tls.Config) (*utls.UConn, error) {
	cfg := &utls.Config{ServerName: config.ServerName, InsecureSkipVerify: true, NextProtos: config.NextProtos}
	if config.VerifyConnection != nil {
		cfg.VerifyConnection = func(state utls.ConnectionState) error {
			return config.VerifyConnection(tls.ConnectionState{PeerCertificates: state.PeerCertificates})
		}
	}
	suites := config.CipherSuites
	if suites == nil {
		suites = []uint16{tls.TLS_AES_256_GCM_SHA384, tls.TLS_AES_128_GCM_SHA256}
	}
	curves := []utls.CurveID{utls.X25519, utls.X25519MLKEM768, utls.CurveP256, utls.CurveP384}
	shares := make([]utls.KeyShare, len(curves))
	for i, curve := range curves {
		shares[i].Group = curve
	}
	spec := utls.ClientHelloSpec{CipherSuites: suites, CompressionMethods: []byte{0}, Extensions: []utls.TLSExtension{
		&utls.RenegotiationInfoExtension{},
		&utls.SNIExtension{},
		&utls.SupportedCurvesExtension{Curves: curves},
		&utls.SessionTicketExtension{},
		&utls.SupportedVersionsExtension{Versions: []uint16{tls.VersionTLS13, tls.VersionTLS12}},
		&utls.SignatureAlgorithmsExtension{SupportedSignatureAlgorithms: []utls.SignatureScheme{0x0403, 0x0503, 0x0804, 0x0401, 0x0501, 0x0601}},
		&utls.PSKKeyExchangeModesExtension{Modes: []uint8{0, 1}},
		&utls.KeyShareExtension{KeyShares: shares}}}
	if len(config.NextProtos) > 0 {
		spec.Extensions = append(spec.Extensions, &utls.ALPNExtension{AlpnProtocols: config.NextProtos})
	}
	client := utls.UClient(conn, cfg, utls.HelloCustom)
	return client, client.ApplyPreset(&spec)
}
