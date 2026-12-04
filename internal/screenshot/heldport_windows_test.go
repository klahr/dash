package screenshot

import "testing"

// heldPort is the Unix one's stand-in: the tests that use it run bash scripts,
// and skip on Windows.
func heldPort(t *testing.T) int {
	t.Skip("bash scripts")
	return 0
}
