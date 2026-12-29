package server

import (
	"context"
	"crypto/subtle"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func TimingSafeEqual(a, b []byte) (bool, error) {
	if len(a) != len(b) {
		return false, &httpx.SystemError{Name: "RangeError", Code: "ERR_CRYPTO_TIMING_SAFE_EQUAL_LENGTH", Message: "Input buffers must have the same byte length"}
	}
	return subtle.ConstantTimeCompare(a, b) == 1, nil
}

var nodeRoots = sync.OnceValue(func() *x509.CertPool {
	return loadExtraCACerts(os.Getenv("NODE_EXTRA_CA_CERTS"), os.Stderr)
})

func loadExtraCACerts(path string, stderr io.Writer) *x509.CertPool {
	if path == "" {
		return nil
	}
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return nil
	}
	pem, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(stderr, "Warning: Ignoring extra certs from `%s`, load failed: %s\n", path, extraCACertsFileError(err))
		return nil
	}
	pool, err := httpx.NewTrustStore(pem)
	if err == nil {
		return pool
	}
	if errors.Is(err, httpx.ErrNoExtraCertificates) {
		return nil
	}
	fmt.Fprintf(stderr, "Warning: Ignoring extra certs from `%s`, load failed: %s\n", path, extraCACertsPEMError(err))
	return pool
}

func extraCACertsPEMError(err error) string {
	switch {
	case errors.Is(err, httpx.ErrExtraCertificateBase64):
		return "error:04800064:PEM routines::bad base64 decode"
	case errors.Is(err, httpx.ErrExtraCertificateASN1):
		return "error:0488000D:PEM routines::ASN1 lib"
	case errors.Is(err, httpx.ErrExtraCertificateNotProcType):
		return "error:0480006B:PEM routines::not proc type"
	case errors.Is(err, httpx.ErrExtraCertificateEndLine):
		return "error:04800066:PEM routines::bad end line"
	default:
		return err.Error()
	}
}

func extraCACertsFileError(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		reason := errno.Error()
		if reason != "" {
			reason = strings.ToUpper(reason[:1]) + reason[1:]
		}
		return fmt.Sprintf("error:%08X:system library::%s", 0x80000000|uint32(errno), reason)
	}
	return err.Error()
}

var nodeClient = sync.OnceValue(func() *httpx.Client { return httpx.NewClient(httpx.ClientOptions{RootCAs: nodeRoots()}) })

func NodeFetch(ctx context.Context, rawURL string, init httpx.FetchInit) (*httpx.Response, error) {
	return fetchWith(ctx, nodeClient().Fetch, rawURL, init)
}

func prepareBody(ctx context.Context, init *httpx.FetchInit, length float64) error {
	if length < 0 || length > 1<<53-1 || math.Trunc(length) != length {
		return jsonx.RangeErrorf("Replayable body content length must be a non-negative safe integer")
	}
	if err := httpx.ValidateRequestHeaders(init.Headers); err != nil {
		return err
	}
	headers := make([]httpx.HeaderLine, 0, len(init.Headers)+1)
	for _, line := range init.Headers {
		if !strings.EqualFold(line.Name, "content-length") {
			headers = append(headers, line)
		}
	}
	headers = append(headers, httpx.HeaderLine{Name: "content-length", Value: strconv.FormatInt(int64(length), 10)})
	stream, err := init.Body.Open(ctx)
	if err != nil {
		return err
	}
	init.Headers = headers
	init.Body = httpx.NewPreparedBody(int64(length), stream)
	return nil
}

func fetchWith(ctx context.Context, fetch httpx.Fetcher, rawURL string, init httpx.FetchInit) (*httpx.Response, error) {
	switch init.Body.(type) {
	case nil, httpx.BytesBody, httpx.TextBody, httpx.FormBody:
		if init.Stream != nil {
			if err := httpx.ValidateFetchRequest(rawURL, init); err != nil {
				return nil, err
			}
			return nil, jsonx.TypeErrorf("RequestInit: duplex option is required when sending a body.")
		}
	default:
		if err := prepareBody(ctx, &init, float64(init.Body.ContentLength())); err != nil {
			return nil, err
		}
	}
	return fetch(ctx, rawURL, init)
}

var blockedAddresses = func() []netip.Prefix {
	var list []netip.Prefix
	for _, s := range strings.Fields(`
 0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12
 192.0.0.0/24 192.0.2.0/24 192.88.99.0/24 192.168.0.0/16 198.18.0.0/15
 198.51.100.0/24 203.0.113.0/24 224.0.0.0/4 240.0.0.0/4
 ::/128 ::1/128 64:ff9b::/96 64:ff9b:1::/48 100::/64 2001::/23 2001:db8::/32
 2002::/16 3fff::/20 fc00::/7 fe80::/10 ff00::/8`) {
		list = append(list, netip.MustParsePrefix(s))
	}
	return list
}()

func IsPublicIPAddress(address string) bool {
	ip, err := netip.ParseAddr(address)
	if err != nil || strings.HasPrefix(strings.ToLower(address), "::ffff:") {
		return false
	}
	ip = ip.WithZone("").Unmap()
	for _, p := range blockedAddresses {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

func nonPublicTargetError() error {
	return &httpx.SystemError{Name: "Error", Code: "ENETUNREACH", Message: "External resource target did not resolve exclusively to public IP addresses"}
}

type lookupOptions struct {
	All           bool
	Family, Hints int
}

type resolveAllFunc func(context.Context, string, lookupOptions) ([]string, error)

func resolveAll(ctx context.Context, host string, opts lookupOptions) ([]string, error) {
	return net.DefaultResolver.LookupHost(ctx, host)
}

func publicAddressLookup(ctx context.Context, resolve resolveAllFunc, host string, opts lookupOptions) ([]string, error) {
	all := opts.All
	opts.All = true
	addresses, err := resolve(ctx, host, opts)
	if err != nil {
		return nil, err
	}
	if len(addresses) == 0 {
		return nil, nonPublicTargetError()
	}
	for _, addr := range addresses {
		if !IsPublicIPAddress(addr) {
			return nil, nonPublicTargetError()
		}
	}
	if !all {
		return addresses[:1], nil
	}
	return addresses, nil
}

func dialPublic(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	addresses := []string{host}
	if _, err := netip.ParseAddr(host); err != nil {
		addresses, err = publicAddressLookup(ctx, resolveAll, host, lookupOptions{All: true})
		if err != nil {
			return nil, err
		}
	} else if !IsPublicIPAddress(host) {
		return nil, nonPublicTargetError()
	}
	var failures []error
	var dialer net.Dialer
	for _, ip := range addresses {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip, port))
		if err == nil {
			return conn, nil
		}
		failures = append(failures, err)
		if ctx.Err() != nil {
			return nil, httpx.AbortReason(ctx)
		}
	}
	return nil, errors.Join(failures...)
}

func NewExternalResourceFetcher() platform.ExternalResourceFetcher {
	client := httpx.NewClient(httpx.ClientOptions{Dial: dialPublic, RootCAs: nodeRoots()})
	return externalFetcher(client.Fetch)
}

func externalFetcher(fetch httpx.Fetcher) platform.ExternalResourceFetcher {
	return func(ctx context.Context, target *weburl.URL) (*httpx.Response, error) {
		host := platform.NormalizeDialHost(target.Hostname())
		if _, err := netip.ParseAddr(host); err == nil && !IsPublicIPAddress(host) {
			return nil, nonPublicTargetError()
		}
		if ctx.Err() != nil {
			return nil, httpx.AbortReason(ctx)
		}
		switch target.Protocol() {
		case "file:":
			return nil, &httpx.FetchError{Message: "fetch failed", Cause: errors.New("not implemented... yet...")}
		case "http:", "https:":
			if badFetchPort(target.Port()) {
				return nil, &httpx.FetchError{Message: "fetch failed", Cause: errors.New("bad port")}
			}
		}
		r, err := fetch(ctx, target.String(), httpx.FetchInit{Redirect: httpx.RedirectManual})
		if err != nil {
			return nil, err
		}
		return &httpx.Response{Status: r.Status, StatusText: r.StatusText, Headers: httpx.NewHeaders(r.Headers.Lines()), Body: r.Body}, nil
	}
}

// Ports blocked by the Fetch standard.
func badFetchPort(port string) bool {
	switch port {
	case "0", "1", "7", "9", "11", "13", "15", "17", "19", "20", "21", "22", "23", "25", "37", "42", "43", "53", "69", "77", "79", "87", "95", "101", "102", "103", "104", "109", "110", "111", "113", "115", "117", "119", "123", "135", "137", "139", "143", "161", "179", "389", "427", "465", "512", "513", "514", "515", "526", "530", "531", "532", "540", "548", "554", "556", "563", "587", "601", "636", "989", "990", "993", "995", "1719", "1720", "1723", "2049", "3659", "4045", "5060", "5061", "6000", "6566", "6665", "6666", "6667", "6668", "6669", "6697", "10080":
		return true
	}
	return false
}
