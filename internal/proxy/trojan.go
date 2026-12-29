package proxy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

// dialTrojan leaves the request header to be sent with the first data, so that
// both share a TLS record.
func (d *dialer) dialTrojan(ctx context.Context, config *shared.Trojan, target Target) (*connection, error) {
	if err := target.validate("Trojan", maxDomainBytes); err != nil {
		return nil, err
	}
	socket, err := d.connect(ctx, config.Host, config.Port, false)
	if err != nil {
		return nil, err
	}
	conn, err := negotiate(socket, func() (httpx.DuplexStream, error) {
		options := httpx.TLSOptions{Host: config.Host, Insecure: config.AllowInsecure != nil && *config.AllowInsecure}
		if config.SNI != nil {
			options.Host = *config.SNI
		}
		stream, err := d.socketDial.StartTLS(ctx, socket, options)
		if err != nil {
			return nil, newDialError(StageOuterTLS, "outer tls handshake to trojan server failed", err)
		}
		return stream, nil
	})
	if err != nil {
		return nil, err
	}
	if conn.prefix, err = buildTrojanHeader(config.Password, target); err != nil {
		return nil, err
	}
	return conn, nil
}

func buildTrojanHeader(password string, target Target) ([]byte, error) {
	digest := sha256.Sum224(shared.UTF8Bytes(password))
	const crlf, commandConnect = "\r\n", 1
	header := append(hex.AppendEncode(nil, digest[:]), crlf...)
	header, err := target.appendSOCKSAddress(append(header, commandConnect), "Trojan")
	if err != nil {
		return nil, err
	}
	return append(header, crlf...), nil
}
