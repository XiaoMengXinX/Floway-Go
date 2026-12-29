package repo

import "testing"

func TestReadLegacyResponsesGzip(t *testing.T) {
	// Inline payload compressed with libz, including the digest of the original bytes.
	const raw = `{"version":3,"storage":"inline","encoding":"gzip","sha256":"bba14f4571134546dfe6f1b65b81ba096d6f192ce09c92fbbd805906af5daeed","payload":"H4sIAAAAAAAAE6tWyixJzVWyqlbKTFGyUsotTo/Pz0lR0lEqqSxIBQmkFhcnpqcCBZLz80pS80qUrKJja2sBdU2TEzcAAAA="}`
	payload, err := parseStoredPayload(t.Context(), "msg_old", raw, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	item, ok := payload.Object("item")
	if !ok {
		t.Fatal("missing item")
	}
	if id, _ := item.String("id"); id != "msg_old" {
		t.Fatalf("got item id %q", id)
	}
}
