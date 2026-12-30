package proxies

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

type Anchor struct {
	Host string
	Port int
	Path string
}

var Anchors = map[string]Anchor{
	"ipify":       {"api.ipify.org", 443, "/"},
	"aws":         {"checkip.amazonaws.com", 443, "/"},
	"ident.me-v6": {"6.ident.me", 443, "/"},
}

func IsIPv4(s string) bool { ip, err := netip.ParseAddr(s); return err == nil && ip.Is4() }
func IsIPv6(s string) bool {
	ip, err := netip.ParseAddr(s)
	return err == nil && ip.Is6() && ip.Zone() == ""
}

func (d Deps) testProxy(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	url, _ := body.String("url")
	config, err := shared.ParseURI(url)
	if err != nil {
		return gwruntime.WriteError(w, r, 400, proxyURIValidationError(err))
	}
	name, ok := body.String("anchor")
	if !ok {
		name = "ipify"
	}
	anchor := Anchors[name]
	target := proxy.RequestTarget{Target: proxy.Target{Host: anchor.Host, Port: anchor.Port}, TLS: true}
	opts := proxy.Options{SocketDial: d.SocketDial, ContentDecoders: platform.ContentDecoders()}
	if opts.SocketDial == nil {
		opts.SocketDial = platform.GetSocketDial()
	}
	if seconds := dialTimeout(body); seconds != nil {
		ms := int64(*seconds * 1000)
		opts.DialTimeoutMS = &ms
	}
	fail := func(message string) error {
		return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("ok", false), j.M("error", message)))
	}
	requestError := func(err error) error {
		var dial *proxy.DialError
		if errors.As(err, &dial) {
			return fail(fmt.Sprintf("[%s] %s", dial.Stage, dial.Message))
		}
		return err
	}
	resp, err := proxy.RunRequest(r.Context(), config, target, &httpx.Request{Method: "GET", Path: anchor.Path}, opts)
	if err != nil {
		return requestError(err)
	}
	if resp.Body != nil {
		defer resp.Body.Close()
	}
	if resp.Status < 200 || resp.Status >= 300 {
		return fail(fmt.Sprintf("IP check endpoint returned HTTP %d", resp.Status))
	}
	var ip string
	if resp.Body != nil {
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			return requestError(err)
		}
		ip = j.Trim(j.Slice(shared.DecodeUTF8Lossy(data), 0, 256))
	}
	if !IsIPv6(ip) {
		if !IsIPv4(ip) {
			return fail("IP check endpoint returned a non-IP response: " + j.Slice(ip, 0, 80))
		}
		if name == "ident.me-v6" {
			return fail("IPv6 check returned an IPv4 address (" + ip + "); proxy has no IPv6 connectivity")
		}
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("ok", true), j.M("egress_ip", ip)))
}
