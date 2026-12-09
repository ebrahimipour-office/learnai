package topics

import (
	"database/sql"
	"testing"
	"time"
)

func TestFSRSReference(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	none := sql.NullFloat64{}
	// first review at 0.9 retention: interval = initial stability, rounded (published default weights)
	for g, want := range map[int]int{1: 1, 2: 1, 3: 2, 4: 8} {
		if _, _, wait := Schedule(none, none, sql.NullString{}, g, now, 0.9); wait != time.Duration(want)*24*time.Hour {
			t.Errorf("first grade %d: %v, want %d days", g, wait, want)
		}
	}
	// migrated box-5 card (stability 16) reviewed exactly on time with Good: grows past 16 days
	s, _, wait := Schedule(sql.NullFloat64{Float64: 16, Valid: true}, sql.NullFloat64{Float64: 5, Valid: true},
		sql.NullString{String: now.Add(-16 * 24 * time.Hour).Format(dbTime), Valid: true}, 3, now, 0.9)
	if s <= 16 || wait <= 16*24*time.Hour {
		t.Errorf("Good on time: stability %.1f, wait %v", s, wait)
	}
	if r := Retrievability(16, 16); r < 0.899 || r > 0.901 {
		t.Errorf("R(S,S) = %.4f, want 0.9", r)
	}
	// Again shrinks stability; Easy beats Good beats Hard
	again, _, _ := Schedule(sql.NullFloat64{Float64: 16, Valid: true}, sql.NullFloat64{Float64: 5, Valid: true}, sql.NullString{}, 1, now, 0.9)
	if again >= 16 {
		t.Errorf("Again stability %.1f", again)
	}
	var prev float64
	for g := 2; g <= 4; g++ {
		x, _, _ := Schedule(sql.NullFloat64{Float64: 10, Valid: true}, sql.NullFloat64{Float64: 5, Valid: true},
			sql.NullString{String: now.Add(-10 * 24 * time.Hour).Format(dbTime), Valid: true}, g, now, 0.9)
		if x <= prev {
			t.Errorf("grade %d stability %.1f not above %.1f", g, x, prev)
		}
		prev = x
	}
}
