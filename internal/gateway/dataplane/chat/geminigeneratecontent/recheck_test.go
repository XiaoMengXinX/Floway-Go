package geminigeneratecontent

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	cc "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	translation "github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func TestParallelFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		failure := errors.New("read blob")
		first := translation.NewInputError("first")
		second := translation.NewInputError("second")
		for _, tc := range []struct{ a, b, want error }{{first, failure, failure}, {first, second, first}, {failure, nil, failure}} {
			release := make(chan struct{})
			_, err := parallel(t.Context(), 2, func(_ context.Context, i int) (int, error) {
				if i == 0 {
					<-release
					return 0, tc.a
				}
				close(release)
				return 0, tc.b
			})
			if err != tc.want {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		}
		release := make(chan struct{})
		defer close(release)
		_, err := parallel(t.Context(), 2, func(_ context.Context, i int) (int, error) {
			if i == 0 {
				<-release
				return 0, nil
			}
			return 0, failure
		})
		if err != failure {
			t.Fatal(err)
		}
	})
}
func TestMalformedGeminiInputs(t *testing.T) {
	checkError := func(err error, want string) {
		t.Helper()
		if err == nil || err.Error() != want {
			t.Fatalf("got %v, want %s", err, want)
		}
	}
	_, err := unwrapAffinity(fields("contents", "x"), nil)
	checkError(err, "(payload.contents ?? []).entries is not a function or its return value is not iterable")
	_, err = unwrapAffinity(fields("contents", j.NewArray(fields("role", "model", "parts", "x"))), nil)
	checkError(err, "(content.parts ?? []).entries is not a function or its return value is not iterable")
	_, err = applyRoles(fields("contents", j.NewArray(nil)), fields("instructionRole", "user"))
	checkError(err, "Cannot read properties of null (reading 'role')")
	_, err = coalesce(fields("candidates", j.NewArray(fields("content", content("model", j.NewArray(fields("text", "a"), nil))))))
	checkError(err, "Cannot read properties of null (reading 'text')")
	_, fixture := newFixture(t, fields("settings", fields()))
	_, err = cc.TranslationOptions(fixture.services(), op, op, fields())
	checkError(err, "Cannot read properties of undefined (reading 'max_output_tokens')")
	sum, err := sumUsage(fields("promptTokensDetails", j.NewArray("ab")), fields())
	check(t, err)
	if quoted(sum) != `{"promptTokensDetails":[{"0":"a","1":"b"}]}` {
		t.Fatal(quoted(sum))
	}
}
func TestCandidateAndGroundingMergeOrder(t *testing.T) {
	a := fields("x", j.Int(1), "logprobsResult", fields("chosenCandidates", j.NewArray()))
	b := fields("y", j.Int(2))
	check(t, mergeCandidateExtras(a, b, b))
	if quoted(b) != `{"x":1,"y":2,"logprobsResult":{"chosenCandidates":[]}}` {
		t.Fatal(quoted(b))
	}
	old := fields("groundingChunks", j.NewArray(fields("web", fields("uri", "w"), "image", fields("imageUri", "i", "sourceUri", "src"))))
	got := mergeGrounding(old, fields("groundingChunks", j.NewArray(webChunk("w", "W"), fields("image", fields("imageUri", "i", "title", "I")))))
	if quoted(got) != `{"groundingChunks":[{"image":{"imageUri":"i","sourceUri":"src","title":"I"}}]}` {
		t.Fatal(quoted(got))
	}
}

func TestGroundingChunkValues(t *testing.T) {
	web := func(args ...any) object { return fields("web", fields(append([]any{"uri", "w"}, args...)...)) }
	metadata := func(chunks ...any) object { return fields("groundingChunks", j.NewArray(chunks...)) }
	original := web("extra", j.Int(1), "title", nil)
	for _, tc := range []struct{ old, in, want object }{
		{metadata(web("title", nil)), metadata(web()), metadata(web())},
		{metadata(), metadata(j.Int(7)), metadata(j.Int(7))},
		{metadata(original), metadata(web("title", nil)), metadata(original)},
	} {
		if got := mergeGrounding(tc.old, tc.in); !j.Equal(got, tc.want) {
			t.Errorf("got %s want %s", quoted(got), quoted(tc.want))
		}
	}
}
