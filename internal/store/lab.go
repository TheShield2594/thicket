package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// The homelab's history (docs/homelab.md, "History"). The homelab plugin
// only knows the present; internal/agent/labwatch.go reads it every few
// minutes and keeps here what broke, what changed and how things grow.

// LabIssue is one problem as the homelab plugin reports it.
type LabIssue struct {
	ID       string   `json:"id"`
	Source   string   `json:"source"`
	Severity string   `json:"severity"`
	Summary  string   `json:"summary"`
	Hint     string   `json:"hint,omitempty"`
	CausedBy string   `json:"caused_by,omitempty"`
	Affects  []string `json:"affects,omitempty"`
}

func (i LabIssue) Critical() bool { return i.Severity == "critical" }

// LabIncident is an issue from when it was first seen until it was over.
type LabIncident struct {
	ID        int64     `json:"id"`
	Key       string    `json:"key"`
	Source    string    `json:"source"`
	Severity  string    `json:"severity"`
	Summary   string    `json:"summary"`
	CausedBy  string    `json:"caused_by,omitempty"`
	OpenedAt  time.Time `json:"opened_at"`
	ClearedAt time.Time `json:"cleared_at,omitzero"`
	Flaps     int       `json:"flaps,omitempty"`
	Notified  bool      `json:"-"`
	Notes     []LabNote `json:"notes,omitempty"`
}

// Round tells one outbreak of an incident from the next: it changes when
// an incident that was called over comes back.
func (i LabIncident) Round() string { return fmt.Sprintf("%d.%d", i.ID, i.Flaps) }

// LabNote is what was done or said about an incident.
type LabNote struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"` // action | report
	Text string    `json:"text"`
}

const (
	// labClearPolls is how many reads in a row an issue must be gone for
	// before it's called over.
	labClearPolls = 2
	// labFlapWindow: an issue back this soon is the same incident again.
	labFlapWindow = 30 * time.Minute
)

const labIncidentCols = "id, key, source, severity, summary, caused_by, opened_at, cleared_at, flaps, notified"

func scanIncident(r interface{ Scan(...any) error }) (LabIncident, error) {
	var i LabIncident
	var opened int64
	var cleared sql.NullInt64
	err := r.Scan(&i.ID, &i.Key, &i.Source, &i.Severity, &i.Summary, &i.CausedBy, &opened, &cleared, &i.Flaps, &i.Notified)
	i.OpenedAt, i.ClearedAt = time.Unix(opened, 0), timeOf(cleared)
	return i, err
}

func queryAll[T any](ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, scan func(interface{ Scan(...any) error }) (T, error), query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// SeeIssues records issues that are there now, and returns their open
// incidents by issue id. An issue that was called over a moment ago
// reopens its incident.
func (s *Store) SeeIssues(ctx context.Context, issues []LabIssue) (map[string]LabIncident, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	out, err := s.seeIssues(ctx, tx, issues)
	if err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

func (s *Store) seeIssues(ctx context.Context, tx *sql.Tx, issues []LabIssue) (map[string]LabIncident, error) {
	now := s.unix()
	out := map[string]LabIncident{}
	for _, i := range issues {
		if i.ID == "" || out[i.ID].ID != 0 {
			continue
		}
		last, err := queryAll(ctx, tx, scanIncident, "SELECT "+labIncidentCols+" FROM lab_incidents WHERE key = ? ORDER BY id DESC LIMIT 1", i.ID)
		if err != nil {
			return nil, err
		}
		var id int64
		if len(last) == 1 && (last[0].ClearedAt.IsZero() || now-last[0].ClearedAt.Unix() < int64(labFlapWindow.Seconds())) {
			id = last[0].ID
			back := 0
			if !last[0].ClearedAt.IsZero() {
				back = 1
			}
			_, err = tx.ExecContext(ctx, `UPDATE lab_incidents SET source = ?, severity = ?, summary = ?, caused_by = ?, last_seen_at = ?,
				missing_since = NULL, clear_polls = 0, cleared_at = NULL, flaps = flaps + ?, notified = CASE WHEN ? THEN 0 ELSE notified END WHERE id = ?`,
				i.Source, i.Severity, s.clean(i.Summary), i.CausedBy, now, back, back, id)
		} else {
			var res sql.Result
			res, err = tx.ExecContext(ctx, `INSERT INTO lab_incidents (key, source, severity, summary, caused_by, opened_at, last_seen_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				i.ID, i.Source, i.Severity, s.clean(i.Summary), i.CausedBy, now, now)
			if err == nil {
				id, err = res.LastInsertId()
			}
		}
		if err != nil {
			return nil, err
		}
		inc, err := scanIncident(tx.QueryRowContext(ctx, "SELECT "+labIncidentCols+" FROM lab_incidents WHERE id = ?", id))
		if err != nil {
			return nil, err
		}
		out[i.ID] = inc
	}
	return out, nil
}

// SyncIssues records a complete read of the lab: every issue there is
// now. It returns the incidents that are over. unknown says which issues
// couldn't be looked at this time (their host is out of reach), so that
// not seeing them means nothing.
func (s *Store) SyncIssues(ctx context.Context, issues []LabIssue, unknown func(key string) bool) ([]LabIncident, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	there, err := s.seeIssues(ctx, tx, issues)
	if err != nil {
		return nil, err
	}
	open, err := queryAll(ctx, tx, scanIncident, "SELECT "+labIncidentCols+" FROM lab_incidents WHERE cleared_at IS NULL ORDER BY id")
	if err != nil {
		return nil, err
	}
	now := s.unix()
	var over []LabIncident
	for _, i := range open {
		if there[i.Key].ID != 0 || unknown(i.Key) {
			continue
		}
		var polls int
		var since int64
		if err := tx.QueryRowContext(ctx, `UPDATE lab_incidents SET clear_polls = clear_polls + 1, missing_since = COALESCE(missing_since, ?) WHERE id = ?
			RETURNING clear_polls, missing_since`, now, i.ID).Scan(&polls, &since); err != nil {
			return nil, err
		}
		if polls < labClearPolls {
			continue
		}
		if _, err := tx.ExecContext(ctx, "UPDATE lab_incidents SET cleared_at = missing_since WHERE id = ?", i.ID); err != nil {
			return nil, err
		}
		i.ClearedAt = time.Unix(since, 0)
		over = append(over, i)
	}
	return over, tx.Commit()
}

// OpenIncidents lists what's wrong as last seen, by issue id.
func (s *Store) OpenIncidents(ctx context.Context) (map[string]LabIncident, error) {
	open, err := queryAll(ctx, s.db, scanIncident, "SELECT "+labIncidentCols+" FROM lab_incidents WHERE cleared_at IS NULL")
	if err != nil {
		return nil, err
	}
	out := map[string]LabIncident{}
	for _, i := range open {
		out[i.Key] = i
	}
	return out, nil
}

// MarkIncidentsNotified records that someone was told about them.
func (s *Store) MarkIncidentsNotified(ctx context.Context, ids []int64) error {
	for _, id := range ids {
		if _, err := s.db.ExecContext(ctx, "UPDATE lab_incidents SET notified = 1 WHERE id = ?", id); err != nil {
			return err
		}
	}
	return nil
}

// AddLabNote attaches what was done or said to incidents.
func (s *Store) AddLabNote(ctx context.Context, ids []int64, kind, text string) error {
	for _, id := range ids {
		if _, err := s.db.ExecContext(ctx, "INSERT INTO lab_notes (incident_id, at, kind, text) SELECT id, ?, ?, ? FROM lab_incidents WHERE id = ?",
			s.unix(), kind, s.clean(text), id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) withNotes(ctx context.Context, is []LabIncident) ([]LabIncident, error) {
	for n := range is {
		notes, err := queryAll(ctx, s.db, func(r interface{ Scan(...any) error }) (LabNote, error) {
			var x LabNote
			var at int64
			err := r.Scan(&at, &x.Kind, &x.Text)
			x.At = time.Unix(at, 0)
			return x, err
		}, "SELECT at, kind, text FROM lab_notes WHERE incident_id = ? ORDER BY id", is[n].ID)
		if err != nil {
			return nil, err
		}
		is[n].Notes = notes
	}
	return is, nil
}

// LabIncidents lists incidents that were going on after since, newest
// first, with their notes. about narrows it to those that mention it.
func (s *Store) LabIncidents(ctx context.Context, about string, since time.Time, limit int) ([]LabIncident, error) {
	like := likeArg(about)
	is, err := queryAll(ctx, s.db, scanIncident, "SELECT "+labIncidentCols+` FROM lab_incidents
		WHERE (cleared_at IS NULL OR cleared_at >= ?) AND (key LIKE ? ESCAPE '\' OR summary LIKE ? ESCAPE '\')
		ORDER BY cleared_at IS NOT NULL, opened_at DESC, id DESC LIMIT ?`, since.Unix(), like, like, limit)
	if err != nil {
		return nil, err
	}
	return s.withNotes(ctx, is)
}

// EarlierIncidents lists past incidents of the same issue, newest first.
func (s *Store) EarlierIncidents(ctx context.Context, key string, than int64, since time.Time) ([]LabIncident, error) {
	is, err := queryAll(ctx, s.db, scanIncident, "SELECT "+labIncidentCols+" FROM lab_incidents WHERE key = ? AND id != ? AND opened_at >= ? ORDER BY id DESC LIMIT 20",
		key, than, since.Unix())
	if err != nil {
		return nil, err
	}
	return s.withNotes(ctx, is)
}

func likeArg(s string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.TrimSpace(s)) + "%"
}

// --- numbers ---

// LabSample is one number at one time.
type LabSample struct {
	Metric string    `json:"metric"`
	Label  string    `json:"label"`
	Kind   string    `json:"kind"` // disk | memory
	Used   float64   `json:"used"`
	Total  float64   `json:"total"`
	At     time.Time `json:"at"`
}

func (s *Store) AddLabSamples(ctx context.Context, xs []LabSample) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := s.unix()
	for _, x := range xs {
		if _, err := tx.ExecContext(ctx, "INSERT INTO lab_samples (metric, at, kind, label, used, total) VALUES (?, ?, ?, ?, ?, ?)",
			x.Metric, now, x.Kind, x.Label, x.Used, x.Total); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LabDaily is the last sample of each metric on each (UTC) day since a
// time, oldest first, by metric.
func (s *Store) LabDaily(ctx context.Context, since time.Time) (map[string][]LabSample, error) {
	all, err := queryAll(ctx, s.db, func(r interface{ Scan(...any) error }) (LabSample, error) {
		var x LabSample
		var at int64
		err := r.Scan(&x.Metric, &x.Label, &x.Kind, &x.Used, &x.Total, &at)
		x.At = time.Unix(at, 0)
		return x, err
	}, `SELECT metric, label, kind, used, total, at FROM lab_samples
		WHERE id IN (SELECT MAX(id) FROM lab_samples WHERE at >= ? GROUP BY metric, at / 86400) ORDER BY metric, at`, since.Unix())
	if err != nil {
		return nil, err
	}
	out := map[string][]LabSample{}
	for _, x := range all {
		out[x.Metric] = append(out[x.Metric], x)
	}
	return out, nil
}

// --- setup and changes ---

// LabItem is one thing in the lab and how it's set up.
type LabItem struct {
	Key     string            `json:"key"`
	Scope   string            `json:"scope"`
	Name    string            `json:"name"`
	Attrs   map[string]string `json:"attrs"`
	Partial bool              `json:"partial"` // missing attributes weren't read, not removed
}

// LabChange is something that changed in the lab.
type LabChange struct {
	ID      int64     `json:"id"`
	At      time.Time `json:"at"`
	Key     string    `json:"key"`
	Kind    string    `json:"kind"` // added | removed | changed | job
	Summary string    `json:"summary"`
	Detail  string    `json:"detail,omitempty"`
}

// labUnread is a stored attribute of an item that was only ever read in
// part.
const labUnread = "~unread"

// SyncLabItems records how the lab is set up now and what changed since
// the last time. scopes are those read in full; the first read of a scope
// only sets the baseline. describe puts a change of attributes in words
// ("" = not worth recording).
func (s *Store) SyncLabItems(ctx context.Context, scopes []string, items []LabItem, describe func(old, now LabItem) (summary, detail string)) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	add := func(key, kind, summary, detail string) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO lab_changes (at, key, kind, summary, detail) VALUES (?, ?, ?, ?, ?)", s.unix(), key, kind, s.clean(summary), s.clean(detail))
		return err
	}
	type row struct {
		LabItem
		missing int
	}
	for _, scope := range scopes {
		known, err := queryAll(ctx, tx, func(r interface{ Scan(...any) error }) (row, error) {
			var x row
			var attrs string
			err := r.Scan(&x.Key, &x.Scope, &x.Name, &attrs, &x.missing)
			_ = json.Unmarshal([]byte(attrs), &x.Attrs)
			return x, err
		}, "SELECT key, scope, name, attrs, missing FROM lab_items WHERE scope = ?", scope)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "INSERT INTO lab_scopes (scope) VALUES (?) ON CONFLICT(scope) DO NOTHING", scope)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		first := n == 1
		old := map[string]row{}
		for _, k := range known {
			old[k.Key] = k
		}
		seen := map[string]bool{}
		for _, i := range items {
			if i.Scope != scope || seen[i.Key] {
				continue
			}
			seen[i.Key] = true
			attrs := map[string]string{}
			for k, v := range i.Attrs {
				attrs[k] = s.clean(v)
			}
			i.Attrs = attrs
			was, ok := old[i.Key]
			// Never read whole yet: what turns up now isn't a change.
			unread := !ok || was.Attrs[labUnread] != ""
			delete(was.Attrs, labUnread)
			switch {
			case !ok && !first:
				err = add(i.Key, "added", i.Name+" is new", "")
			case ok:
				if i.Partial {
					for k, v := range was.Attrs {
						if _, there := i.Attrs[k]; !there {
							i.Attrs[k] = v
						}
					}
				}
				if unread {
					for k, v := range i.Attrs {
						if _, there := was.Attrs[k]; !there {
							if was.Attrs == nil {
								was.Attrs = map[string]string{}
							}
							was.Attrs[k] = v
						}
					}
				}
				if summary, detail := describe(was.LabItem, i); summary != "" {
					err = add(i.Key, "changed", summary, detail)
				}
			}
			if err != nil {
				return err
			}
			if i.Partial && unread {
				i.Attrs[labUnread] = "1"
			}
			b, _ := json.Marshal(i.Attrs)
			if _, err := tx.ExecContext(ctx, `INSERT INTO lab_items (key, scope, name, attrs) VALUES (?, ?, ?, ?)
				ON CONFLICT(key) DO UPDATE SET scope = excluded.scope, name = excluded.name, attrs = excluded.attrs, missing = 0`, i.Key, scope, i.Name, string(b)); err != nil {
				return err
			}
		}
		for _, k := range known {
			if seen[k.Key] {
				continue
			}
			// Gone once can be a container being recreated right now.
			if k.missing == 0 {
				if _, err := tx.ExecContext(ctx, "UPDATE lab_items SET missing = 1 WHERE key = ?", k.Key); err != nil {
					return err
				}
				continue
			}
			if err := add(k.Key, "removed", k.Name+" is gone", ""); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM lab_items WHERE key = ?", k.Key); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// AddLabJob records a finished update or drill, once; isNew is false when
// it already was.
func (s *Store) AddLabJob(ctx context.Context, ref, summary, detail string, at time.Time) (isNew bool, err error) {
	res, err := s.db.ExecContext(ctx, "INSERT INTO lab_changes (at, key, kind, summary, detail, ref) VALUES (?, ?, 'job', ?, ?, ?) ON CONFLICT(ref) DO NOTHING",
		at.Unix(), ref, s.clean(summary), s.clean(detail), ref)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// LabChanges lists changes since a time, newest first.
func (s *Store) LabChanges(ctx context.Context, about string, since time.Time, limit int) ([]LabChange, error) {
	like := likeArg(about)
	return queryAll(ctx, s.db, func(r interface{ Scan(...any) error }) (LabChange, error) {
		var c LabChange
		var at int64
		err := r.Scan(&c.ID, &at, &c.Key, &c.Kind, &c.Summary, &c.Detail)
		c.At = time.Unix(at, 0)
		return c, err
	}, `SELECT id, at, key, kind, summary, detail FROM lab_changes WHERE at >= ? AND (key LIKE ? ESCAPE '\' OR summary LIKE ? ESCAPE '\')
		ORDER BY at DESC, id DESC LIMIT ?`, since.Unix(), like, like, limit)
}

// How long the lab's history is kept.
const (
	labRawFor   = 14 * 24 * time.Hour  // every sample; then one a day
	labKeepFor  = 400 * 24 * time.Hour // daily samples, incidents and changes
	labDaySecs  = 86400
	labPruneMax = 50000 // samples removed in one go, so the database isn't held for long
)

// PruneLab thins old samples to one a day and drops what is too old.
func (s *Store) PruneLab(ctx context.Context) error {
	raw, old := s.now().Add(-labRawFor).Unix()/labDaySecs*labDaySecs, s.now().Add(-labKeepFor).Unix()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{"DELETE FROM lab_samples WHERE at < ?", []any{old}},
		{`DELETE FROM lab_samples WHERE id IN (SELECT id FROM lab_samples WHERE at < ? AND id NOT IN
			(SELECT MAX(id) FROM lab_samples WHERE at < ? GROUP BY metric, at / 86400) LIMIT ?)`, []any{raw, raw, labPruneMax}},
		{"DELETE FROM lab_incidents WHERE cleared_at < ?", []any{old}},
		{"DELETE FROM lab_changes WHERE at < ?", []any{old}},
	} {
		if _, err := s.db.ExecContext(ctx, q.sql, q.args...); err != nil {
			return err
		}
	}
	return nil
}
