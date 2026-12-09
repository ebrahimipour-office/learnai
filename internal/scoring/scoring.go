// Package scoring computes exercise and topic scores deterministically (D9, section 5.3).
// Pure functions, no I/O. The topic score is never taken from the AI.
package scoring

import (
	"math"

	"learninghub/internal/schema"
)

const (
	Formula    = "sum(weight_i*score_i)/sum(weight_i); unanswered=0"
	ComputedBy = "app"
)

// ExerciseScore is the official score: the sum of awarded criterion points.
// mismatch reports that the AI's own score disagreed; callers record it as ai_reported_score.
func ExerciseScore(criteria []schema.CriteriaScore, aiReported int) (score int, mismatch bool) {
	for _, c := range criteria {
		score += c.Awarded
	}
	return score, score != aiReported
}

// Aggregate computes the topic score over all items (one per manifest exercise, carrying the
// manifest weight). Unanswered items count as 0 whatever their Score field says.
func Aggregate(items []schema.ResultItem) schema.ResultAggregate {
	var sum, total float64
	answered, counted := 0, 0
	for _, it := range items {
		if it.Excluded {
			continue
		}
		counted++
		total += it.Weight
		if it.Status == "unanswered" {
			continue
		}
		answered++
		sum += it.Weight * float64(it.Score)
	}
	ws := 0.0
	if total > 0 {
		ws = math.Round(sum/total*100) / 100
	}
	return schema.ResultAggregate{
		WeightedScore: ws,
		AnsweredCount: answered,
		TotalCount:    counted,
		Partial:       answered < counted,
		Formula:       Formula,
		ComputedBy:    ComputedBy,
	}
}

// ProjectScore is a chapter project's score (section 16.7 item 4): 60% the share of green tests
// (passed of total, counted from go test -json) and 40% the AI criteria. total <= 0 means the tests
// did not run (evaluation.run_tests off, or skipped): the score is the AI share alone and tested is
// false, so the UI labels it "no tests".
func ProjectScore(passed, total int, criteria []schema.CriteriaScore) (score int, tested bool) {
	var awarded, maxSum int
	for _, c := range criteria {
		awarded += c.Awarded
		maxSum += c.Max
	}
	ai := 0.0
	if maxSum > 0 {
		ai = float64(awarded) / float64(maxSum) * 100
	}
	if total <= 0 {
		return int(math.Round(ai)), false
	}
	tests := float64(min(max(passed, 0), total)) / float64(total) * 100
	return int(math.Round(0.6*tests + 0.4*ai)), true
}
