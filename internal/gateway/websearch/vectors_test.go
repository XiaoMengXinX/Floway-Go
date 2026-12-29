package websearch

import (
	"os"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	v "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func intField(o *j.Object, key string) int { n, _ := o.Number(key); return int(n.Float64()) }

func TestMain(m *testing.M) {
	// Vectors were recorded in UTC; zone-less Date.parse inputs depend on local time.
	time.Local = time.UTC
	os.Exit(m.Run())
}

func TestVectors(t *testing.T) {
	handlers := v.Handlers{
		"UnsupportedLocalWebSearchFeatureError": func(c *v.Case) { c.Check(nil, NewUnsupportedLocalWebSearchFeatureError(c.Arg(0).(string))) },
		"actionSearchQueries":                   func(c *v.Case) { c.Check(ActionSearchQueries(object(c.Arg(0))), nil) },
		"assertLocalWebSearchSupport":           func(c *v.Case) { c.Check(j.Undefined, AssertLocalWebSearchSupport(object(c.Arg(0)))) },
		"extractUrlHostname": func(c *v.Case) {
			s, ok := ExtractURLHostname(c.Arg(0).(string))
			if !ok {
				c.Check(j.Undefined, nil)
			} else {
				c.Check(s, nil)
			}
		},
		"findMatches": func(c *v.Case) {
			o := object(c.Arg(2))
			c.Check(FindMatches(c.Arg(0).(string), c.Arg(1).(string), intField(o, "maxMatches"), intField(o, "contextChars")), nil)
		},
		"formatMatches":               func(c *v.Case) { c.Check(FormatMatches(c.Arg(0).(string), c.Arg(1).(string), array(c.Arg(2))), nil) },
		"httpStatusToErrorCode":       func(c *v.Case) { c.Check(HTTPStatusToErrorCode(v.IntArg(c, 0)), nil) },
		"isSearchContextSize":         func(c *v.Case) { c.Check(IsSearchContextSize(c.Arg(0)), nil) },
		"isSearchResponseLength":      func(c *v.Case) { c.Check(IsSearchResponseLength(c.Arg(0)), nil) },
		"isUrlAllowed":                func(c *v.Case) { c.Check(IsURLAllowed(c.Arg(0).(string), object(c.Arg(1))), nil) },
		"maxResultsForContextSize":    func(c *v.Case) { size, _ := c.Arg(0).(string); c.Check(MaxResultsForContextSize(size), nil) },
		"maxResultsForResponseLength": func(c *v.Case) { c.Check(MaxResultsForResponseLength(c.Arg(0).(string)), nil) },
		"normalizeDomainEntry": func(c *v.Case) {
			s, ok := NormalizeDomainEntry(c.Arg(0).(string))
			if !ok {
				c.Check(nil, nil)
			} else {
				c.Check(s, nil)
			}
		},
		"normalizeDomainList":         func(c *v.Case) { c.Check(NormalizeDomainList(stringsOf(array(c.Arg(0)))), nil) },
		"parseWebSearchConfigDefault": func(c *v.Case) { c.Check(ParseWebSearchConfigDefault().Object(), nil) },
		"parseWebSearchConfigStrict":  func(c *v.Case) { cfg, err := ParseWebSearchConfigStrict(c.Arg(0)); c.Check(cfg.Object(), err) },
		"parseWebSearchOperations":    func(c *v.Case) { c.Check(parsedObject(ParseWebSearchOperations(object(c.Arg(0)))), nil) },
		"renderWebSearchCallOutput":   func(c *v.Case) { c.Check(RenderWebSearchCallOutput(object(c.Arg(0))), nil) },
		"resolveConfiguredWebSearchBackend": func(c *v.Case) {
			b := ResolveConfiguredWebSearchBackend(vectorConfig(object(c.Arg(0))), BackendOptions{})
			c.Check(backendObject(b), nil)
		},
		"resolveFetchPageMaxBytes":           func(c *v.Case) { c.Check(ResolveFetchPageMaxBytes(c.Arg(0))) },
		"resolveWebSearchDateFilter":         dateVector,
		"schemaErrorIr":                      func(c *v.Case) { c.Check(SchemaErrorIR(c.Arg(0).(string), c.Arg(1).(string), c.Arg(2).(string)), nil) },
		"toWebSearchTextBlocks":              func(c *v.Case) { c.Check(ToWebSearchTextBlocks(c.Arg(0)), nil) },
		"truncatePreservingCodePoints":       func(c *v.Case) { c.Check(TruncatePreservingCodePoints(c.Arg(0).(string), v.IntArg(c, 1)), nil) },
		"truncateUtf8":                       func(c *v.Case) { c.Check(TruncateUTF8(c.Arg(0).(string), c.Arg(1).(j.Number).Float64()), nil) },
		"unsupportedLocalWebSearchFeatureIr": func(c *v.Case) { c.Check(UnsupportedLocalWebSearchFeatureIR(object(c.Arg(0)), c.Arg(1).(string)), nil) },
		"operations":                         operationsVector,
		"testWebSearchConfigConnection":      httpVector,
		"createLocalWebSearchService":        serviceVector,
	}
	for _, name := range []string{"loadWebSearchConfig", "saveWebSearchConfig", "recordWebSearchUsage", "runWebSearchAndRecordUsage", "runWebImageSearchAndRecordUsage", "fetchPageAndRecordUsage"} {
		handlers[name] = repoVector
	}
	for _, name := range contracts.WebSearchBackendNames {
		for _, method := range []string{"search", "searchImages", "fetchPage"} {
			handlers[string(name)+"."+method] = httpVector
		}
	}
	v.RunWith(t, v.Options{Parallel: true, Markers: v.Markers{"$throw": func(d *v.Decoder, m *j.Object) (any, error) {
		value, err := d.Decode(m.Field("$throw"))
		return &pipeline.Thrown{Value: value}, err
	}}}, handlers)
}

func dateVector(c *v.Case) {
	filter, err := ResolveWebSearchDateFilter(object(c.Arg(0)))
	if filter == nil {
		c.Check(j.Undefined, err)
		return
	}
	if filter.Range != "" {
		c.Check(j.NewObject(j.M("kind", "relative"), j.M("range", filter.Range)), nil)
		return
	}
	o := j.NewObject(j.M("kind", "range"))
	if filter.AfterMS != nil {
		o.Set("afterMs", j.Int(*filter.AfterMS))
	}
	if filter.BeforeMS != nil {
		o.Set("beforeMs", j.Int(*filter.BeforeMS))
	}
	c.Check(o, nil)
}

func parsedObject(parsed ParsedOperations) *j.Object {
	out := j.NewObject(j.M("kind", parsed.Kind))
	if parsed.Kind == "malformed" {
		return out
	}
	ops := j.NewArray()
	for _, op := range parsed.Ops {
		item := j.NewObject(j.M("kind", op.Kind))
		if op.SubProperty != "" {
			item.Set("subProperty", op.SubProperty)
		}
		if op.Kind != "wrong-type" {
			item.Set("arrayIndex", j.Int(int64(op.ArrayIndex)))
		}
		switch op.Kind {
		case "wrong-type":
			item.Set("actualType", op.ActualType)
		case "search":
			item.Set("query", op.Query)
			if op.Domains != nil {
				item.Set("domains", stringArray(op.Domains))
			}
			if op.RecencyDays != nil {
				item.Set("recencyDays", j.Float(*op.RecencyDays))
			}
		case "open", "find":
			item.Set("url", op.URL)
			if op.Kind == "find" {
				item.Set("pattern", op.Pattern)
			}
		}
		if op.Error != "" {
			item.Set("error", op.Error)
			item.Set("errorKind", op.ErrorKind)
		}
		ops.Append(item)
	}
	out.Set("ops", ops)
	return out
}

func vectorConfig(o *j.Object) contracts.WebSearchConfig {
	return contracts.WebSearchConfig{Backend: stringField(o, "backend"), TavilyAPIKey: stringField(object(o.Field("tavily")), "apiKey"), MicrosoftWebIQAPIKey: stringField(object(o.Field("microsoftWebIq")), "apiKey"), JinaAPIKey: stringField(object(o.Field("jina")), "apiKey")}
}

func backendObject(b *ConfiguredBackend) *j.Object {
	o := j.NewObject(j.M("type", b.Type))
	setText(o, "backend", string(b.Backend))
	return o
}
