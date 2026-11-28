package agent

import (
	"encoding/json"

	"github.com/klahr/dash/internal/textutil"
)

// CapInput is a tool call's input with each string in it, at any depth,
// cut to maxString bytes with note at the end. It is nil when in is not
// JSON or is still bigger than maxTotal bytes once cut. An input with
// nothing to cut comes back as it is.
func CapInput(in json.RawMessage, maxTotal, maxString int, note string) json.RawMessage {
	if len(in) <= maxString && len(in) <= maxTotal {
		return in // no string in it can be longer
	}
	var v any
	if json.Unmarshal(in, &v) != nil {
		return nil
	}
	cut := false
	var walk func(any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case string:
			if len(x) > maxString {
				cut = true
				return textutil.ClipNote(x, maxString, note)
			}
		case map[string]any:
			for k, e := range x {
				x[k] = walk(e)
			}
		case []any:
			for i, e := range x {
				x[i] = walk(e)
			}
		}
		return v
	}
	v = walk(v)
	if !cut && len(in) <= maxTotal {
		return in
	}
	b, err := json.Marshal(v)
	if err != nil || len(b) > maxTotal {
		return nil
	}
	return b
}
