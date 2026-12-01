// Package randid makes random hex IDs and secrets.
package randid

import (
	"crypto/rand"
	"encoding/hex"
)

// Hex returns n random bytes as hex (2n characters).
func Hex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ID returns a short random ID: 6 bytes, 12 hex characters.
func ID() string { return Hex(6) }
