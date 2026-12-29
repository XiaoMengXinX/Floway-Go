package shared

// URIError reports a proxy URI that cannot be used. It is a mistake in the
// configuration, not a transport failure.
type URIError struct {
	Message string
	Cause   error
}

func newURIError(message string, cause error) *URIError { return &URIError{message, cause} }

func (e *URIError) Error() string     { return e.Message }
func (e *URIError) Unwrap() error     { return e.Cause }
func (e *URIError) ErrorName() string { return "ProxyUriError" }
