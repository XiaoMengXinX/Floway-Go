package composition_test

import (
	"context"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

type resolvingSource struct {
	source
	read, events *jsonx.Object
}

func (*resolvingSource) UnspillLazyPayload(ctx context.Context, payload *jsonx.Object, store jsonx.BlobStore) (*jsonx.Object, error) {
	return parse(`{"turns":[{"role":"user","text":"resolved"}]}`), nil
}

func (s *resolvingSource) Read(payload *jsonx.Object) (*composition.SourceReading, error) {
	s.read = payload
	return s.source.Read(payload)
}

func (s *resolvingSource) WriteEvents(payload *jsonx.Object, records composition.Records, turns roundtrip.TurnWriter, options composition.Options) composition.Frames {
	s.events = payload
	return s.source.WriteEvents(payload, records, turns, options)
}

func TestSourcePayloadSharedWithEvents(t *testing.T) {
	s := &resolvingSource{}
	original := jsonx.NewObject()
	trip, err := composition.Compose(s, target{})(t.Context(), original, composition.Options{})
	if err != nil {
		t.Fatal(err)
	}
	trip.Events(nil)
	if s.read == original || s.events != s.read {
		t.Fatal("Read and WriteEvents must share the resolved request")
	}
}
