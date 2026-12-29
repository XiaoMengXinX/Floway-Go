package copilot

import (
	"context"
	"fmt"
	"io"

	"golang.org/x/text/encoding/unicode"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const (
	apiVersion           = "2026-06-01"
	githubAPIVersion     = "2025-04-01"
	githubRESTAPIVersion = "2022-11-28"
)

func GitHubHeaders(token string) []httpx.HeaderLine {
	return []httpx.HeaderLine{
		{Name: "authorization", Value: "token " + token},
		{Name: "accept", Value: "application/json"},
		{Name: "user-agent", Value: UserAgent},
		{Name: "x-github-api-version", Value: githubAPIVersion},
		{Name: "x-vscode-user-agent-library-version", Value: userAgentLibraryVersion},
	}
}

func GitHubUserHeaders(token string) []httpx.HeaderLine {
	return []httpx.HeaderLine{
		{Name: "accept", Value: "application/vnd.github+json"},
		{Name: "authorization", Value: "token " + token},
		{Name: "user-agent", Value: UserAgent},
		{Name: "x-github-api-version", Value: githubRESTAPIVersion},
		{Name: "x-vscode-user-agent-library-version", Value: userAgentLibraryVersion},
	}
}

func githubGet(ctx context.Context, host, path string, headers []httpx.HeaderLine, fetch httpx.Fetcher) (*httpx.Response, error) {
	origin, err := GitHubAPIOrigin(host)
	if err != nil {
		return nil, err
	}
	return fetch(ctx, origin+path, httpx.FetchInit{Method: "GET", Headers: headers})
}

func readBytes(r *httpx.Response) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	defer r.Body.Close()
	return io.ReadAll(r.Body)
}

func ReadResponseText(r *httpx.Response) (string, error) {
	b, err := readBytes(r)
	return responseText(b), err
}

func responseText(b []byte) string {
	decoded, _ := unicode.UTF8BOM.NewDecoder().Bytes(b)
	return string(decoded)
}

func success(r *httpx.Response) bool { return r.Status >= 200 && r.Status < 300 }
func FetchGitHubUser(ctx context.Context, host, token string, fetch httpx.Fetcher) (j.Value, error) {
	r, err := githubGet(ctx, host, "/user", GitHubUserHeaders(token), fetch)
	if err != nil {
		return nil, err
	}
	body, err := ReadResponseText(r)
	if err != nil {
		return nil, err
	}
	if !success(r) {
		return nil, fmt.Errorf("GitHub user lookup failed: %d %s", r.Status, body)
	}
	return zodx.ParseJSON(body)
}

func FetchUsage(ctx context.Context, host, token string, fetch httpx.Fetcher) (*httpx.Response, error) {
	return githubGet(ctx, host, "/copilot_internal/user", GitHubHeaders(token), fetch)
}
