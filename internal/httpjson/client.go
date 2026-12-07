package httpjson

import (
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
