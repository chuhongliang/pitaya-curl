package curl

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
)

// Response is a fully buffered and closed HTTP response safe to retain after
// the call returns.
type Response struct {
	StatusCode int
	Status     string
	Header     http.Header
	Body       []byte
	RequestID  string
	Duration   time.Duration
	Attempts   int
}

// OK reports whether status is in the HTTP 2xx range.
func (r *Response) OK() bool {
	return r != nil && DefaultValidateStatus(r.StatusCode)
}

// Text returns the response bytes as a string.
func (r *Response) Text() string {
	if r == nil {
		return ""
	}
	return string(r.Body)
}

// JSON decodes exactly one JSON value from the buffered response.
func (r *Response) JSON(target any) error {
	return decodeJSONResponse(r, target, false)
}

func decodeJSONResponse(response *Response, target any, disallowUnknownFields bool) error {
	if target == nil {
		return errors.New("pitaya-curl: JSON response target cannot be nil")
	}
	if response == nil {
		return errors.New("pitaya-curl: response cannot be nil")
	}
	if len(bytes.TrimSpace(response.Body)) == 0 {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(response.Body))
	decoder.UseNumber()
	if disallowUnknownFields {
		decoder.DisallowUnknownFields()
	}
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("pitaya-curl: response contains multiple JSON values")
		}
		return err
	}
	return nil
}
