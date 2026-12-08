package httpjson

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// ReadBody reads all of r: an answer's body, a request's, or a file. More
// than limit bytes is an error rather than a cut-off body.
func ReadBody(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("the body is larger than %d bytes", limit)
	}
	return b, nil
}

// ReplyError is an answer outside 2xx.
type ReplyError struct {
	Status  int    // the HTTP status
	Message string // the answer's {"error": …}, "" if it has none
}

// Error is the answer's message, or its status if it has none.
func (e *ReplyError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("%d %s", e.Status, http.StatusText(e.Status))
}

// ErrorMessage returns body's {"error": …}, or "" if it has none.
func ErrorMessage(body []byte) string {
	var e struct{ Error string }
	_ = json.Unmarshal(body, &e)
	return e.Error
}

// Decode reads an answer with status and body, the client side of Write and
// Error. Outside 2xx it returns a *ReplyError. Otherwise it fills out: nil
// is left alone, a *string or *[]byte gets the raw body, anything else the
// body decoded as JSON (an empty body leaves it as it is).
func Decode(status int, body []byte, out any) error {
	if status < 200 || status > 299 {
		return &ReplyError{Status: status, Message: ErrorMessage(body)}
	}
	switch o := out.(type) {
	case nil:
	case *string:
		*o = string(body)
	case *[]byte:
		*o = body
	default:
		if len(body) == 0 {
			return nil
		}
		return json.Unmarshal(body, out)
	}
	return nil
}

// NewRequest is a request of method to url with in as its body: nil sends
// none, an io.Reader is sent as it is (the caller sets its Content-Type),
// and anything else is sent as JSON, with Content-Type application/json.
func NewRequest(ctx context.Context, method, url string, in any) (*http.Request, error) {
	var body io.Reader
	isJSON := false
	switch v := in.(type) {
	case nil:
	case io.Reader:
		body = v
	default:
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body, isJSON = bytes.NewReader(b), true
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	if isJSON {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// Do sends req with c and reads the answer, at most limit bytes of it, into
// out as Decode does: outside 2xx the error is a *ReplyError. The answer is
// returned, its body closed, for its status and headers; it is nil only
// when c couldn't send req, and the error is then c's.
func Do(c *http.Client, req *http.Request, limit int64, out any) (*http.Response, error) {
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := ReadBody(res.Body, limit)
	if err != nil {
		return res, err
	}
	return res, Decode(res.StatusCode, b, out)
}
