package evaluation

import (
	"context"
	"database/sql"
	"encoding/json"

	"learninghub/internal/fsx"
	"learninghub/internal/schema"
	"learninghub/internal/store"
)

// BackfillCriteria fills attempt_criteria (T21.3) for evaluated items that have none, from the
// attempt's result.json and the set's rubric. Idempotent; files that are gone or unreadable are skipped.
func BackfillCriteria(ctx context.Context, db *store.DB, root *fsx.Root) (int, error) {
	rows, err := db.Writer().QueryContext(ctx, `SELECT i.id, e.ex_id, fr.rel_path, fb.rel_path
		FROM attempt_items i JOIN attempts a ON a.id = i.attempt_id JOIN exercises e ON e.id = i.exercise_id
		JOIN files fr ON fr.id = a.result_file JOIN exercise_sets s ON s.id = a.set_id JOIN files fb ON fb.id = s.rubric_file
		WHERE i.status = 'evaluated' AND NOT EXISTS (SELECT 1 FROM attempt_criteria c WHERE c.attempt_item_id = i.id)`)
	if err != nil {
		return 0, err
	}
	type todo struct {
		item                  int64
		ex, resultRel, rubRel string
	}
	var list []todo
	for rows.Next() {
		var t todo
		if err := rows.Scan(&t.item, &t.ex, &t.resultRel, &t.rubRel); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	results, rubrics := map[string]*schema.Result{}, map[string]*schema.Rubric{}
	load := func(rel string, v any) bool {
		b, err := root.ReadFile(rel)
		return err == nil && json.Unmarshal(b, v) == nil
	}
	n := 0
	for _, t := range list {
		res, ok := results[t.resultRel]
		if !ok {
			if res = new(schema.Result); !load(t.resultRel, res) {
				res = nil
			}
			results[t.resultRel] = res
		}
		rub, ok := rubrics[t.rubRel]
		if !ok {
			if rub = new(schema.Rubric); !load(t.rubRel, rub) {
				rub = nil
			}
			rubrics[t.rubRel] = rub
		}
		if res == nil || rub == nil {
			continue
		}
		cat := map[string]string{}
		for _, x := range rub.Exercises {
			if x.ID == t.ex {
				for _, c := range x.Criteria {
					cat[c.ID] = c.Category
				}
			}
		}
		for _, it := range res.Items {
			if it.ExerciseID != t.ex || it.Status != "evaluated" {
				continue
			}
			err := db.WithTx(ctx, func(tx *sql.Tx) error {
				for _, c := range it.CriteriaScores {
					if cat[c.CriterionID] == "" {
						continue
					}
					if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO attempt_criteria VALUES (?, ?, ?, ?, ?)`,
						t.item, c.CriterionID, cat[c.CriterionID], c.Awarded, c.Max); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}
