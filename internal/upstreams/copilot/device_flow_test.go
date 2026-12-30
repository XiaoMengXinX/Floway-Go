package copilot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestDeviceFlowChallengeList(t *testing.T) {
	for _, tc := range []struct {
		status     int
		header     string
		wantStatus int
	}{
		{401, `Negotiate, Bearer realm="api"`, 401},
		{401, "Bearer, Basic", 401},
		{200, "Bearer, Basic", 400},
		{401, ", Bearer", 401},
		{401, `Bearer, error="invalid_token"`, 0},
		{401, `Bearer, Basic realm="api`, 0},
		{401, "Bearer, @", 0},
		{200, `Bearer, error="invalid_token"`, 0},
		{401, `Bearer realm="a,b", error="invalid_token", Basic realm="a\"b"`, 401},
		{401, `Bearer realm="api", error="invalid_token`, 0},
		{401, "Negotiate YWJjZA==, Bearer", 401},
		{401, "Bearer,", 401},
		{401, "Bearer , Basic", 401},
		{401, `Bearer , Basic realm="api"`, 401},
		{401, "Negotiate abc==, Basic,", 401},
		{401, `Bearer , error="x"`, 401},
		{401, `Bearer realm="a" Basic`, 401},
		{401, "Bearer abc=", 401},
		{401, "Bearer , ,", 401},
		{401, "Bearer @", 0},
	} {
		t.Run(fmt.Sprintf("%d %s", tc.status, tc.header), func(t *testing.T) {
			result, err := PollGitHubDeviceFlow(t.Context(), "github.com", "code", func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
				return &httpx.Response{
					Status: tc.status,
					Headers: httpx.NewHeaders([]httpx.HeaderLine{
						{Name: "content-type", Value: "application/json"},
						{Name: "www-authenticate", Value: tc.header},
					}),
					Body: io.NopCloser(strings.NewReader(`{"error":"slow_down"}`)),
				}, nil
			})
			if tc.wantStatus == 0 {
				if err != nil || result.Field("error") != "slow_down" {
					t.Fatalf("result %v, error %v, want slow_down", result, err)
				}
				return
			}
			e, ok := err.(*DeviceFlowError)
			if !ok || e.ErrorName() != "WWWAuthenticateChallengeError" || e.Status != tc.wantStatus || e.Error() != "server responded with a challenge in the WWW-Authenticate HTTP Header" {
				t.Fatalf("status %d: result %v, error %#v", tc.status, result, err)
			}
		})
	}
}

func TestDeviceFlowReadFailure(t *testing.T) {
	const parseError = `failed to parse "response" body as JSON`
	const statusError = `"response" is not a conform Token Endpoint response (unexpected HTTP status code)`
	for _, tc := range []struct {
		name   string
		status int
		want   string
	}{
		{"start", 200, parseError},
		{"poll", 200, parseError},
		{"poll", 400, statusError},
		{"poll", 503, statusError},
	} {
		t.Run(fmt.Sprintf("%s %d", tc.name, tc.status), func(t *testing.T) {
			fetch := func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
				return &httpx.Response{
					Status:  tc.status,
					Headers: httpx.NewHeaders([]httpx.HeaderLine{{Name: "content-type", Value: "application/json"}}),
					Body:    io.NopCloser(iotest.ErrReader(errors.New("stream stopped"))),
				}, nil
			}
			var err error
			if tc.name == "start" {
				_, err = StartGitHubDeviceFlow(t.Context(), "github.com", fetch)
			} else {
				_, err = PollGitHubDeviceFlow(t.Context(), "github.com", "code", fetch)
			}
			if testvec.ErrorName(err) != "OperationProcessingError" || err.Error() != tc.want {
				t.Fatalf("status %d: got %T %v, want %s", tc.status, err, err, tc.want)
			}
		})
	}
}

func TestDeviceFlowEmptyCode(t *testing.T) {
	for _, tc := range []struct{ host, name, message string }{
		{"invalid.example", "Error", "GitHub host must be github.com or a tenant hostname ending in .ghe.com"},
		{"github.com", "TypeError", `"deviceCode" must not be empty`},
	} {
		t.Run(tc.host, func(t *testing.T) {
			_, err := PollGitHubDeviceFlow(t.Context(), tc.host, "", func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
				t.Fatal("unexpected request")
				return nil, nil
			})
			if err == nil || testvec.ErrorName(err) != tc.name || err.Error() != tc.message {
				t.Fatalf("got %T %v, want %s %s", err, err, tc.name, tc.message)
			}
		})
	}
}
