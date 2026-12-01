package model

import (
	"testing"
	"time"
)

// The queue keeps a project's spend totals while their zone is the same
// *time.Location, so Location must give the same one for the same zone.
func TestSpendingLocationSameEachCall(t *testing.T) {
	s := &Spending{Zone: "Europe/Stockholm"}
	a, b := s.Location(), s.Location()
	if a.String() != "Europe/Stockholm" {
		t.Skipf("no time zone data here: got %s", a)
	}
	if a != b {
		t.Error("Location gave a new *time.Location for the same zone")
	}
	if (&Spending{}).Location() != time.Local || (&Spending{Zone: "Not/AZone"}).Location() != time.Local {
		t.Error("no zone or a bad one should be time.Local")
	}
}
