package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const maxFailureBodyChars = 12288

// SetBearerToken normalizes the header before catalog redaction sees it.
func SetBearerToken(headers *httpx.Headers, key string) error {
	value := strings.Trim("Bearer "+key, " \t\r\n")
	if err := httpx.ValidateRequestHeaders([]httpx.HeaderLine{{Name: "authorization", Value: value}}); err != nil {
		// The fetcher cannot redact errors raised before dispatch.
		if strings.Contains(err.Error(), value) {
			return jsonx.TypeErrorf("Headers.set: invalid authorization header value.")
		}
		return err
	}
	headers.Set("authorization", value)
	return nil
}

// ModelsResponse is an unsuccessful response to a request for models.
type ModelsResponse struct {
	Status  int
	Headers pipeline.Headers
	Body    string
}

// ModelsUnavailableError reports that the models of an upstream cannot be
// listed. HTTPResponse is the response as received and DisplayResponse a
// readable form of it; both are nil if something else went wrong.
type ModelsUnavailableError struct {
	HTTPResponse    *ModelsResponse
	DisplayResponse *ModelsResponse
	Cause           error
}

// NewModelsUnavailableError returns an error that derives DisplayResponse from
// response unless given an explicit display response. All may be nil.
func NewModelsUnavailableError(response *ModelsResponse, cause error, display ...*ModelsResponse) *ModelsUnavailableError {
	e := &ModelsUnavailableError{HTTPResponse: response, Cause: cause}
	if len(display) != 0 && display[0] != nil {
		e.DisplayResponse = display[0]
	} else if response != nil {
		e.DisplayResponse = &ModelsResponse{
			Status:  response.Status,
			Headers: headersFromLines(httpx.NewHeaders(wireLines(response.Headers)).Lines()),
			Body:    displayFailureBody(response.Body),
		}
	}
	return e
}

func (e *ModelsUnavailableError) Error() string     { return "Upstream model listing failed" }
func (e *ModelsUnavailableError) Unwrap() error     { return e.Cause }
func (e *ModelsUnavailableError) ErrorName() string { return "UpstreamModelsUnavailableError" }

func displayFailureBody(body string) string {
	if value, err := zodx.ParseJSON(body); err == nil {
		var indented bytes.Buffer
		if json.Indent(&indented, []byte(common.JSONText(value)), "", "  ") == nil {
			body = indented.String()
		}
	}
	if head, rest := jsonx.CutUTF16(body, maxFailureBodyChars); rest != "" {
		return head + "…"
	}
	return body
}

// FetchUpstreamModels performs a request for the models of an upstream and
// parses the JSON it returns. parse returns ok=false for JSON of the wrong shape.
// Failures of the upstream are [*ModelsUnavailableError] values.
func FetchUpstreamModels[T any](fetch func() (*httpx.Response, error), parse func(jsonx.Value) (models T, ok bool, err error)) (T, error) {
	var none T
	response, err := fetch()
	if err != nil {
		return none, NewModelsUnavailableError(nil, err)
	}
	var data []byte
	if response.Body != nil {
		data, err = io.ReadAll(response.Body)
		response.Body.Close()
	}
	if response.Status < 200 || response.Status > 299 {
		if err != nil {
			return none, err
		}
		return none, NewModelsUnavailableError(&ModelsResponse{
			Status: response.Status, Headers: headersFromLines(response.Headers.Lines()), Body: decodeText(data),
		}, nil)
	}
	if err != nil {
		return none, NewModelsUnavailableError(nil, err)
	}
	value, err := zodx.ParseJSON(decodeText(data))
	if err != nil {
		return none, NewModelsUnavailableError(nil, err)
	}
	models, ok, err := parse(value)
	if err != nil {
		return none, err
	}
	if !ok {
		return none, NewModelsUnavailableError(nil, errors.New("Invalid /models response shape"))
	}
	return models, nil
}
