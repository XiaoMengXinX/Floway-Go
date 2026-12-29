package platform

import (
	"context"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

// FetchOptions are the optional parts of [InitFetch].
type FetchOptions struct {
	// ContentDecoders extend the codings that responses received over sockets
	// may have.
	ContentDecoders httpx.ContentDecoders
	// WebSocketFetch is set if the runtime implements WebSockets itself.
	WebSocketFetch httpx.UpgradeFetcher
}

type fetchCapability struct {
	fetcher httpx.Fetcher
	options FetchOptions
}

var fetch = capability[fetchCapability]{missing: "Fetch not initialized — call initFetch() first"}

// InitFetch registers the fetcher for direct requests. It replaces the options
// of an earlier call as well.
func InitFetch(fetcher httpx.Fetcher, options FetchOptions) {
	fetch.init(fetchCapability{fetcher, options})
}

func Fetcher() httpx.Fetcher { return fetch.get().fetcher }

// WebSocketFetch returns nil if WebSockets are opened over sockets.
func WebSocketFetch() httpx.UpgradeFetcher { return fetch.get().options.WebSocketFetch }

func ContentDecoders() httpx.ContentDecoders { return fetch.get().options.ContentDecoders }

// ExternalResourceFetcher downloads a resource that a client refers to, such as
// an image. ctx covers the response body as well.
type ExternalResourceFetcher func(ctx context.Context, url *weburl.URL) (*httpx.Response, error)

var externalResourceFetcher = capability[ExternalResourceFetcher]{
	missing: "External resource fetcher not initialized — call initExternalResourceFetcher() first",
}

func InitExternalResourceFetcher(fetcher ExternalResourceFetcher) {
	externalResourceFetcher.init(fetcher)
}

func GetExternalResourceFetcher() ExternalResourceFetcher { return externalResourceFetcher.get() }

// SocketDial opens connections for requests that do not go through the fetcher.
// A failure caused by ctx is reported as [httpx.AbortReason].
type SocketDial interface {
	// Connect opens a TCP connection, with TLS on top if useTLS is set; host is
	// then also the SNI and the identity to verify. The end of ctx closes the
	// connection at any time.
	Connect(ctx context.Context, host string, port int, useTLS bool) (DialedSocket, error)
	// StartTLS adds TLS to an open stream like [httpx.StartTLS], using the roots
	// the process trusts if options has none. It accepts an IPv6 address in
	// brackets as a host.
	StartTLS(ctx context.Context, transport httpx.DuplexStream, options httpx.TLSOptions) (httpx.DuplexStream, error)
}

// DialedSocket is a connection. Its read half ends when the peer closes its
// side, whatever the state of the write half. Close may be repeated.
type DialedSocket interface {
	httpx.DuplexStream
	Close() error
}

var socketDial = capability[SocketDial]{missing: "SocketDial not initialized"}

func InitSocketDial(dial SocketDial) { socketDial.init(dial) }

func GetSocketDial() SocketDial { return socketDial.get() }

// NormalizeDialHost removes the brackets around an IPv6 address.
func NormalizeDialHost(host string) string {
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") && len(host) > 1 {
		return host[1 : len(host)-1]
	}
	return host
}

func ResetSocketDialForTesting() { socketDial.value = nil; socketDial.initialized = false }

var timingSafeEqual = capability[func([]byte, []byte) bool]{missing: "TimingSafeEqual not initialized — call initTimingSafeEqual() first"}

func InitTimingSafeEqual(compare func([]byte, []byte) bool) { timingSafeEqual.init(compare) }

func TimingSafeEqual(a, b []byte) bool {
	compare := timingSafeEqual.get()
	return len(a) == len(b) && compare(a, b)
}
