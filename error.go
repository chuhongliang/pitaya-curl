package curl

import (
	"errors"
	"fmt"
)

// ErrorKind identifies the stage at which a request failed.
type ErrorKind string

const (
	ErrorConfig       ErrorKind = "config"
	ErrorEncode       ErrorKind = "encode"
	ErrorInterceptor  ErrorKind = "interceptor"
	ErrorTransport    ErrorKind = "transport"
	ErrorTimeout      ErrorKind = "timeout"
	ErrorCanceled     ErrorKind = "canceled"
	ErrorStatus       ErrorKind = "status"
	ErrorDecode       ErrorKind = "decode"
	ErrorBodyTooLarge ErrorKind = "body_too_large"
)

var (
	// ErrRequestBodyTooLarge indicates that a streamed request crossed its
	// configured maximum size.
	ErrRequestBodyTooLarge = errors.New("pitaya-curl: request body is too large")
	// ErrResponseBodyTooLarge indicates that a response crossed its configured
	// maximum size.
	ErrResponseBodyTooLarge = errors.New("pitaya-curl: response body is too large")
	// ErrBodyNotReplayable indicates that retry was requested for a one-shot
	// stream body.
	ErrBodyNotReplayable = errors.New("pitaya-curl: request body is not replayable")
	// ErrTooManyRedirects indicates that the redirect limit was exceeded.
	ErrTooManyRedirects = errors.New("pitaya-curl: too many redirects")
)

// Error is the uniform request failure returned by the package.
type Error struct {
	Kind       ErrorKind
	Method     string
	URL        string
	StatusCode int
	Response   *Response
	Retryable  bool
	Err        error
}

// Error implements error without including response bodies or secret query
// values.
func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	message := fmt.Sprintf("pitaya-curl: %s %s failed (%s)", e.Method, e.URL, e.Kind)
	if e.StatusCode != 0 {
		message += fmt.Sprintf(" with status %d", e.StatusCode)
	}
	if e.Err != nil {
		message += ": " + e.Err.Error()
	}
	return message
}

// Unwrap returns the underlying failure.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// AsError returns a pitaya-curl Error when err contains one.
func AsError(err error) (*Error, bool) {
	var requestErr *Error
	ok := errors.As(err, &requestErr)
	return requestErr, ok
}
