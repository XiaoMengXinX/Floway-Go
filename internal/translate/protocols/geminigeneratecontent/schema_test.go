package geminigeneratecontent_test

import (
	"io"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	gemini "github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/geminigeneratecontent"
)

func TestPropertyOrderingThroughTranslation(t *testing.T) {
	t.Parallel()
	schema, err := jsonx.Parse(`{
		"type":"OBJECT","nullable":true,
		"propertyOrdering":["z","12","missing","z"],
		"properties":{
			"q":{"type":"STRING"},
			"12":{"type":"INTEGER"},
			"5":{"type":"BOOLEAN"},
			"z":{"$ref":"#"},
			"2":{"type":"OBJECT","properties":{"b":{},"1":{}}}
		}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	declaration := jsonx.NewObject(jsonx.M("name", "f"), jsonx.M("parameters", schema))
	payload := jsonx.NewObject(
		jsonx.M("tools", jsonx.NewArray(jsonx.NewObject(jsonx.M("functionDeclarations", jsonx.NewArray(declaration))))),
		jsonx.M("generationConfig", jsonx.NewObject(jsonx.M("responseSchema", schema))),
	)
	reading, err := gemini.Source.Read(payload)
	if err != nil {
		t.Fatal(err)
	}
	request, err := gemini.Target.Write(reading.Request, nil, composition.Options{})
	if err != nil {
		t.Fatal(err)
	}
	// Enveloping a nullable tool rewrites its local reference through a copy.
	tool := ir.ValueAt(request.Payload, ir.Path{"tools", 0, "functionDeclarations", 0, "parametersJsonSchema", "properties", "arguments"})
	response := ir.ValueAt(request.Payload, ir.Path{"generationConfig", "responseJsonSchema"})
	for _, tc := range []struct {
		value jsonx.Value
		want  string
	}{
		{tool, `{"2":{"type":"object","properties":{"1":{},"b":{}}},"5":{"type":"boolean"},"12":{"type":"integer"},"z":{"$ref":"#/properties/arguments"},"q":{"type":"string"}}`},
		{response, `{"z":{"$ref":"#"},"12":{"type":"integer"},"2":{"type":"object","properties":{"1":{},"b":{}}},"5":{"type":"boolean"},"q":{"type":"string"}}`},
	} {
		properties := ir.ValueAt(tc.value, ir.Path{"anyOf", 0, "properties"})
		body, err := jsonx.NewReplayableBody(properties, nil)
		if err != nil {
			t.Fatal(err)
		}
		reader, err := body.Open(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != tc.want {
			t.Errorf("got %s, want %s", data, tc.want)
		}
	}
}
