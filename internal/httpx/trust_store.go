package httpx

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"sync"

	"golang.org/x/crypto/x509roots/fallback/bundle"
)

var mozillaRoots = sync.OnceValues(func() (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	for root := range bundle.Roots() {
		certificate, err := x509.ParseCertificate(root.Certificate)
		if err != nil {
			return nil, err
		}
		if root.Constraint == nil {
			pool.AddCert(certificate)
		} else {
			pool.AddCertWithConstraint(certificate, root.Constraint)
		}
	}
	return pool, nil
})

var (
	// ErrNoExtraCertificates reports extra CA PEM data with no certificate blocks.
	ErrNoExtraCertificates = errors.New("no certificates found in the extra CA certificates")
	// ErrExtraCertificateBase64 reports an extra CA certificate block with invalid base64.
	ErrExtraCertificateBase64 = errors.New("extra CA certificate has invalid base64")
	// ErrExtraCertificateASN1 reports an extra CA certificate block with invalid ASN.1.
	ErrExtraCertificateASN1 = errors.New("extra CA certificate has invalid ASN.1")
	// ErrExtraCertificateNotProcType reports a blank line inside an extra CA certificate body.
	ErrExtraCertificateNotProcType = errors.New("extra CA certificate has an invalid encryption header")
	// ErrExtraCertificateEndLine reports an extra CA certificate block without a matching end line.
	ErrExtraCertificateEndLine = errors.New("extra CA certificate has an invalid end line")
)

var certificatePEMBegin = []byte("-----BEGIN CERTIFICATE-----")
var certificatePEMEnd = []byte("-----END CERTIFICATE-----")

// NewTrustStore returns the embedded Mozilla root certificates together with
// those in extraPEM, the content of the file named by NODE_EXTRA_CA_CERTS. The
// certificates of the host system are not consulted. If extraPEM has no
// non-empty certificate block, it returns [ErrNoExtraCertificates]. If any
// certificate block is malformed, parsing stops and the certificates before it
// are returned together with [ErrExtraCertificateBase64],
// [ErrExtraCertificateASN1], [ErrExtraCertificateNotProcType], or
// [ErrExtraCertificateEndLine].
func NewTrustStore(extraPEM []byte) (*x509.CertPool, error) {
	roots, err := mozillaRoots()
	if err != nil {
		return nil, err
	}
	pool := roots.Clone()
	if len(extraPEM) == 0 {
		return pool, nil
	}
	added, err := addExtraCertificates(pool, extraPEM)
	if err != nil {
		if added {
			return pool, err
		}
		return nil, err
	}
	if !added {
		return nil, ErrNoExtraCertificates
	}
	return pool, nil
}

func addExtraCertificates(pool *x509.CertPool, extraPEM []byte) (bool, error) {
	added := false
	lines := bytes.Split(extraPEM, []byte{'\n'})
	for i := 0; i < len(lines); i++ {
		if !bytes.Equal(trimPEMLine(lines[i]), certificatePEMBegin) {
			continue
		}
		var body []byte
		terminated := false
		markerAfterBody := false
		for i++; i < len(lines); i++ {
			line := trimPEMLine(lines[i])
			if len(line) == 0 {
				if i+1 < len(lines) && len(trimPEMLine(lines[i+1])) == 0 {
					return added, ErrExtraCertificateEndLine
				}
				if len(body) == 0 {
					continue
				}
				if i+1 >= len(lines) {
					continue
				}
				next := trimPEMLine(lines[i+1])
				if bytes.Equal(next, certificatePEMEnd) {
					return added, nil
				}
				if bytes.HasPrefix(next, []byte("-----")) || bytes.HasPrefix(bytes.TrimLeft(next, " \t"), []byte("-----END")) {
					return added, ErrExtraCertificateEndLine
				}
				return added, ErrExtraCertificateNotProcType
			}
			if bytes.HasPrefix(line, []byte("-----")) {
				if bytes.HasPrefix(line, []byte("-----END")) {
					if !bytes.Equal(line, certificatePEMEnd) {
						return added, ErrExtraCertificateEndLine
					}
					terminated = true
					break
				}
				if len(body) == 0 {
					return added, nil
				}
				markerAfterBody = true
				break
			}
			if bytes.HasPrefix(bytes.TrimLeft(line, " \t"), []byte("-----END")) {
				return added, ErrExtraCertificateEndLine
			}
			body = append(body, line...)
		}
		if !terminated && !markerAfterBody {
			return added, ErrExtraCertificateEndLine
		}
		encoded := removePEMWhitespace(body)
		if len(encoded) == 0 {
			return added, nil
		}
		der := make([]byte, base64.StdEncoding.DecodedLen(len(encoded)))
		n, err := base64.StdEncoding.Decode(der, encoded)
		if err != nil {
			return added, ErrExtraCertificateBase64
		}
		certificate, err := x509.ParseCertificate(der[:n])
		if err != nil {
			return added, ErrExtraCertificateASN1
		}
		pool.AddCert(certificate)
		added = true
		if markerAfterBody {
			i--
		}
	}
	return added, nil
}

func trimPEMLine(line []byte) []byte {
	return bytes.TrimRight(line, " \t\r")
}

func removePEMWhitespace(data []byte) []byte {
	cleaned := make([]byte, 0, len(data))
	for _, b := range data {
		switch b {
		case ' ', '\t', '\r', '\n':
			continue
		}
		cleaned = append(cleaned, b)
	}
	return cleaned
}
