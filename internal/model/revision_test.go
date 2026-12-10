package model

import (
	"testing"
	"time"
)

// A todo stored before Rev existed has its UpdatedAt in microseconds as its
// revision; one with a Rev has that, and an empty todo has none.
func TestTodoRevision(t *testing.T) {
	t.Parallel()

	at := time.UnixMicro(5_000_000)
	for _, c := range []struct {
		name string
		todo Todo
		want int64
	}{
		{"before Rev", Todo{UpdatedAt: at}, 5_000_000},
		{"with Rev", Todo{Rev: 7, UpdatedAt: at}, 7},
		{"empty", Todo{}, 0},
	} {
		if got := c.todo.Revision(); got != c.want {
			t.Errorf("%s: Revision() = %d, want %d", c.name, got, c.want)
		}
	}
}
