// Package httpjson writes JSON responses: the one shape every Dash HTTP
// handler answers in. It also reads JSON request bodies the one way the
// handlers take them.
package httpjson

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// Write answers with code and v encoded as JSON.
func Write(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// Error answers with code and {"error": msg}.
func Error(w http.ResponseWriter, code int, msg string) {
	Write(w, code, map[string]string{"error": msg})
}

// ReadRequest reads all of r's body, of at most limit bytes. When it can't,
// it answers (413 for a body over limit, 400 otherwise) and returns the
// error: the caller has nothing left to write. A body over limit also closes
// the connection after the answer.
func ReadRequest(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		if errors.As(err, new(*http.MaxBytesError)) {
			Error(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the request is larger than %d bytes", limit))
		} else {
			Error(w, http.StatusBadRequest, "couldn't read the request")
		}
		return nil, err
	}
	return b, nil
}

// DecodeRequest decodes r's body, of at most limit bytes, into v: one JSON
// value and nothing after it but white space (see DecodeOne). w may be nil;
// when it isn't, a body over limit also closes the connection after the
// answer. The error is the decoder's, for the caller to wrap.
func DecodeRequest(w http.ResponseWriter, r *http.Request, limit int64, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	return DecodeOne(json.NewDecoder(r.Body), v)
}

// DecodeOne decodes the one JSON value dec reads into v, and refuses
// anything after it but white space.
func DecodeOne(dec *json.Decoder, v any) error {
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			err = errors.New("unexpected data after the JSON value")
		}
		return err
	}
	return nil
}
