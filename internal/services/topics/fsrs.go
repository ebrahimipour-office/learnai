package topics

import (
	"database/sql"
	"math"
	"time"
)

// FSRS-5 with the default parameters of open-spaced-repetition/py-fsrs (T21.1), no optimizer.
// shortcut: no same-day short-term stability (w17..w19) and no fuzz, add them if reviews within a day matter.
var w = [21]float64{0.212, 1.2931, 2.3065, 8.2956, 6.4133, 0.8334, 3.0194, 0.001, 1.8722, 0.1666, 0.796,
	1.4835, 0.0614, 0.2629, 1.6483, 0.6014, 1.8729, 0.5425, 0.0912, 0.0658, 0.1542}

// Grades: 1 Again, 2 Hard, 3 Good, 4 Easy.
const DefaultRetention = 0.9

func clampD(d float64) float64 { return min(max(d, 1), 10) }

func initDifficulty(g int) float64 { return clampD(w[4] - math.Exp(w[5]*float64(g-1)) + 1) }

func nextDifficulty(d float64, g int) float64 {
	d += -w[6] * float64(g-3) * (10 - d) / 9
	return clampD(w[7]*initDifficulty(4) + (1-w[7])*d) // mean reversion towards a Good first review
}

// Retrievability is the recall probability after days elapsed at stability s.
func Retrievability(days, s float64) float64 {
	f := math.Pow(0.9, -1/w[20]) - 1
	return math.Pow(1+f*days/s, -w[20])
}

func nextStability(d, s, r float64, g int) float64 {
	if g == 1 {
		long := w[11] * math.Pow(d, -w[12]) * (math.Pow(s+1, w[13]) - 1) * math.Exp((1-r)*w[14])
		return max(min(long, s/math.Exp(w[17]*w[18])), 0.001)
	}
	pen := map[int]float64{2: w[15], 3: 1, 4: w[16]}[g]
	return max(s*(1+math.Exp(w[8])*(11-d)*math.Pow(s, -w[9])*(math.Exp((1-r)*w[10])-1)*pen), 0.001)
}

// Interval is the whole days until recall falls to retention (at least 1, at most 100 years).
func Interval(s, retention float64) time.Duration {
	f := math.Pow(0.9, -1/w[20]) - 1
	days := math.Round(s / f * (math.Pow(retention, -1/w[20]) - 1))
	return time.Duration(min(max(days, 1), 36500)) * 24 * time.Hour
}

// Schedule applies one grade to a card or drill. Null stability = never reviewed (initial values).
// A NaN-free result is guaranteed for any grade 1..4; the caller validates the grade.
func Schedule(stab, diff sql.NullFloat64, last sql.NullString, g int, now time.Time, retention float64) (s, d float64, wait time.Duration) {
	if !stab.Valid || !diff.Valid {
		s, d = w[g-1], initDifficulty(g)
	} else {
		days := 0.0
		if t, err := time.Parse(dbTime, last.String); last.Valid && err == nil {
			days = max(now.Sub(t).Hours()/24, 0)
		}
		s, d = nextStability(diff.Float64, stab.Float64, Retrievability(days, stab.Float64), g), nextDifficulty(diff.Float64, g)
	}
	return s, d, Interval(s, retention)
}
