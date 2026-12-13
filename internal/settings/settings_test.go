package settings

import (
	"testing"
	"time"
)

func TestSlots(t *testing.T) {
	loc, _ := time.LoadLocation("America/New_York")
	slots, err := ParseSlots("08:00\n16:00\n10:00 sun")
	if err != nil {
		t.Fatal(err)
	}
	// Saturday 2026-12-12 12:30 ET.
	now := time.Date(2026, 12, 12, 12, 30, 0, 0, loc)
	if got, _ := MostRecent(slots, now, loc); !got.Equal(time.Date(2026, 12, 12, 8, 0, 0, 0, loc)) {
		t.Errorf("MostRecent = %v", got)
	}
	if got, _ := Next(slots, now, loc); !got.Equal(time.Date(2026, 12, 12, 16, 0, 0, 0, loc)) {
		t.Errorf("Next = %v", got)
	}
	// Sunday 09:00: most recent is Sunday 08:00 (daily), next is the Sunday-only 10:00.
	now = time.Date(2026, 12, 13, 9, 0, 0, 0, loc)
	if got, _ := MostRecent(slots, now, loc); !got.Equal(time.Date(2026, 12, 13, 8, 0, 0, 0, loc)) {
		t.Errorf("MostRecent Sunday = %v", got)
	}
	if got, _ := Next(slots, now, loc); !got.Equal(time.Date(2026, 12, 13, 10, 0, 0, 0, loc)) {
		t.Errorf("Next Sunday = %v", got)
	}
	// Exactly at a slot counts as most recent.
	now = time.Date(2026, 12, 13, 16, 0, 0, 0, loc)
	if got, _ := MostRecent(slots, now, loc); !got.Equal(now) {
		t.Errorf("MostRecent at slot = %v", got)
	}
}

func TestParseSlotsErrors(t *testing.T) {
	for _, bad := range []string{"", "8am", "08:00 funday", "# only comment"} {
		if _, err := ParseSlots(bad); err == nil {
			t.Errorf("ParseSlots(%q) should fail", bad)
		}
	}
}
