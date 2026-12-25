package httpserver

import (
	"context"
	"fmt"
	"time"
)

const activityWeeks = 12

// actDay is one cell of the /review activity calendar (T21.7).
type actDay struct {
	Level  int    // 0 = none … 4
	Future bool   // after today, in the last week
	Label  string // «date: n»; set for past days only
}

// activityGrid counts practice events (card grades, drill answers, evaluated attempts, lesson questions)
// per local day over the last 12 weeks, in the order of a column-flow grid: one column per week, 7 rows.
// Days are those of now's zone. The week starts on Saturday for a Jalali display, else Sunday.
func (a *app) activityGrid(ctx context.Context, now time.Time) ([]actDay, error) {
	lang, useJalali := a.uiLang(), a.jalali.Load()
	// Dates are counted in UTC: in some zones a day has no midnight, when summer time starts then (T24.10).
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	first := today
	off := int(first.Weekday()) // Sunday = 0
	if useJalali && lang == "fa" {
		off = (off + 1) % 7 // Saturday = 0
	}
	first = first.AddDate(0, 0, -off-7*(activityWeeks-1))
	since := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, now.Location()).UTC().Format("2006-01-02T15:04:05.000Z")
	rows, err := a.settings.DB.Reader().QueryContext(ctx, `
		SELECT reviewed_at FROM card_reviews WHERE reviewed_at >= ?1
		UNION ALL SELECT created_at FROM drill_answers WHERE created_at >= ?1
		UNION ALL SELECT finished_at FROM attempts WHERE finished_at >= ?1
		UNION ALL SELECT created_at FROM lesson_qa WHERE created_at >= ?1`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	perDay := map[string]int{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			perDay[t.In(now.Location()).Format("2006-01-02")]++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	grid := make([]actDay, 0, 7*activityWeeks)
	for i := 0; i < 7*activityWeeks; i++ {
		d := first.AddDate(0, 0, i)
		if d.After(today) {
			grid = append(grid, actDay{Future: true})
			continue
		}
		n := perDay[d.Format("2006-01-02")]
		lvl := 0
		switch {
		case n > 10:
			lvl = 4
		case n > 5:
			lvl = 3
		case n > 2:
			lvl = 2
		case n > 0:
			lvl = 1
		}
		grid = append(grid, actDay{Level: lvl, Label: fmt.Sprintf("%s: %s", localDate(lang, d, useJalali), digits(lang, fmt.Sprint(n)))})
	}
	return grid, nil
}

// localDate is d's date in lang's digits, Jalali when asked and lang is fa.
func localDate(lang string, d time.Time, useJalali bool) string {
	if !useJalali || lang != "fa" {
		return digits(lang, d.Format("2006-01-02"))
	}
	jy, jm, jd := jalali(d.Year(), int(d.Month()), d.Day())
	return digits(lang, fmt.Sprintf("%04d/%02d/%02d", jy, jm, jd))
}
