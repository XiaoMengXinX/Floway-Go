package app_test

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/logcapture"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func capturePluginLogs(c *testvec.Case, step *jsonx.Object) func() {
	c.Helper()
	logs, output := jsonx.NewArray(), jsonx.NewArray()
	restore := logcapture.Start(func(level string, args []any) {
		row := jsonx.NewArray()
		if level == "info" || level == "debug" {
			row.Append("<" + level + ">")
		}
		for _, arg := range args {
			row.Append(pluginLogValue(arg))
		}
		if level == "warn" || level == "error" {
			logs.Append(row)
		} else {
			output.Append(row)
		}
	})
	return func() {
		c.Helper()
		restore()
		check := func(key string, got *jsonx.Array) {
			c.Helper()
			want, ok := step.Get(key)
			if !ok {
				want = jsonx.NewArray()
			}
			c.Diff(key, want, got)
		}
		check("logs", logs)
		check("output", output)
	}
}

func pluginLogValue(value any) any {
	switch v := value.(type) {
	case host.ConsoleMap:
		return &testvec.Map{Entries: v}
	case pipeline.Fields:
		obj := jsonx.NewObject()
		for _, f := range v {
			obj.Set(f.Name, pluginLogValue(f.Value))
		}
		return obj
	case *core.ModelsUnavailableError:
		return testvec.WithErrorFields(v, jsonx.M("httpResponse", pluginLogResponse(v.HTTPResponse)), jsonx.M("displayResponse", pluginLogResponse(v.DisplayResponse)))
	case error:
		e := testvec.ErrorOf(v)
		if thrown, ok := e.Cause.(*pipeline.Thrown); ok {
			e.Cause = jsonx.NewObject(jsonx.M("thrown", thrown.Value))
		}
		return e
	}
	return value
}

func pluginLogResponse(r *core.ModelsResponse) any {
	if r == nil {
		return nil
	}
	headers := jsonx.NewArray()
	for _, h := range r.Headers {
		headers.Append(jsonx.NewArray(h.Name, h.Reveal()))
	}
	return jsonx.NewObject(jsonx.M("status", r.Status), jsonx.M("headers", headers), jsonx.M("body", r.Body))
}
