package proxy

// Stage is the part of a dial in which it failed.
type Stage string

const (
	// StageConfig is an invalid configuration or target. Nothing has been sent
	// as a rule.
	StageConfig Stage = "config"
	// StageTCPConnect includes TLS for proxies that are reached over TLS, and
	// exceeding the deadline.
	StageTCPConnect Stage = "tcp-connect"
	// StageOuterTLS is the TLS handshake of Trojan and REALITY.
	StageOuterTLS Stage = "outer-tls"
	// StageProxyHandshake is a refusal or invalid answer of the proxy.
	StageProxyHandshake Stage = "proxy-handshake"
	// StageInnerTLS is TLS with the target.
	StageInnerTLS Stage = "inner-tls"
)

// DialError reports that no connection to the target could be established, so
// that the request cannot have reached it.
type DialError struct {
	Message string
	Stage   Stage
	Cause   error
}

func newDialError(stage Stage, message string, cause error) *DialError {
	return &DialError{Message: message, Stage: stage, Cause: cause}
}

func handshakeError(message string) *DialError {
	return newDialError(StageProxyHandshake, message, nil)
}

func (e *DialError) Error() string     { return e.Message }
func (e *DialError) Unwrap() error     { return e.Cause }
func (e *DialError) ErrorName() string { return "ProxyDialError" }

// TransportFailure implements [httpx.TransportFailure]. Another upstream would
// not help against a mistake in the configuration.
func (e *DialError) TransportFailure() bool { return e.Stage != StageConfig }
