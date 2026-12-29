package routetest

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

type fixtureError struct{ detail *j.Object }

func (e fixtureError) Error() string     { return text(e.detail, "message") }
func (e fixtureError) ErrorName() string { return text(e.detail, "name") }
func (e fixtureError) CauseValue() any {
	cause := obj(e.detail, "cause")
	if cause == nil {
		return j.Undefined
	}
	if v, ok := cause.Get("thrown"); ok {
		return v
	}
	return fixtureError{cause}
}

func HostErrorValue(render common.HostErrorRenderer, raw *j.Object) any {
	var host common.HostError
	if f := obj(raw, "failure"); f != nil {
		host.Failure = &gwruntime.AuthFailure{Status: number(f, "status"), Reason: text(f, "reason"), Message: text(f, "message")}
	} else if detail := obj(obj(raw, "error"), "$error"); detail != nil {
		host.Error = fixtureError{detail}
	} else {
		host.Error = raw.Field("error")
	}
	response := common.InboundHTTPResponseKey.Get(render(host))
	out := fields("inbound.http.response", fields("head", response.Head, "body", response.Body))
	return (&run{}).normalize(out)
}

func CheckErrorVector(c *testvec.Case, invoke func() any) {
	defer func() {
		if v := recover(); v != nil {
			if err, ok := v.(error); ok && c.WantError() != nil {
				c.CheckError(err)
				return
			}
			panic(v)
		}
	}()
	c.Check(testvec.AnyOrder(coretest.Value(invoke())), nil)
}
