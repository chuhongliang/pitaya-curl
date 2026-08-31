package curl

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// Client is an immutable, concurrency-safe HTTP client.
type Client struct {
	settings   clientSettings
	httpClient *http.Client
}

// New creates a client from config and applies options in order.
func New(config Config, options ...Option) (*Client, error) {
	settings, err := settingsFromConfig(config)
	if err != nil {
		return nil, err
	}
	return newClient(settings, options...)
}

func newClient(settings clientSettings, options ...Option) (*Client, error) {
	settings = settings.clone()
	for _, option := range options {
		if option == nil {
			return nil, errors.New("pitaya-curl: client option cannot be nil")
		}
		if err := option(&settings); err != nil {
			return nil, err
		}
	}
	if err := settings.normalize(); err != nil {
		return nil, err
	}
	return &Client{
		settings:   settings,
		httpClient: buildHTTPClient(settings),
	}, nil
}

// Clone returns an independent client with options applied. The receiver and
// caller-owned configuration remain unchanged.
func (client *Client) Clone(options ...Option) (*Client, error) {
	if client == nil {
		return nil, errors.New("pitaya-curl: client cannot be nil")
	}
	return newClient(client.settings, options...)
}

func buildHTTPClient(settings clientSettings) *http.Client {
	client := cloneHTTPClient(settings.httpClient)
	originalCheckRedirect := client.CheckRedirect
	client.Timeout = 0 // Per-request contexts provide one whole-operation timeout.
	client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if len(via) > settings.maxRedirects {
			return &redirectFailure{err: ErrTooManyRedirects}
		}
		if len(via) > 0 && !sameOrigin(via[len(via)-1].URL, request.URL) {
			stripSensitiveHeaders(request.Header, settings.sensitiveHeaders)
		}
		if originalCheckRedirect != nil {
			if err := originalCheckRedirect(request, via); err != nil {
				return &redirectFailure{err: err}
			}
		}
		return nil
	}

	transport := client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	var sender Sender = func(request *http.Request) (*http.Response, error) {
		response, err := transport.RoundTrip(request)
		if err != nil {
			return response, &transportFailure{err: err}
		}
		return response, nil
	}
	for i := len(settings.interceptors) - 1; i >= 0; i-- {
		sender = settings.interceptors[i](sender)
	}
	client.Transport = senderRoundTripper{send: sender}
	return client
}

func cloneHTTPClient(source *http.Client) *http.Client {
	if source == nil {
		return &http.Client{}
	}
	clone := *source
	return &clone
}

type transportFailure struct {
	err error
}

type redirectFailure struct {
	err error
}

func (failure *redirectFailure) Error() string { return failure.err.Error() }
func (failure *redirectFailure) Unwrap() error { return failure.err }

func (failure *transportFailure) Error() string { return failure.err.Error() }
func (failure *transportFailure) Unwrap() error { return failure.err }

func unwrapTransportFailure(err error) (error, bool) {
	var failure *transportFailure
	if errors.As(err, &failure) {
		return failure.err, true
	}
	return err, false
}

func unwrapRedirectFailure(err error) (error, bool) {
	var failure *redirectFailure
	if errors.As(err, &failure) {
		return failure.err, true
	}
	return err, false
}

func sameOrigin(left, right *url.URL) bool {
	if left == nil || right == nil {
		return false
	}
	return strings.EqualFold(left.Scheme, right.Scheme) &&
		strings.EqualFold(left.Host, right.Host)
}

func stripSensitiveHeaders(headers http.Header, sensitive map[string]struct{}) {
	for name := range headers {
		if _, ok := sensitive[strings.ToLower(name)]; ok {
			headers.Del(name)
		}
	}
}
