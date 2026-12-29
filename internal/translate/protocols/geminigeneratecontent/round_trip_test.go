package geminigeneratecontent

import (
	"encoding/hex"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestReplayPartValues(t *testing.T) {
	for _, tc := range []struct {
		part, digest                string
		candidates                  []jsonx.Value
		digestError, candidateError string
	}{
		{`1`, "2fe3dc1bdbc24b4e", nil, "", ""},
		{`{"text":1}`, "b652cf32c6c61069", []jsonx.Value{"1"}, "", ""},
		{`{"inlineData":{}}`, "af5b011acf7b64d8", []jsonx.Value{jsonx.Undefined}, "", ""},
		{`{"inlineData":{"mimeType":"a","data":"b"},"audioTranscription":null}`, "", nil, "text", "text"},
		{`{"inlineData":{"mimeType":"a","data":"b"},"audioTranscription":{}}`, "43afdbcd9f2ddb1f", []jsonx.Value{"b", jsonx.Undefined}, "", ""},
		{`{"audioTranscription":{"text":null}}`, "2fe3dc1bdbc24b4e", []jsonx.Value{nil}, "", ""},
		{`{"audioTranscription":{"text":false}}`, "2fe3dc1bdbc24b4e", []jsonx.Value{false}, "", ""},
		{`{"audioTranscription":{"text":[null]}}`, "2fe3dc1bdbc24b4e", []jsonx.Value{jsonx.NewArray(nil)}, "", ""},
		{`null`, "", nil, "thought", "thought"},
		{`{"functionCall":null}`, "", nil, "id", ""},
		{`{"inlineData":null}`, "", nil, "mimeType", "data"},
	} {
		t.Run(tc.part, func(t *testing.T) {
			t.Parallel()
			turn := jsonx.NewArray(parseObject(t, `{"role":"model","parts":[`+tc.part+`]}`))
			check := func(err error, field string) {
				t.Helper()
				if field == "" {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				if err == nil || testvec.ErrorName(err) != "TypeError" || err.Error() != "Cannot read properties of null (reading '"+field+"')" {
					t.Fatalf("reading %s: %v", field, err)
				}
			}
			digest, err := ComputeTurnDigest(turn)
			check(err, tc.digestError)
			if got := hex.EncodeToString(digest); got != tc.digest {
				t.Errorf("digest %s, want %s", got, tc.digest)
			}
			values, err := Source.Recognition().CollectCandidates(turn)
			check(err, tc.candidateError)
			if !jsonx.Equal(jsonx.NewArray(values...), jsonx.NewArray(tc.candidates...)) {
				t.Errorf("candidates %v, want %v", values, tc.candidates)
			}
		})
	}
}

func TestInspectNativeParts(t *testing.T) {
	const badParts = "nativeParts?.flatMap is not a function"
	for _, tc := range []struct{ turn, want string }{
		{`[null]`, "Cannot read properties of null (reading 'parts')"},
		{`[false,1,[],[null],"a","😀",{},{"parts":null}]`, ""},
		{`[{"parts":false}]`, badParts},
		{`[{"parts":{}}]`, badParts},
		{`[{"parts":"a"}]`, badParts},
	} {
		t.Run(tc.turn, func(t *testing.T) {
			t.Parallel()
			turn, err := jsonx.Parse(tc.turn)
			if err != nil {
				t.Fatal(err)
			}
			carriers, err := Source.Recognition().Inspect(turn)
			if len(carriers) != 0 {
				t.Fatalf("unexpected carriers %v", carriers)
			}
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || testvec.ErrorName(err) != "TypeError" || err.Error() != tc.want {
				t.Fatalf("got %v, want TypeError %s", err, tc.want)
			}
		})
	}
}
