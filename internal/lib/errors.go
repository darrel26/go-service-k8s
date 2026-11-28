package lib

// HTTPError is an error that carries the HTTP status code for its response.
// Wrap uses Code as the status and Message as the envelope message.
type HTTPError struct {
	Code    int
	Message string
}

// NewHTTPError returns an HTTPError with the given status code and message.
func NewHTTPError(code int, message string) *HTTPError {
	return &HTTPError{Code: code, Message: message}
}

func (e *HTTPError) Error() string {
	return e.Message
}
