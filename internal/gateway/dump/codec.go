// Package dump captures gateway traffic and streams archived records to their owners.
package dump

import (
	"context"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func object(fields ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i < len(fields); i += 2 {
		o.Set(fields[i].(string), fields[i+1])
	}
	return o
}

func nullable[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

func statusValue(status *int) any {
	if status == nil {
		return nil
	}
	return jsonx.Int(int64(*status))
}

func headerValues(headers []contracts.DumpHeader) *jsonx.Array {
	a := jsonx.NewArray()
	for _, h := range headers {
		a.Append(jsonx.NewArray(h.Name, h.Value))
	}
	return a
}

func headerPairs(a *jsonx.Array) []contracts.DumpHeader {
	pairs := make([]contracts.DumpHeader, a.Len())
	for i, v := range a.All() {
		pair := v.(*jsonx.Array)
		pairs[i] = contracts.DumpHeader{Name: pair.At(0).(string), Value: pair.At(1).(string)}
	}
	return pairs
}

func eventValues(events []contracts.DumpStreamEvent) *jsonx.Array {
	a := jsonx.NewArray()
	for _, e := range events {
		a.Append(e)
	}
	return a
}

func parseJSON(text, label string, schema zodx.Schema) (any, error) {
	v, err := zodx.ParseJSON(text)
	if err == nil {
		v, err = zodx.Parse(context.Background(), schema, v)
	}
	if err != nil {
		return nil, fmt.Errorf("Invalid %s: %w", label, err)
	}
	return v, nil
}

func marshal(value any, schema zodx.Schema) (string, error) {
	v, err := zodx.Parse(context.Background(), schema, value)
	if err != nil {
		return "", err
	}
	data, err := jsonx.Encode(v)
	return string(data), err
}

func encodeJSON(value any, label string, schema zodx.Schema) (string, error) {
	text, err := marshal(value, schema)
	if err != nil {
		return "", fmt.Errorf("Invalid %s: %w", label, err)
	}
	return text, nil
}

func EncodePersistedDumpMetadata(meta contracts.DumpMetadata, label string) (string, error) {
	v := meta.ShallowCopy()
	v.Delete("upstream")
	return encodeJSON(v, label, contracts.PersistedDumpMetadataSchema)
}

func DecodePersistedDumpMetadata(text, label string) (contracts.DumpMetadata, error) {
	v, err := parseJSON(text, label, contracts.PersistedDumpMetadataSchema)
	if err != nil {
		return nil, err
	}
	return v.(*jsonx.Object), nil
}

func EncodeDumpHeaders(headers jsonx.Value, label string) (string, error) {
	return encodeJSON(headers, label, contracts.DumpHeadersSchema)
}

func DecodeDumpHeaders(text, label string) (*jsonx.Array, error) {
	v, err := parseJSON(text, label, contracts.DumpHeadersSchema)
	if err != nil {
		return nil, err
	}
	return v.(*jsonx.Array), nil
}

func EncodeDumpBodyDescriptor(descriptor jsonx.Value, label string) (string, error) {
	return encodeJSON(descriptor, label, contracts.DumpBodyDescriptorSchema)
}

func DecodeDumpBodyDescriptor(text, label string) (*jsonx.Object, error) {
	v, err := parseJSON(text, label, contracts.DumpBodyDescriptorSchema)
	if err != nil {
		return nil, err
	}
	return v.(*jsonx.Object), nil
}

func ValidateDumpStreamEvents(events jsonx.Value, label string) (*jsonx.Array, error) {
	v, err := zodx.Parse(context.Background(), contracts.DumpStreamEventsSchema, events)
	if err != nil {
		return nil, fmt.Errorf("Invalid %s: %w", label, err)
	}
	return v.(*jsonx.Array), nil
}

type brokerCodec struct{}

var DumpCodec platform.ChannelCodec[contracts.DumpMetadata] = brokerCodec{}

func (brokerCodec) Encode(meta contracts.DumpMetadata) (string, error) {
	return marshal(object("event", "appended", "data", meta), contracts.DumpBrokerFrameSchema)
}

func (brokerCodec) Decode(text string) (contracts.DumpMetadata, error) {
	v, err := parseJSON(text, "dump broker frame", contracts.DumpBrokerFrameSchema)
	if err != nil {
		return nil, err
	}
	return v.(*jsonx.Object).Field("data").(*jsonx.Object), nil
}
