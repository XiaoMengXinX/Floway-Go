package copilot

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestTokenReadFailure(t *testing.T) {
	calls := 0
	fetch := func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		calls++
		return &httpx.Response{Status: 200, Body: io.NopCloser(iotest.ErrReader(errors.New("broken")))}, nil
	}
	auth := Auth{GitHubHost: "github.com", GitHubToken: "x"}
	_, err := retryTokenFetch(t.Context(), auth, fetch, nil)
	if calls != 1 || err == nil || err.Error() != "Copilot token exchange returned invalid JSON" {
		t.Fatal(calls, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := retryTokenFetch(ctx, auth, fetch, nil); calls != 1 || !errors.Is(err, context.Canceled) {
		t.Fatal(calls, err)
	}
}

func TestSeatNull(t *testing.T) {
	if _, err := ProjectSeat(nil, time.Time{}); err == nil || err.Error() != "Cannot read properties of null (reading 'copilot_plan')" {
		t.Fatal(err)
	}
}

func TestModelFields(t *testing.T) {
	m := j.NewObject(j.M("id", "__proto__"))
	known, err := MergeKnownModels(nil, j.NewObject(j.M("data", j.NewArray(m))), 0)
	if err != nil || child(known, "models").Len() != 0 {
		t.Fatal(known, err)
	}
	m.Set("supported_endpoints", "/responses")
	if _, err := rawSupportsEndpoint(m, core.OpenAIResponses); err == nil {
		t.Fatal("accepted string endpoints")
	}
	m.Set("capabilities", j.NewObject(j.M("supports", j.NewObject(j.M("reasoning_effort", "high")))))
	if ok, err := supportsEffort(m, "high"); err != nil || !ok {
		t.Fatal("missing effort")
	}
}

type orderedFailureProcessor chan struct{}

func (p orderedFailureProcessor) CompressToWebP(_ context.Context, data []byte, _ *platform.ImageSize) ([]byte, error) {
	if data[0] == 1 {
		<-p
		return nil, errors.New("late")
	}
	return nil, errors.New("early")
}

func TestFirstImageFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := make(orderedFailureProcessor)
		defer close(p)
		parts := j.NewArray()
		for _, data := range []string{"AQ==", "Ag=="} {
			src := j.NewObject(j.M("type", "base64"), j.M("data", data))
			parts.Append(j.NewObject(j.M("type", "image"), j.M("source", src)))
		}
		body := j.NewObject(j.M("messages", j.NewArray(j.NewObject(j.M("content", parts)))))
		done := make(chan error, 1)
		go func() { _, err := CompressImages(t.Context(), body, "", core.AnthropicMessages, p, nil); done <- err }()
		synctest.Wait()
		select {
		case err := <-done:
			if err == nil || err.Error() != "early" {
				t.Fatal(err)
			}
		default:
			t.Fatal("waiting for blocked image")
		}
	})
}

func TestInvalidDeviceJWT(t *testing.T) {
	_, err := PollGitHubDeviceFlow(t.Context(), "github.com", "code", func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		return &httpx.Response{Status: 200, Headers: httpx.NewHeaders(nil), Body: io.NopCloser(strings.NewReader(`{"token_type":"bearer","access_token":"x","id_token":"abc"}`))}, nil
	})
	if err == nil || err.Error() != "Invalid JWT" {
		t.Fatal(err)
	}
}

func TestVariantCapabilityTypes(t *testing.T) {
	limits := j.NewObject()
	caps := j.NewObject(j.M("limits", limits), j.M("supports", j.NewObject(j.M("reasoning_effort", j.NewObject()))))
	high := j.NewObject(j.M("id", "z-high"), j.M("capabilities", caps))
	models := j.NewArray(j.NewObject(j.M("id", "z")), high)
	for _, tc := range []struct{ prompt, output j.Value }{{"100000", j.Int(0)}, {j.NewArray(j.Int(100000)), j.Int(0)}, {j.Int(999999), true}} {
		limits.Set("max_prompt_tokens", tc.prompt)
		limits.Set("max_output_tokens", tc.output)
		if got, err := ResolveRawModel(models, "z", SelectionHints{Context1M: true}); err != nil || got != high {
			t.Fatal(got, err)
		}
	}
	if _, err := ResolveRawModel(models, "z", SelectionHints{ReasoningEffort: "high"}); err == nil || err.Error() != "model.capabilities?.supports?.reasoning_effort?.includes is not a function" {
		t.Fatal(err)
	}
	if got, _, err := ResponsesHeaders(j.NewArray(j.NewObject(j.M("role", false)))).Get("x-initiator"); err != nil || got != "user" {
		t.Fatal(got, err)
	}
}
func TestInvalidDeviceIDToken(t *testing.T) {
	for token, want := range map[string]string{
		"W10.e30.x":                  "JWT Header must be a top level object",
		"e30.e30.x":                  `unexpected JWT "alg" header parameter`,
		"eyJhbGciOjF9.e30.x":         `unexpected JWT "alg" header parameter`,
		"eyJhbGciOiJSUzI1NiJ9.e30.x": "unexpected id_token",
		"a.b.c":                      "failed to parse JWT Header body as base64url encoded JSON",
		"a.b.c.d.e":                  "JWE decryption is not configured",
	} {
		_, err := PollGitHubDeviceFlow(t.Context(), "github.com", "code", func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
			return &httpx.Response{Status: 200, Headers: httpx.NewHeaders(nil), Body: io.NopCloser(strings.NewReader(`{"access_token":"x","token_type":"bearer","id_token":"` + token + `"}`))}, nil
		})
		name := "OperationProcessingError"
		if token == "a.b.c.d.e" {
			name = "UnsupportedOperationError"
		}
		if e, ok := err.(*DeviceFlowError); !ok || e.ErrorName() != name || e.Error() != want {
			t.Fatal(token, err)
		}
	}
}

func TestNonStringOwner(t *testing.T) {
	raw := j.NewObject(j.M("id", "z"), j.M("owned_by", j.Int(123)), j.M("supported_endpoints", j.NewArray("/responses")))
	if _, err := finalizeModels(j.NewArray(raw), nil); err == nil || err.Error() != "mergedModel.owned_by?.toLowerCase is not a function" {
		t.Fatal(err)
	}
}
