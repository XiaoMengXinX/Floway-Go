package shared

// InputError reports a request that is invalid or that the target protocol
// cannot express. A translation returns it to the client; every other error is
// a failure of the gateway.
type InputError struct {
	Message string
	Param   *string
	Code    *string
}

// NewInputError returns an InputError without param and code.
func NewInputError(message string) *InputError { return &InputError{Message: message} }

func (e *InputError) Error() string { return e.Message }

// ErrorName returns the name of the class in the reference.
func (e *InputError) ErrorName() string { return "TranslateInputException" }
