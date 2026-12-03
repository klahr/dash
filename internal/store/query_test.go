package store

import (
	"path/filepath"
	"slices"
	"testing"
)

// queryKept keeps the rows scan keeps, in order, and is never nil without
// an error, even when it keeps none.
func TestQueryKept(t *testing.T) {
	t.Parallel()
	s := openTest(t, filepath.Join(t.TempDir(), "dash.db"))
	const q = "SELECT value FROM json_each('[1, 2, 3, 4]') ORDER BY key"
	even := func(row scanner) (int, bool, error) {
		v, err := scanOne[int](row)
		return v, v%2 == 0, err
	}
	if got, err := queryKept(s.db, even, q); err != nil || !slices.Equal(got, []int{2, 4}) {
		t.Errorf("even = %v, %v", got, err)
	}
	none := func(row scanner) (int, bool, error) {
		v, err := scanOne[int](row)
		return v, false, err
	}
	if got, err := queryKept(s.db, none, q); err != nil || got == nil || len(got) != 0 {
		t.Errorf("none = %#v, %v", got, err)
	}
	if got, err := s.PastChatUploads(); err != nil || got == nil {
		t.Errorf("no past chat uploads = %#v, %v", got, err)
	}
}
