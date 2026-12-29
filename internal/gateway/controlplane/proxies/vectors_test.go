package proxies_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/proxies"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	handlers := testvec.Handlers{
		"isIpV4": func(c *testvec.Case) { c.Check(proxies.IsIPv4(c.Arg(0).(string)), nil) },
		"isIpV6": func(c *testvec.Case) { c.Check(proxies.IsIPv6(c.Arg(0).(string)), nil) },
		"constants": func(c *testvec.Case) {
			obj := j.NewObject()
			for _, name := range []string{"ipify", "aws", "ident.me-v6"} {
				a := proxies.Anchors[name]
				obj.Set(name, j.NewObject(j.M("host", a.Host), j.M("port", j.Int(int64(a.Port))), j.M("path", a.Path)))
			}
			c.Check(obj, nil)
		},
		"wire": wire, "serialize": wire,
	}
	for _, file := range []string{"createProxy", "updateProxy", "deleteProxy", "listProxies", "listProxyOptions", "listAllBackoffs", "listProxyBackoffs", "resetProxyBackoffs", "testProxy", "writeFailures"} {
		handlers[file] = func(c *testvec.Case) {
			s := cptest.New(c)
			socket, _ := c.Raw.Object("socket")
			proxies.Register(s.Mux, proxies.Deps{Repo: s.Repo, UUID: s.UUID, SocketDial: &dial{s: s, fixture: socket}})
			s.Run(c)
		}
	}
	testvec.RunWith(t, testvec.Options{Markers: cptest.Markers}, handlers)
}

func wire(c *testvec.Case) {
	switch c.Field("symbol") {
	case "proxyRecordToJson":
		o := c.Arg(0).(*j.Object)
		p := &repo.Proxy{}
		p.ID, _ = o.String("id")
		p.Name, _ = o.String("name")
		p.URL, _ = o.String("url")
		p.CreatedAt, _ = o.String("createdAt")
		p.UpdatedAt, _ = o.String("updatedAt")
		if n, ok := o.Number("dialTimeoutSeconds"); ok {
			v := n.Float64()
			p.DialTimeoutSeconds = &v
		}
		c.Check(proxies.ProxyRecordToJSON(p), nil)
	case "backoffRowToJson":
		c.Check(proxies.BackoffRowToJSON(row(c.Arg(0)), meta(c.Arg(1))), nil)
	case "backoffRowsToJson":
		var rows []repo.ProxyBackoff
		var ups []*repo.UpstreamMeta
		for _, v := range c.Arg(0).(*j.Array).All() {
			rows = append(rows, row(v))
		}
		for _, v := range c.Arg(1).(*j.Array).All() {
			ups = append(ups, meta(v))
		}
		c.Check(proxies.BackoffRowsToJSON(rows, ups))
	default:
		c.Fatal(c.Field("symbol"))
	}
}

func row(v any) repo.ProxyBackoff {
	o := v.(*j.Object)
	var r repo.ProxyBackoff
	r.ProxyID, _ = o.String("proxyId")
	r.UpstreamID, _ = o.String("upstreamId")
	r.ExpiresAt, _ = o.Field("expiresAt").(j.Number).SafeInteger()
	r.FailCount, _ = o.Field("failCount").(j.Number).SafeInteger()
	if msg, ok := o.String("lastError"); ok {
		r.LastError = &msg
	}
	if n, ok := o.Number("lastErrorAt"); ok {
		x, _ := n.SafeInteger()
		r.LastErrorAt = &x
	}
	return r
}

func meta(v any) *repo.UpstreamMeta {
	o := v.(*j.Object)
	u := &repo.UpstreamMeta{}
	u.ID, _ = o.String("id")
	u.Name, _ = o.String("name")
	u.Kind, _ = o.String("kind")
	u.Hue = o.Field("hue").(j.Number).Float64()
	return u
}

type dial struct {
	s       *cptest.Scenario
	fixture *j.Object
	closed  chan struct{}
}

type socket struct {
	io.Reader
	s      *cptest.Scenario
	prefix string
	closed chan struct{}
}

func (d *dial) stream(key, prefix string) *socket {
	chunks, _ := d.fixture.Array(key)
	var readers []io.Reader
	for _, chunk := range chunks.All() {
		readers = append(readers, strings.NewReader(chunk.(string)))
	}
	return &socket{Reader: io.MultiReader(readers...), s: d.s, prefix: prefix, closed: d.closed}
}

func (d *dial) Connect(_ context.Context, host string, port int, _ bool) (platform.DialedSocket, error) {
	d.s.Trace("connect", host, port)
	if d.fixture == nil {
		return nil, errors.New("socket blocked in scenario")
	}
	if msg, ok := d.fixture.String("error"); ok {
		return nil, errors.New(msg)
	}
	d.closed = make(chan struct{}, 1)
	return d.stream("connect", ""), nil
}

func (d *dial) StartTLS(ctx context.Context, transport httpx.DuplexStream, opts httpx.TLSOptions) (httpx.DuplexStream, error) {
	if _, err := transport.Read(make([]byte, 1)); err != nil && err != io.EOF {
		// The CONNECT reader closes its socket after reporting the refusal.
		select {
		case <-d.closed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		d.s.BeforeCheck(func() { <-d.closed })
		d.s.Trace("startTls.transportFailed")
		return nil, err
	}
	d.s.Trace("startTls", j.NewObject(j.M("host", opts.Host)))
	if msg, ok := d.fixture.String("tlsError"); ok {
		d.s.BeforeCheck(func() { <-d.closed })
		return nil, errors.New(msg)
	}
	return d.stream("tls", "tls."), nil
}

func (s *socket) Write(p []byte) (int, error) {
	s.s.Trace(s.prefix+"write", string(p))
	return len(p), nil
}
func (s *socket) CancelRead(error) {}
func (s *socket) AbortWrite(error) { s.CloseWrite() }
func (s *socket) CloseWrite()      { s.s.Trace(s.prefix + "write.close") }
func (s *socket) Close() error {
	s.CloseWrite()
	select {
	case s.closed <- struct{}{}:
	default:
	}
	return nil
}
