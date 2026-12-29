package testbody

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

// ChatDump projects the recorded response and its in-memory upstream body onto the chat fixtures.
func ChatDump(record contracts.DumpWriteRecord) *j.Object {
	meta := j.NewObject()
	for _, k := range []string{"status", "model", "inputTokens", "outputTokens", "ttftMs", "error", "targetApi"} {
		meta.Set(k, record.Meta.Field(k))
	}
	u, _ := record.Meta.Object("upstream")
	id, _ := u.Get("id")
	meta.Set("upstreamId", id)
	body := record.Response.Body
	out := j.NewObject(j.M("meta", meta), j.M("response", dumpBody(body.Type, body.Bytes, body.Events)))
	if up := record.Response.Upstream; up != nil {
		headers := j.NewArray()
		for _, h := range up.Headers {
			headers.Append(j.NewArray(h.Name, h.Value))
		}
		out.Set("upstream", j.NewObject(j.M("status", coretest.Value(up.Status)), j.M("headers", headers),
			j.M("body", dumpBody(up.Body.Type, up.Body.Body.Bytes, up.Body.Events))))
	}
	return out
}

func dumpBody(kind string, data []byte, events []contracts.DumpStreamEvent) *j.Object {
	out := j.NewObject(j.M("type", kind))
	switch kind {
	case "bytes":
		out.Set("body", data)
	case "stream":
		frames := j.NewArray()
		for _, e := range events {
			frame, _ := e.Object("frame")
			if frame.Field("type") == "done" {
				frames.Append("done")
			} else {
				frames.Append(frame.Field("event"))
			}
		}
		out.Set("frames", frames)
	}
	return out
}
