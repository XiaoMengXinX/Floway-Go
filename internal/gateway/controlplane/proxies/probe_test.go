package proxies

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy"
)

type probeSocket struct {
	io.Reader
	io.Writer
}

func (*probeSocket) CloseWrite()      {}
func (*probeSocket) CancelRead(error) {}
func (*probeSocket) AbortWrite(error) {}
func (*probeSocket) Close() error     { return nil }

type probeDial struct{ failure error }

func (d probeDial) Connect(context.Context, string, int, bool) (platform.DialedSocket, error) {
	return &probeSocket{strings.NewReader("HTTP/1.1 200 Connection Established\r\n\r\n"), io.Discard}, nil
}
func (d probeDial) StartTLS(context.Context, httpx.DuplexStream, httpx.TLSOptions) (httpx.DuplexStream, error) {
	return &probeSocket{io.MultiReader(strings.NewReader("HTTP/1.1 200 OK\r\nContent-Length: 6\r\n\r\n"), iotest.ErrReader(d.failure)), io.Discard}, nil
}

func TestProbeBodyFailure(t *testing.T) {
	platform.InitFetch(nil, platform.FetchOptions{})
	for _, failure := range []error{&proxy.DialError{Stage: proxy.StageProxyHandshake, Message: "interrupted"}, io.ErrUnexpectedEOF} {
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/api/proxies/test", nil)
		err := (Deps{SocketDial: probeDial{failure}}).testProxy(w, r, j.NewObject(j.M("url", "http://198.51.100.30:8080")))
		if failure == io.ErrUnexpectedEOF {
			if !errors.Is(err, failure) {
				t.Fatal(err)
			}
		} else if err != nil || w.Code != 200 || w.Body.String() != "{\"ok\":false,\"error\":\"[proxy-handshake] interrupted\"}" {
			t.Fatalf("status %d body %q err %v", w.Code, w.Body, err)
		}
	}
}
