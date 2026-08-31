# pitaya-curl

`pitaya-curl` is a small Axios-inspired HTTP client for Go backend services. It
uses only the standard library, keeps client instances immutable, buffers and
closes responses, and returns one inspectable error type for every request
failure.

Requires Go 1.23 or newer.

## Install

```bash
go get github.com/chuhongliang/pitaya-curl
```

## Quick start

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"time"

	curl "github.com/chuhongliang/pitaya-curl"
)

type user struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func main() {
	client, err := curl.New(curl.Config{
		BaseURL: "https://api.example.com/v1",
		Timeout: 5 * time.Second,
		Headers: http.Header{"Accept": []string{"application/json"}},
	})
	if err != nil {
		log.Fatal(err)
	}

	var users []user
	response, err := client.Get(
		context.Background(),
		"users",
		curl.Query(url.Values{"page": []string{"1"}}),
		curl.BearerAuth("token"),
		curl.DecodeJSON(&users),
	)
	if err != nil {
		var requestErr *curl.Error
		if errors.As(err, &requestErr) {
			fmt.Printf("kind=%s status=%d retryable=%v\n", requestErr.Kind, requestErr.StatusCode, requestErr.Retryable)
		}
		log.Fatal(err)
	}
	fmt.Printf("request=%s status=%d users=%d\n", response.RequestID, response.StatusCode, len(users))
}
```

The complete compilable example is in [`examples/basic`](examples/basic).

## Client configuration

`Config` supplies instance defaults. `New` copies maps and slices, and it
shallow-clones an injected `http.Client` before installing transport and
redirect behavior. `Clone` creates another independent client. Both clients are
safe for concurrent use as long as custom transports and interceptors are safe.

| Setting | Zero-value behavior |
| --- | --- |
| `BaseURL` | Requests must use an absolute HTTP(S) URL |
| `Timeout` | 15 seconds for the whole operation, including retry waits |
| `Headers` | No default headers |
| `MaxRequestBody` | 10 MiB |
| `MaxResponseBody` | 10 MiB |
| `MaxErrorBody` | 64 KiB |
| `MaxRedirects` | 10 redirect hops |
| `AllowAbsoluteURLs` | Absolute request URLs cannot replace a configured base URL |
| `ValidateStatus` | HTTP 2xx is accepted |
| `Retry` | One attempt; no retry |
| `HTTPClient` | A fresh standard-library client |

Options such as `WithBaseURL`, `WithHeader`, `WithRetry`, `WithTransport`,
`WithValidateStatus`, and `WithBodyLimits` can be applied to `New` or `Clone`.
Options are evaluated in order.

Base URL joining treats a relative target as a child of the configured base
path. For example, base `https://example.com/api` plus `users` becomes
`https://example.com/api/users`; `/users` intentionally replaces the base
path. Base URLs cannot contain credentials, queries, or fragments.

## Requests

Use `Do` for any method or the `Get`, `Head`, `Post`, `Put`, `Patch`, and
`Delete` helpers. Request options never modify the client:

| Concern | Request options |
| --- | --- |
| Query | `QueryParam`, `Query` |
| Headers | `Header`, `Headers` |
| Authentication | `BearerAuth`, `BasicAuth` |
| Bodies | `JSONBody`, `FormBody`, `BytesBody`, `RawBody`, `StreamBody`, `ReplayableStreamBody` |
| Per-request policy | `RequestTimeout`, `RequestValidateStatus`, `RequestRetry`, `RequestID` |
| JSON response | `DecodeJSON`, `StrictJSON` |

Static byte, JSON, and form bodies are copied and replayable. `StreamBody` is a
one-shot body; if a retry or a 307/308 redirect needs it again, the request
fails with `ErrBodyNotReplayable`. Use `ReplayableStreamBody` when its factory
can create a fresh stream for every attempt. The client always closes streams
returned by a factory.

```go
response, err := client.Post(
	ctx,
	"jobs",
	curl.JSONBody(map[string]any{"kind": "daily"}),
	curl.Header("Idempotency-Key", idempotencyKey),
)
```

All request and response limits are enforced while streaming. Known oversized
static bodies are rejected before the transport runs. `Response` contains a
cloned header map, buffered body, request ID, whole-operation duration, and the
number of attempts. Its underlying network body is already closed.

## Errors

Every failure from `Do` is a `*curl.Error`. Use `errors.As`, `curl.AsError`, and
`errors.Is` instead of matching error strings.

```go
response, err := client.Get(ctx, "users/42")
if err != nil {
	requestErr, ok := curl.AsError(err)
	if ok && requestErr.Kind == curl.ErrorStatus {
		// response and requestErr.Response point to the same buffered response.
		log.Printf("unexpected status %d: %s", requestErr.StatusCode, response.Text())
	}
}
```

The error kinds are `config`, `encode`, `interceptor`, `transport`, `timeout`,
`canceled`, `status`, `decode`, and `body_too_large`. Status, decode, and
response-size failures return both a response and an error. Error strings never
include response bodies and redact every query value.

Sentinel errors include:

- `ErrRequestBodyTooLarge`
- `ErrResponseBodyTooLarge`
- `ErrBodyNotReplayable`
- `ErrTooManyRedirects`

## Retries

Retries are opt-in. `MaxAttempts` includes the initial attempt. The default
method allowlist is `GET`, `HEAD`, `OPTIONS`, `PUT`, and `DELETE`; the default
statuses are 408, 425, 429, 500, 502, 503, and 504. Transport failures are also
eligible. This keeps non-idempotent methods from being retried accidentally.

```go
retry := curl.RetryConfig{
	MaxAttempts:       3,
	InitialDelay:      100 * time.Millisecond,
	MaxDelay:          2 * time.Second,
	Multiplier:        2,
	Jitter:            0.2,
	RespectRetryAfter: true,
}
client, err := curl.New(curl.Config{BaseURL: endpoint, Retry: retry})
```

To retry a `POST`, explicitly include it in `Methods` and use a replayable body.
`ShouldRetry` can replace the default status/transport decision, but the method
allowlist still applies. Retry delays honor cancellation and the request's
whole-operation timeout. `Retry-After` is capped by `MaxDelay`.

## Interceptors and logging

An interceptor wraps the transport for each attempt and redirect. Interceptors
are called in declaration order on the way in and reverse order on the way out.

```go
client, err := curl.New(
	curl.Config{BaseURL: endpoint},
	curl.WithInterceptor(curl.LoggingInterceptor(logger)),
)
```

`LoggingInterceptor` logs method, URL, request ID, duration, status, and error.
It does not log request/response bodies or headers, and URL query values are
replaced with `REDACTED`.

## Redirect and credential safety

- Only HTTP and HTTPS URLs are accepted.
- An absolute request URL cannot override `BaseURL` unless
  `AllowAbsoluteURLs` or `WithAbsoluteURLs(true)` explicitly enables it.
- URL credentials and fragments are rejected.
- Cross-origin redirects remove `Authorization`, `Proxy-Authorization`,
  `Cookie`, `Set-Cookie`, `X-API-Key`, and names supplied through
  `SensitiveHeaders` or `WithSensitiveHeaders`.
- Caller-provided `http.Client.CheckRedirect` is preserved and runs after the
  package safety checks.

## Verification

```bash
gofmt -w .
go test -race -count=1 ./...
go vet ./...
go build ./...
```

## License

MIT. See [LICENSE](LICENSE).
