package server

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
)

func TestHTTPDisconnectCause(t *testing.T) {
	for _, tc := range []struct {
		name, request string
		want          httpx.StringReason
	}{
		{"GET", "GET / HTTP/1.1\r\nHost: test\r\n\r\n", "Error: aborted"},
		{"POST", "POST / HTTP/1.1\r\nHost: test\r\nContent-Length: 2\r\n\r\n{}", "Client connection prematurely closed."},
		{"truncated POST", "POST / HTTP/1.1\r\nHost: test\r\nContent-Length: 2\r\n\r\n{", "Error: aborted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, peer := net.Pipe()
			go func() {
				defer peer.Close()
				io.WriteString(peer, tc.request)
			}()
			var cause error
			s := NewHTTPServer(func(_ http.ResponseWriter, r *http.Request) error {
				io.Copy(io.Discard, r.Body)
				<-r.Context().Done()
				cause = context.Cause(r.Context())
				return nil
			}, "test")
			s.ServeConn(conn)
			if cause != tc.want {
				t.Fatalf("cause = %T %v, want StringReason %q", cause, cause, tc.want)
			}
		})
	}
}
