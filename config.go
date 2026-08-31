package curl

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultTimeout         = 15 * time.Second
	defaultMaxResponseBody = 10 << 20
	defaultMaxErrorBody    = 64 << 10
	defaultMaxRequestBody  = 10 << 20
	defaultMaxRedirects    = 10
)

// ValidateStatusFunc reports whether an HTTP status is successful.
type ValidateStatusFunc func(status int) bool

// Config defines instance defaults. Request configuration overrides these
// values without mutating the client.
type Config struct {
	BaseURL           string
	Timeout           time.Duration
	Headers           http.Header
	MaxResponseBody   int64
	MaxErrorBody      int64
	MaxRequestBody    int64
	MaxRedirects      int
	AllowAbsoluteURLs bool
	SensitiveHeaders  []string
	ValidateStatus    ValidateStatusFunc
	Retry             RetryConfig
	HTTPClient        *http.Client
	Interceptors      []Interceptor
}

// Option changes a cloned client or augments New configuration.
type Option func(*clientSettings) error

type clientSettings struct {
	baseURL           *url.URL
	timeout           time.Duration
	headers           http.Header
	maxResponseBody   int64
	maxErrorBody      int64
	maxRequestBody    int64
	maxRedirects      int
	allowAbsoluteURLs bool
	sensitiveHeaders  map[string]struct{}
	validateStatus    ValidateStatusFunc
	retry             RetryConfig
	httpClient        *http.Client
	interceptors      []Interceptor
}

func settingsFromConfig(config Config) (clientSettings, error) {
	settings := clientSettings{
		timeout:           config.Timeout,
		headers:           cloneHeader(config.Headers),
		maxResponseBody:   config.MaxResponseBody,
		maxErrorBody:      config.MaxErrorBody,
		maxRequestBody:    config.MaxRequestBody,
		maxRedirects:      config.MaxRedirects,
		allowAbsoluteURLs: config.AllowAbsoluteURLs,
		validateStatus:    config.ValidateStatus,
		retry:             config.Retry,
		httpClient:        config.HTTPClient,
		interceptors:      append([]Interceptor(nil), config.Interceptors...),
	}
	var err error
	settings.baseURL, err = parseBaseURL(config.BaseURL)
	if err != nil {
		return clientSettings{}, err
	}
	for _, name := range config.SensitiveHeaders {
		if !validHeaderName(strings.TrimSpace(name)) {
			return clientSettings{}, errors.New("pitaya-curl: invalid sensitive header name")
		}
	}
	settings.sensitiveHeaders = makeSensitiveHeaderSet(config.SensitiveHeaders)
	if err := settings.normalize(); err != nil {
		return clientSettings{}, err
	}
	return settings, nil
}

func (s *clientSettings) normalize() error {
	if s.timeout < 0 {
		return errors.New("pitaya-curl: timeout cannot be negative")
	}
	if s.timeout == 0 {
		s.timeout = defaultTimeout
	}
	if s.maxResponseBody < 0 || s.maxErrorBody < 0 || s.maxRequestBody < 0 {
		return errors.New("pitaya-curl: body limits cannot be negative")
	}
	if s.maxResponseBody == 0 {
		s.maxResponseBody = defaultMaxResponseBody
	}
	if s.maxErrorBody == 0 {
		s.maxErrorBody = defaultMaxErrorBody
	}
	if s.maxRequestBody == 0 {
		s.maxRequestBody = defaultMaxRequestBody
	}
	if s.maxRedirects < 0 {
		return errors.New("pitaya-curl: max redirects cannot be negative")
	}
	if s.maxRedirects == 0 {
		s.maxRedirects = defaultMaxRedirects
	}
	if s.validateStatus == nil {
		s.validateStatus = DefaultValidateStatus
	}
	if s.headers == nil {
		s.headers = make(http.Header)
	}
	for name, values := range s.headers {
		if !validHeaderName(name) {
			return errors.New("pitaya-curl: invalid header name")
		}
		for _, value := range values {
			if !validHeaderValue(value) {
				return errors.New("pitaya-curl: invalid header value")
			}
		}
	}
	if s.sensitiveHeaders == nil {
		s.sensitiveHeaders = makeSensitiveHeaderSet(nil)
	}
	retry, err := normalizeRetryConfig(s.retry)
	if err != nil {
		return err
	}
	s.retry = retry
	for _, interceptor := range s.interceptors {
		if interceptor == nil {
			return errors.New("pitaya-curl: interceptor cannot be nil")
		}
	}
	return nil
}

func (s clientSettings) clone() clientSettings {
	s.headers = cloneHeader(s.headers)
	s.sensitiveHeaders = cloneStringSet(s.sensitiveHeaders)
	s.interceptors = append([]Interceptor(nil), s.interceptors...)
	if s.baseURL != nil {
		base := *s.baseURL
		s.baseURL = &base
	}
	return s
}

// DefaultValidateStatus accepts HTTP 2xx responses.
func DefaultValidateStatus(status int) bool {
	return status >= http.StatusOK && status < http.StatusMultipleChoices
}

// WithBaseURL replaces the instance base URL.
func WithBaseURL(value string) Option {
	return func(settings *clientSettings) error {
		parsed, err := parseBaseURL(value)
		if err != nil {
			return err
		}
		settings.baseURL = parsed
		return nil
	}
}

// WithTimeout replaces the instance request timeout.
func WithTimeout(timeout time.Duration) Option {
	return func(settings *clientSettings) error {
		settings.timeout = timeout
		return nil
	}
}

// WithHeader sets one instance default header.
func WithHeader(name, value string) Option {
	return func(settings *clientSettings) error {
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

// WithHeaders merges instance default headers.
func WithHeaders(headers http.Header) Option {
	return func(settings *clientSettings) error {
		mergeHeaders(settings.headers, headers)
		return nil
	}
}

// WithRetry replaces the instance retry policy.
func WithRetry(retry RetryConfig) Option {
	return func(settings *clientSettings) error {
		settings.retry = retry
		return nil
	}
}

// WithInterceptor appends one immutable instance interceptor.
func WithInterceptor(interceptor Interceptor) Option {
	return func(settings *clientSettings) error {
		if interceptor == nil {
			return errors.New("pitaya-curl: interceptor cannot be nil")
		}
		settings.interceptors = append(settings.interceptors, interceptor)
		return nil
	}
}

// WithHTTPClient replaces the underlying net/http client. It is shallow-cloned
// before redirect policy is installed, so the caller's value is not mutated.
func WithHTTPClient(client *http.Client) Option {
	return func(settings *clientSettings) error {
		if client == nil {
			return errors.New("pitaya-curl: HTTP client cannot be nil")
		}
		settings.httpClient = client
		return nil
	}
}

// WithTransport replaces the underlying RoundTripper on a cloned http.Client.
func WithTransport(transport http.RoundTripper) Option {
	return func(settings *clientSettings) error {
		if transport == nil {
			return errors.New("pitaya-curl: transport cannot be nil")
		}
		client := cloneHTTPClient(settings.httpClient)
		client.Transport = transport
		settings.httpClient = client
		return nil
	}
}

// WithValidateStatus replaces instance status validation.
func WithValidateStatus(validate ValidateStatusFunc) Option {
	return func(settings *clientSettings) error {
		if validate == nil {
			return errors.New("pitaya-curl: status validator cannot be nil")
		}
		settings.validateStatus = validate
		return nil
	}
}

// WithAbsoluteURLs controls whether an absolute request URL may replace a
// configured BaseURL. It is disabled by default.
func WithAbsoluteURLs(allow bool) Option {
	return func(settings *clientSettings) error {
		settings.allowAbsoluteURLs = allow
		return nil
	}
}

// WithBodyLimits replaces request, successful-response, and error-response
// byte limits. All limits must be positive.
func WithBodyLimits(request, response, errorResponse int64) Option {
	return func(settings *clientSettings) error {
		settings.maxRequestBody = request
		settings.maxResponseBody = response
		settings.maxErrorBody = errorResponse
		return nil
	}
}

// WithMaxRedirects replaces the maximum number of redirect hops. A value of
// zero selects the package default.
func WithMaxRedirects(maxRedirects int) Option {
	return func(settings *clientSettings) error {
		settings.maxRedirects = maxRedirects
		return nil
	}
}

// WithSensitiveHeaders adds header names that must not be forwarded to a
// different origin during redirects. Authorization, Proxy-Authorization,
// Cookie, Set-Cookie, and X-API-Key are always included.
func WithSensitiveHeaders(names ...string) Option {
	return func(settings *clientSettings) error {
		for _, name := range names {
			name = strings.TrimSpace(name)
			if !validHeaderName(name) {
				return errors.New("pitaya-curl: invalid sensitive header name")
			}
			settings.sensitiveHeaders[strings.ToLower(name)] = struct{}{}
		}
		return nil
	}
}

func parseBaseURL(value string) (*url.URL, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return nil, errors.New("pitaya-curl: invalid base URL: " + err.Error())
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, errors.New("pitaya-curl: base URL scheme must be http or https")
	}
	if parsed.Host == "" || parsed.User != nil {
		return nil, errors.New("pitaya-curl: base URL must contain a host and no credentials")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("pitaya-curl: base URL cannot contain a query or fragment")
	}
	return parsed, nil
}

func cloneHeader(header http.Header) http.Header {
	if header == nil {
		return make(http.Header)
	}
	return header.Clone()
}

func mergeHeaders(target, source http.Header) {
	for name, values := range source {
		target.Del(name)
		for _, value := range values {
			target.Add(name, value)
		}
	}
}

func cloneStringSet(source map[string]struct{}) map[string]struct{} {
	result := make(map[string]struct{}, len(source))
	for value := range source {
		result[value] = struct{}{}
	}
	return result
}

func makeSensitiveHeaderSet(additional []string) map[string]struct{} {
	result := map[string]struct{}{
		"authorization":       {},
		"proxy-authorization": {},
		"cookie":              {},
		"set-cookie":          {},
		"x-api-key":           {},
	}
	for _, name := range additional {
		if name = strings.TrimSpace(name); name != "" {
			result[strings.ToLower(name)] = struct{}{}
		}
	}
	return result
}
