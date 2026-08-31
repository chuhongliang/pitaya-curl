// Package curl provides an Axios-inspired HTTP client for Go backend services.
//
// It is built entirely on net/http, keeps clients immutable and safe for
// concurrent use, bounds request and response bodies, supports explicit retry
// policies and interceptors, and reports every request failure as [Error].
package curl
