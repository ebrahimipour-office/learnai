package accounts

import (
	"database/sql"
	"errors"
	"time"
)

// What an admin may do to accounts from the browser (T24.4, FR-43..47). Each action and its audit row
// are one transaction. shown records that the admin saw the link because the server sends no email.

const auditYears = 1

var ErrSelf = errors.New("admins cannot disable themselves")

type AuditRow struct {
	At                    time.Time
	Actor, Target         int64
	ActorMail, TargetMail string
	Action                string // invite, reinvite, reset, disable or enable
	LinkShown             bool
}

// SetAdmin grants or removes the admin flag; open sessions follow at once.
func (s *Store) SetAdmin(email string, admin bool) error {
	id, err := s.userID(email)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE users SET admin = ? WHERE id = ?`, admin, id)
	return err
}

func (s *Store) record(tx *sql.Tx, actor int64, action string, target int64, shown bool) error {
	if _, err := tx.Exec(`DELETE FROM audit WHERE at < ?`, s.Now().AddDate(-auditYears, 0, 0).Unix()); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO audit(at, actor, action, target, link_shown) VALUES(?, ?, ?, ?, ?)`, s.unix(), actor, action, target, shown)
	return err
}

// AdminInvite is AddUser by an admin; it also returns the new user's id.
func (s *Store) AdminInvite(actor int64, email string, floor int64, shown bool) (id int64, t string, err error) {
	err = s.inTx(func(tx *sql.Tx) error {
		if id, t, err = s.addUser(tx, email, floor); err != nil {
			return err
		}
		return s.record(tx, actor, "invite", id, shown)
	})
	return id, t, err
}

// AdminLink makes a new link for an enabled user: "reinvite" replaces the invite of one without a password,
// "reset" works like the user's own request, so the old password lasts until the link is used.
// ErrNoUser when the user is gone or the action no longer fits their state.
func (s *Store) AdminLink(actor, target int64, action string, shown bool) (t string, err error) {
	err = s.inTx(func(tx *sql.Tx) error {
		var hasPassword bool
		err := tx.QueryRow(`SELECT pw != '' FROM users WHERE id = ? AND disabled = 0`, target).Scan(&hasPassword)
		if errors.Is(err, sql.ErrNoRows) || err == nil && hasPassword != (action == "reset") {
			return ErrNoUser
		} else if err != nil {
			return err
		}
		if action == "reset" {
			t, err = s.link(tx, target, ResetTTL)
		} else {
			t, err = s.invite(tx, target)
		}
		if err != nil {
			return err
		}
		return s.record(tx, actor, action, target, shown)
	})
	return t, err
}

// AdminSetDisabled is SetDisabled by an admin, who cannot disable themselves.
func (s *Store) AdminSetDisabled(actor, target int64, disabled bool) error {
	action := "enable"
	if disabled {
		action = "disable"
		if actor == target {
			return ErrSelf
		}
	}
	return s.inTx(func(tx *sql.Tx) error {
		var found bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM users WHERE id = ?)`, target).Scan(&found); err != nil {
			return err
		}
		if !found {
			return ErrNoUser
		}
		if err := setDisabled(tx, target, disabled); err != nil {
			return err
		}
		return s.record(tx, actor, action, target, false)
	})
}

// Audit lists the last year's admin actions, newest first; the address of a deleted account is "".
func (s *Store) Audit() ([]AuditRow, error) {
	rows, err := s.db.Query(`SELECT at, actor, COALESCE(a.email, ''), action, target, COALESCE(b.email, ''), link_shown
		FROM audit LEFT JOIN users a ON a.id = actor LEFT JOIN users b ON b.id = target
		WHERE at >= ? ORDER BY audit.id DESC`, s.Now().AddDate(-auditYears, 0, 0).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditRow
	for rows.Next() {
		var r AuditRow
		var at int64
		if err := rows.Scan(&at, &r.Actor, &r.ActorMail, &r.Action, &r.Target, &r.TargetMail, &r.LinkShown); err != nil {
			return nil, err
		}
		r.At = time.Unix(at, 0)
		out = append(out, r)
	}
	return out, rows.Err()
}
