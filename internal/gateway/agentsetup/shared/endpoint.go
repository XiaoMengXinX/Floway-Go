package shared

import (
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

// InvalidAgentSetupEndpointError reports a URL that cannot be the address of the
// gateway.
type InvalidAgentSetupEndpointError struct {
	Message string
	Cause   error // may be nil
}

func (e *InvalidAgentSetupEndpointError) Error() string { return e.Message }

func (e *InvalidAgentSetupEndpointError) Unwrap() error { return e.Cause }

// NormalizeAgentSetupEndpoint returns the URL of a gateway in normal form without
// trailing slashes. Errors are of type [*InvalidAgentSetupEndpointError].
func NormalizeAgentSetupEndpoint(endpoint string) (string, error) {
	url, err := weburl.Parse(endpoint)
	if err != nil {
		return "", &InvalidAgentSetupEndpointError{"The endpoint must be an absolute URL", err}
	}
	if protocol := url.Protocol(); protocol != "http:" && protocol != "https:" {
		return "", &InvalidAgentSetupEndpointError{Message: "The endpoint must use HTTP or HTTPS"}
	}
	if url.Username() != "" || url.Password() != "" || url.Search() != "" || url.Hash() != "" {
		return "", &InvalidAgentSetupEndpointError{Message: "The endpoint must contain only an origin and path"}
	}
	return strings.TrimRight(url.String(), "/"), nil
}
