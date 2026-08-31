package curl

import (
	"log/slog"
	"net/http"
	"time"
)

// Sender sends one HTTP request. Interceptors wrap a Sender.
type Sender func(request *http.Request) (*http.Response, error)

// Interceptor wraps transport execution. Interceptors are installed once when
// a Client is created and must be safe for concurrent use.
type Interceptor func(next Sender) Sender

type senderRoundTripper struct {
	send Sender
}

func (transport senderRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport.send(request)
}

// LoggingInterceptor logs request metadata without bodies, query values, or
// headers. Passing nil uses slog.Default.
func LoggingInterceptor(logger *slog.Logger) Interceptor {
	if logger == nil {
		logger = slog.Default()
	}
	return func(next Sender) Sender {
		return func(request *http.Request) (*http.Response, error) {
			started := time.Now()
			response, err := next(request)
			attributes := []any{
				"method", request.Method,
				"url", safeURL(request.URL),
				"request_id", request.Header.Get("X-Request-ID"),
				"duration", time.Since(started),
			}
			if response != nil {
				attributes = append(attributes, "status", response.StatusCode)
			}
			if err != nil {
				attributes = append(attributes, "error", err)
				logger.ErrorContext(request.Context(), "HTTP request failed", attributes...)
			} else {
				logger.InfoContext(request.Context(), "HTTP request completed", attributes...)
			}
			return response, err
		}
	}
}
