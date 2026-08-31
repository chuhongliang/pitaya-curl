package curl

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const defaultUserAgent = "pitaya-curl/0.1"

// RequestOption changes one request without mutating its Client.
type RequestOption func(*requestSettings) error

// BodyFactory creates a fresh stream for each request attempt or 307/308
// redirect. The returned body is always closed by the HTTP client.
type BodyFactory func() (io.ReadCloser, error)

type requestSettings struct {
	headers               http.Header
	query                 url.Values
	body                  *bodySpec
	timeout               *time.Duration
	validateStatus        ValidateStatusFunc
	retry                 *RetryConfig
	decodeTarget          any
	disallowUnknownFields bool
	requestID             string
}

type bodySpec struct {
	contentType string
	length      int64
	replayable  bool
	open        BodyFactory
}

type requestOptionError struct {
	kind ErrorKind
	err  error
}

func (optionErr *requestOptionError) Error() string { return optionErr.err.Error() }
func (optionErr *requestOptionError) Unwrap() error { return optionErr.err }

// QueryParam appends one URL query value.
func QueryParam(name, value string) RequestOption {
	return func(settings *requestSettings) error {
		if strings.TrimSpace(name) == "" {
			return errors.New("pitaya-curl: query parameter name is required")
		}
		settings.query.Add(name, value)
		return nil
	}
}

// Query merges query values, preserving multiple values for each key.
func Query(values url.Values) RequestOption {
	return func(settings *requestSettings) error {
		for name, entries := range values {
			if strings.TrimSpace(name) == "" {
				return errors.New("pitaya-curl: query parameter name is required")
			}
			for _, value := range entries {
				settings.query.Add(name, value)
			}
		}
		return nil
	}
}

// Header sets one request header.
func Header(name, value string) RequestOption {
	return func(settings *requestSettings) error {
		if !validHeaderName(name) {
			return errors.New("pitaya-curl: invalid header name")
		}
		if !validHeaderValue(value) {
			return errors.New("pitaya-curl: invalid header value")
		}
		settings.headers.Set(name, value)
		return nil
	}
}

// Headers merges request headers.
func Headers(headers http.Header) RequestOption {
	return func(settings *requestSettings) error {
		for name, values := range headers {
			if !validHeaderName(name) {
				return errors.New("pitaya-curl: invalid header name")
			}
			for _, value := range values {
				if !validHeaderValue(value) {
					return errors.New("pitaya-curl: invalid header value")
				}
			}
		}
		mergeHeaders(settings.headers, headers)
		return nil
	}
}

// JSONBody JSON-encodes value once and makes the body replayable.
func JSONBody(value any) RequestOption {
	return func(settings *requestSettings) error {
		data, err := json.Marshal(value)
		if err != nil {
			return &requestOptionError{kind: ErrorEncode, err: err}
		}
		settings.body = staticBody(data, "application/json")
		return nil
	}
}

// FormBody URL-encodes form values and makes the body replayable.
func FormBody(values url.Values) RequestOption {
	return func(settings *requestSettings) error {
		settings.body = staticBody([]byte(values.Encode()), "application/x-www-form-urlencoded")
		return nil
	}
}

// BytesBody sets a replayable application/octet-stream body.
func BytesBody(data []byte) RequestOption {
	return RawBody(data, "application/octet-stream")
}

// RawBody sets a replayable byte body with an explicit media type.
func RawBody(data []byte, contentType string) RequestOption {
	return func(settings *requestSettings) error {
		settings.body = staticBody(data, strings.TrimSpace(contentType))
		return nil
	}
}

// StreamBody sets a one-shot stream. If a retry or 307/308 redirect needs to
// replay it, the operation fails with ErrBodyNotReplayable.
func StreamBody(reader io.Reader, contentType string) RequestOption {
	return func(settings *requestSettings) error {
		if reader == nil {
			return errors.New("pitaya-curl: stream body cannot be nil")
		}
		var mutex sync.Mutex
		used := false
		settings.body = &bodySpec{
			contentType: strings.TrimSpace(contentType),
			length:      -1,
			open: func() (io.ReadCloser, error) {
				mutex.Lock()
				defer mutex.Unlock()
				if used {
					return nil, ErrBodyNotReplayable
				}
				used = true
				if closer, ok := reader.(io.ReadCloser); ok {
					return closer, nil
				}
				return io.NopCloser(reader), nil
			},
		}
		return nil
	}
}

// ReplayableStreamBody sets a stream factory suitable for redirects and
// retries. The factory must return a new body each time.
func ReplayableStreamBody(factory BodyFactory, contentType string) RequestOption {
	return func(settings *requestSettings) error {
		if factory == nil {
			return errors.New("pitaya-curl: stream body factory cannot be nil")
		}
		settings.body = &bodySpec{
			contentType: strings.TrimSpace(contentType),
			length:      -1,
			replayable:  true,
			open:        factory,
		}
		return nil
	}
}

// BearerAuth sets the Authorization header with a bearer token.
func BearerAuth(token string) RequestOption {
	return func(settings *requestSettings) error {
		if token = strings.TrimSpace(token); token == "" || containsNewline(token) {
			return errors.New("pitaya-curl: bearer token is invalid")
		}
		settings.headers.Set("Authorization", "Bearer "+token)
		return nil
	}
}

// BasicAuth sets an HTTP Basic Authorization header.
func BasicAuth(username, password string) RequestOption {
	return func(settings *requestSettings) error {
		if strings.Contains(username, ":") || containsNewline(username) || containsNewline(password) {
			return errors.New("pitaya-curl: basic auth credentials are invalid")
		}
		credentials := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
		settings.headers.Set("Authorization", "Basic "+credentials)
		return nil
	}
}

// RequestTimeout overrides the client timeout. Zero disables the client
// timeout while still honoring a caller-provided context deadline.
func RequestTimeout(timeout time.Duration) RequestOption {
	return func(settings *requestSettings) error {
		if timeout < 0 {
			return errors.New("pitaya-curl: request timeout cannot be negative")
		}
		settings.timeout = &timeout
		return nil
	}
}

// RequestValidateStatus overrides status validation.
func RequestValidateStatus(validate ValidateStatusFunc) RequestOption {
	return func(settings *requestSettings) error {
		if validate == nil {
			return errors.New("pitaya-curl: status validator cannot be nil")
		}
		settings.validateStatus = validate
		return nil
	}
}

// RequestRetry overrides the client retry policy.
func RequestRetry(retry RetryConfig) RequestOption {
	return func(settings *requestSettings) error {
		normalized, err := normalizeRetryConfig(retry)
		if err != nil {
			return err
		}
		settings.retry = &normalized
		return nil
	}
}

// DecodeJSON decodes a successful response after buffering it.
func DecodeJSON(target any) RequestOption {
	return decodeJSONOption(target, false)
}

// StrictJSON decodes a successful response and rejects unknown object fields.
func StrictJSON(target any) RequestOption {
	return decodeJSONOption(target, true)
}

func decodeJSONOption(target any, strict bool) RequestOption {
	return func(settings *requestSettings) error {
		if target == nil {
			return errors.New("pitaya-curl: JSON response target cannot be nil")
		}
		settings.decodeTarget = target
		settings.disallowUnknownFields = strict
		return nil
	}
}

// RequestID sets X-Request-ID. By default, the client creates a random ID.
func RequestID(value string) RequestOption {
	return func(settings *requestSettings) error {
		value = strings.TrimSpace(value)
		if value == "" || containsNewline(value) {
			return errors.New("pitaya-curl: request ID is invalid")
		}
		settings.requestID = value
		return nil
	}
}

func staticBody(value []byte, contentType string) *bodySpec {
	data := append([]byte(nil), value...)
	return &bodySpec{
		contentType: contentType,
		length:      int64(len(data)),
		replayable:  true,
		open: func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(data)), nil
		},
	}
}

// Do executes an HTTP request.
func (client *Client) Do(ctx context.Context, method, target string, options ...RequestOption) (*Response, error) {
	started := time.Now()
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		method = http.MethodGet
	}
	settings := requestSettings{
		headers: make(http.Header),
		query:   make(url.Values),
	}
	for _, option := range options {
		if option == nil {
			return nil, requestError(ErrorConfig, method, target, nil, false, errors.New("pitaya-curl: request option cannot be nil"))
		}
		if err := option(&settings); err != nil {
			kind := ErrorConfig
			var optionErr *requestOptionError
			if errors.As(err, &optionErr) {
				kind = optionErr.kind
			}
			return nil, requestError(kind, method, target, nil, false, err)
		}
	}
	if client == nil {
		return nil, requestError(ErrorConfig, method, target, nil, false, errors.New("pitaya-curl: client cannot be nil"))
	}
	if ctx == nil {
		return nil, requestError(ErrorConfig, method, target, nil, false, errors.New("pitaya-curl: context cannot be nil"))
	}

	requestURL, err := resolveRequestURL(client.settings.baseURL, client.settings.allowAbsoluteURLs, target, settings.query)
	if err != nil {
		return nil, requestError(ErrorConfig, method, target, nil, false, err)
	}
	validateStatus := settings.validateStatus
	if validateStatus == nil {
		validateStatus = client.settings.validateStatus
	}
	retry := client.settings.retry
	if settings.retry != nil {
		retry = *settings.retry
	}
	timeout := client.settings.timeout
	if settings.timeout != nil {
		timeout = *settings.timeout
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	headers := cloneHeader(client.settings.headers)
	mergeHeaders(headers, settings.headers)
	if headers.Get("User-Agent") == "" {
		headers.Set("User-Agent", defaultUserAgent)
	}
	requestID := settings.requestID
	if requestID == "" {
		requestID, err = newRequestID()
		if err != nil {
			return nil, requestError(ErrorConfig, method, requestURL.String(), nil, false, err)
		}
	}
	if headers.Get("X-Request-ID") == "" {
		headers.Set("X-Request-ID", requestID)
	} else if settings.requestID == "" {
		requestID = headers.Get("X-Request-ID")
	}
	if settings.body != nil && settings.body.contentType != "" && headers.Get("Content-Type") == "" {
		headers.Set("Content-Type", settings.body.contentType)
	}

	if settings.body != nil && settings.body.length > client.settings.maxRequestBody {
		return nil, requestError(ErrorBodyTooLarge, method, requestURL.String(), nil, false, ErrRequestBodyTooLarge)
	}

	for attempt := 1; attempt <= retry.MaxAttempts; attempt++ {
		request, buildErr := buildRequest(ctx, method, requestURL, headers, settings.body, client.settings.maxRequestBody)
		if buildErr != nil {
			kind := ErrorEncode
			if errors.Is(buildErr, ErrRequestBodyTooLarge) {
				kind = ErrorBodyTooLarge
			}
			return nil, requestError(kind, method, requestURL.String(), nil, false, buildErr)
		}

		rawResponse, sendErr := client.httpClient.Do(request)
		if sendErr != nil {
			if rawResponse != nil && rawResponse.Body != nil {
				rawResponse.Body.Close()
			}
			underlying, isTransport := unwrapTransportFailure(sendErr)
			kind := ErrorInterceptor
			if redirectErr, isRedirect := unwrapRedirectFailure(sendErr); isRedirect {
				underlying = redirectErr
				kind = ErrorTransport
			} else if isTransport {
				kind = ErrorTransport
			}
			if errors.Is(sendErr, ErrRequestBodyTooLarge) {
				kind = ErrorBodyTooLarge
				underlying = ErrRequestBodyTooLarge
			}
			if errors.Is(sendErr, ErrBodyNotReplayable) {
				kind = ErrorConfig
				underlying = ErrBodyNotReplayable
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				underlying = ctxErr
				if errors.Is(ctxErr, context.DeadlineExceeded) {
					kind = ErrorTimeout
				} else {
					kind = ErrorCanceled
				}
			}
			retryable := isTransport && kind == ErrorTransport && retry.shouldRetry(method, nil, underlying)
			if retryable && attempt < retry.MaxAttempts {
				if settings.body != nil && !settings.body.replayable {
					return nil, requestError(ErrorConfig, method, requestURL.String(), nil, true, ErrBodyNotReplayable)
				}
				if waitErr := waitForRetry(ctx, retry.delay(attempt, nil)); waitErr != nil {
					return nil, requestError(contextErrorKind(waitErr), method, requestURL.String(), nil, false, waitErr)
				}
				continue
			}
			return nil, requestError(kind, method, requestURL.String(), nil, retryable, underlying)
		}

		retryableStatus := retry.shouldRetry(method, rawResponse, nil)
		if retryableStatus && attempt < retry.MaxAttempts {
			if settings.body != nil && !settings.body.replayable {
				response, readErr := bufferResponse(rawResponse, requestID, attempt, started, client.settings.maxErrorBody)
				if readErr != nil {
					return response, responseReadError(method, requestURL, response, true, readErr)
				}
				return response, requestErrorWithResponse(ErrorConfig, method, requestURL.String(), response, true, ErrBodyNotReplayable)
			}
			drainAndClose(rawResponse.Body)
			if waitErr := waitForRetry(ctx, retry.delay(attempt, rawResponse)); waitErr != nil {
				return nil, requestError(contextErrorKind(waitErr), method, requestURL.String(), nil, false, waitErr)
			}
			continue
		}

		accepted := validateStatus(rawResponse.StatusCode)
		limit := client.settings.maxResponseBody
		if !accepted {
			limit = client.settings.maxErrorBody
		}
		response, readErr := bufferResponse(rawResponse, requestID, attempt, started, limit)
		if readErr != nil {
			return response, responseReadError(method, requestURL, response, retryableStatus, readErr)
		}
		if !accepted {
			return response, requestErrorWithResponse(ErrorStatus, method, requestURL.String(), response, retryableStatus, nil)
		}
		if settings.decodeTarget != nil {
			if decodeErr := decodeJSONResponse(response, settings.decodeTarget, settings.disallowUnknownFields); decodeErr != nil {
				return response, requestErrorWithResponse(ErrorDecode, method, requestURL.String(), response, false, decodeErr)
			}
		}
		return response, nil
	}

	return nil, requestError(ErrorTransport, method, requestURL.String(), nil, false, errors.New("pitaya-curl: request attempts exhausted"))
}

// Get executes a GET request.
func (client *Client) Get(ctx context.Context, target string, options ...RequestOption) (*Response, error) {
	return client.Do(ctx, http.MethodGet, target, options...)
}

// Head executes a HEAD request.
func (client *Client) Head(ctx context.Context, target string, options ...RequestOption) (*Response, error) {
	return client.Do(ctx, http.MethodHead, target, options...)
}

// Post executes a POST request.
func (client *Client) Post(ctx context.Context, target string, options ...RequestOption) (*Response, error) {
	return client.Do(ctx, http.MethodPost, target, options...)
}

// Put executes a PUT request.
func (client *Client) Put(ctx context.Context, target string, options ...RequestOption) (*Response, error) {
	return client.Do(ctx, http.MethodPut, target, options...)
}

// Patch executes a PATCH request.
func (client *Client) Patch(ctx context.Context, target string, options ...RequestOption) (*Response, error) {
	return client.Do(ctx, http.MethodPatch, target, options...)
}

// Delete executes a DELETE request.
func (client *Client) Delete(ctx context.Context, target string, options ...RequestOption) (*Response, error) {
	return client.Do(ctx, http.MethodDelete, target, options...)
}

func buildRequest(ctx context.Context, method string, requestURL *url.URL, headers http.Header, body *bodySpec, maxBody int64) (*http.Request, error) {
	var reader io.ReadCloser
	var err error
	if body != nil {
		reader, err = body.open()
		if err != nil {
			return nil, err
		}
		reader = newMaxBytesReadCloser(reader, maxBody)
	}
	request, err := http.NewRequestWithContext(ctx, method, requestURL.String(), reader)
	if err != nil {
		if reader != nil {
			reader.Close()
		}
		return nil, err
	}
	request.Header = cloneHeader(headers)
	if body != nil {
		request.ContentLength = body.length
		if body.replayable {
			request.GetBody = func() (io.ReadCloser, error) {
				fresh, openErr := body.open()
				if openErr != nil {
					return nil, openErr
				}
				return newMaxBytesReadCloser(fresh, maxBody), nil
			}
		} else {
			request.GetBody = func() (io.ReadCloser, error) {
				return nil, ErrBodyNotReplayable
			}
		}
	}
	return request, nil
}

func resolveRequestURL(base *url.URL, allowAbsolute bool, target string, query url.Values) (*url.URL, error) {
	target = strings.TrimSpace(target)
	if target == "" && base == nil {
		return nil, errors.New("pitaya-curl: request URL is required")
	}
	reference, err := url.Parse(target)
	if err != nil {
		return nil, errors.New("pitaya-curl: invalid request URL: " + err.Error())
	}
	if reference.User != nil || reference.Fragment != "" {
		return nil, errors.New("pitaya-curl: request URL cannot contain credentials or a fragment")
	}
	if reference.Host != "" && reference.Scheme == "" {
		return nil, errors.New("pitaya-curl: network-path request URL is not allowed")
	}

	var resolved *url.URL
	if reference.IsAbs() {
		if base != nil && !allowAbsolute {
			return nil, errors.New("pitaya-curl: absolute request URL is disabled when BaseURL is configured")
		}
		resolved = reference
	} else {
		if base == nil {
			return nil, errors.New("pitaya-curl: relative request URL requires BaseURL")
		}
		baseCopy := *base
		if reference.Path != "" && !strings.HasPrefix(reference.Path, "/") {
			baseCopy.Path = strings.TrimRight(baseCopy.Path, "/") + "/"
			baseCopy.RawPath = ""
		}
		resolved = baseCopy.ResolveReference(reference)
	}
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return nil, errors.New("pitaya-curl: request URL scheme must be http or https")
	}
	if resolved.Host == "" || resolved.User != nil {
		return nil, errors.New("pitaya-curl: request URL must contain a host and no credentials")
	}
	values := resolved.Query()
	for name, entries := range query {
		for _, value := range entries {
			values.Add(name, value)
		}
	}
	resolved.RawQuery = values.Encode()
	return resolved, nil
}

type maxBytesReadCloser struct {
	reader    io.Reader
	closer    io.Closer
	remaining int64
}

func newMaxBytesReadCloser(body io.ReadCloser, limit int64) io.ReadCloser {
	return &maxBytesReadCloser{reader: body, closer: body, remaining: limit}
}

func (reader *maxBytesReadCloser) Read(buffer []byte) (int, error) {
	if len(buffer) == 0 {
		return 0, nil
	}
	if reader.remaining == 0 {
		var probe [1]byte
		count, err := reader.reader.Read(probe[:])
		if count > 0 {
			return 0, ErrRequestBodyTooLarge
		}
		return 0, err
	}
	if int64(len(buffer)) > reader.remaining {
		buffer = buffer[:reader.remaining]
	}
	count, err := reader.reader.Read(buffer)
	reader.remaining -= int64(count)
	return count, err
}

func (reader *maxBytesReadCloser) Close() error {
	return reader.closer.Close()
}

func bufferResponse(raw *http.Response, fallbackRequestID string, attempts int, started time.Time, limit int64) (*Response, error) {
	readLimit := limit
	if limit < math.MaxInt64 {
		readLimit++
	}
	body, err := io.ReadAll(io.LimitReader(raw.Body, readLimit))
	closeErr := raw.Body.Close()
	response := &Response{
		StatusCode: raw.StatusCode,
		Status:     raw.Status,
		Header:     cloneHeader(raw.Header),
		Body:       body,
		RequestID:  raw.Header.Get("X-Request-ID"),
		Duration:   time.Since(started),
		Attempts:   attempts,
	}
	if response.RequestID == "" {
		response.RequestID = fallbackRequestID
	}
	if int64(len(body)) > limit {
		response.Body = body[:limit]
		return response, ErrResponseBodyTooLarge
	}
	if err != nil {
		return response, err
	}
	if closeErr != nil {
		return response, closeErr
	}
	return response, nil
}

func responseReadError(method string, requestURL *url.URL, response *Response, retryable bool, err error) error {
	kind := ErrorTransport
	if errors.Is(err, ErrResponseBodyTooLarge) {
		kind = ErrorBodyTooLarge
	} else if errors.Is(err, context.DeadlineExceeded) {
		kind = ErrorTimeout
	} else if errors.Is(err, context.Canceled) {
		kind = ErrorCanceled
	}
	return requestErrorWithResponse(kind, method, requestURL.String(), response, retryable, err)
}

func drainAndClose(body io.ReadCloser) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, 32<<10))
	_ = body.Close()
}

func waitForRetry(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func contextErrorKind(err error) ErrorKind {
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrorTimeout
	}
	return ErrorCanceled
}

func requestError(kind ErrorKind, method, rawURL string, response *Response, retryable bool, err error) error {
	return requestErrorWithResponse(kind, method, rawURL, response, retryable, err)
}

func requestErrorWithResponse(kind ErrorKind, method, rawURL string, response *Response, retryable bool, err error) error {
	status := 0
	if response != nil {
		status = response.StatusCode
	}
	return &Error{
		Kind:       kind,
		Method:     method,
		URL:        safeRawURL(rawURL),
		StatusCode: status,
		Response:   response,
		Retryable:  retryable,
		Err:        err,
	}
}

func safeRawURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		if index := strings.IndexByte(raw, '?'); index >= 0 {
			return raw[:index]
		}
		return raw
	}
	return safeURL(parsed)
}

func safeURL(value *url.URL) string {
	if value == nil {
		return ""
	}
	clone := *value
	clone.User = nil
	clone.Fragment = ""
	query := clone.Query()
	for name := range query {
		query[name] = []string{"REDACTED"}
	}
	clone.RawQuery = query.Encode()
	return clone.String()
}

func newRequestID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("pitaya-curl: create request ID: %w", err)
	}
	return hex.EncodeToString(value[:]), nil
}

func containsNewline(value string) bool {
	return strings.ContainsAny(value, "\r\n")
}

func validHeaderName(value string) bool {
	if value == "" {
		return false
	}
	for _, character := range []byte(value) {
		if (character >= 'a' && character <= 'z') ||
			(character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') ||
			strings.ContainsRune("!#$%&'*+-.^_`|~", rune(character)) {
			continue
		}
		return false
	}
	return true
}

func validHeaderValue(value string) bool {
	for _, character := range []byte(value) {
		if (character < 0x20 && character != '\t') || character == 0x7f {
			return false
		}
	}
	return true
}
