package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // pure Go SQLite driver, no cgo
)

// Job states.
const (
	StatusPending = "pending"
	StatusSent    = "sent"
	StatusDone    = "done"
	StatusFailed  = "failed"
)

// Errors of the store.
var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
	ErrLimit    = errors.New("too many jobs waiting")
)

// ErrNoAck is the error text of a job that was sent and never acknowledged.
const ErrNoAck = "no ack"

var migrations = []string{
	`CREATE TABLE printers (
		id TEXT PRIMARY KEY,
		settings TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE TABLE jobs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		printer TEXT NOT NULL,
		status TEXT NOT NULL,
		bytes BLOB NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		template TEXT NOT NULL DEFAULT '',
		fields TEXT NOT NULL DEFAULT '{}',
		copies INTEGER NOT NULL DEFAULT 1,
		error TEXT NOT NULL DEFAULT '',
		printer_status TEXT NOT NULL DEFAULT '[]',
		timed_out INTEGER NOT NULL DEFAULT 0,
		counter_tpl TEXT NOT NULL DEFAULT '',
		counter_val INTEGER NOT NULL DEFAULT 0,
		requeue_of INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL,
		sent_at INTEGER NOT NULL DEFAULT 0,
		finished_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX jobs_printer_status ON jobs(printer, status, id);
	CREATE TABLE templates (
		name TEXT PRIMARY KEY,
		json TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE TABLE counters (
		name TEXT PRIMARY KEY,
		last INTEGER NOT NULL
	);`,
}

// Store is the SQLite database. All access goes through one connection, so statements and
// transactions never interleave: two concurrent claims cannot get the same job.
type Store struct{ db *sql.DB }

// OpenStore opens (and migrates) the database file.
func OpenStore(path string) (*Store, error) {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Set("_txlock", "immediate")
	db, err := sql.Open("sqlite", filepath.ToSlash(path)+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	st := &Store{db: db}
	if err := st.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("database %s: %w", path, err)
	}
	return st, nil
}

// Close closes the database.
func (st *Store) Close() error { return st.db.Close() }

func (st *Store) migrate() error {
	var v int
	if err := st.db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	if v > len(migrations) {
		return fmt.Errorf("the database is newer (version %d) than this server (%d)", v, len(migrations))
	}
	for i := v; i < len(migrations); i++ {
		tx, err := st.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func unix(t time.Time) int64 { return t.Unix() }

// ---- jobs --------------------------------------------------------------------

// Job is a job without its bytes.
type Job struct {
	ID            int64             `json:"id"`
	Printer       string            `json:"printer"`
	Status        string            `json:"status"`
	Description   string            `json:"description"`
	Template      string            `json:"template"`
	Fields        map[string]string `json:"fields"`
	Copies        int               `json:"copies"`
	Error         string            `json:"error,omitempty"`
	PrinterStatus []string          `json:"printer_status"`
	Counter       int               `json:"counter,omitempty"`
	RequeueOf     int64             `json:"requeue_of,omitempty"`
	Created       string            `json:"created_at"`
	Sent          string            `json:"sent_at,omitempty"`
	Finished      string            `json:"finished_at,omitempty"`

	timedOut   bool
	counterTpl string
}

// NewJob is a job to insert.
type NewJob struct {
	Bytes       []byte
	Description string
	Template    string
	Fields      map[string]string
	Copies      int
	CounterTpl  string // template whose counter the job uses ("" = none)
	CounterVal  int
}

const jobCols = `id, printer, status, description, template, fields, copies, error, printer_status, timed_out,
	counter_tpl, counter_val, requeue_of, created_at, sent_at, finished_at`

type scanner interface{ Scan(...any) error }

func ts(v int64) string {
	if v == 0 {
		return ""
	}
	return time.Unix(v, 0).UTC().Format(time.RFC3339)
}

func scanJob(r scanner) (*Job, error) {
	var j Job
	var fields, pst string
	var timed int
	var created, sent, fin int64
	if err := r.Scan(&j.ID, &j.Printer, &j.Status, &j.Description, &j.Template, &fields, &j.Copies, &j.Error, &pst,
		&timed, &j.counterTpl, &j.Counter, &j.RequeueOf, &created, &sent, &fin); err != nil {
		return nil, err
	}
	j.Fields = map[string]string{}
	_ = json.Unmarshal([]byte(fields), &j.Fields)
	j.PrinterStatus = []string{}
	_ = json.Unmarshal([]byte(pst), &j.PrinterStatus)
	j.timedOut = timed != 0
	j.Created, j.Sent, j.Finished = ts(created), ts(sent), ts(fin)
	return &j, nil
}

// NextCounter is the number the next label of the template gets: after the last number
// that was printed (committed) and after the numbers held by jobs still waiting or sent.
func (st *Store) NextCounter(name string) (int, error) {
	return nextCounter(st.db, name)
}

type queryer interface {
	QueryRow(query string, args ...any) *sql.Row
}

func nextCounter(q queryer, name string) (int, error) {
	var committed, active int
	if err := q.QueryRow(`SELECT COALESCE(MAX(last),0) FROM counters WHERE name=?`, name).Scan(&committed); err != nil {
		return 0, err
	}
	if err := q.QueryRow(`SELECT COALESCE(MAX(counter_val),0) FROM jobs WHERE counter_tpl=? AND status IN ('pending','sent')`, name).Scan(&active); err != nil {
		return 0, err
	}
	return max(committed, active) + 1, nil
}

func pendingCount(q queryer, printer string) (int, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM jobs WHERE printer=? AND status IN ('pending','sent')`, printer).Scan(&n)
	return n, err
}

// InsertJobs adds pending jobs for the printer in one transaction. limit bounds the jobs
// waiting or sent for that printer.
func (st *Store) InsertJobs(printer string, jobs []NewJob, now time.Time, limit int) ([]int64, error) {
	tx, err := st.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if n, err := pendingCount(tx, printer); err != nil {
		return nil, err
	} else if limit > 0 && n+len(jobs) > limit {
		return nil, ErrLimit
	}
	ids := make([]int64, 0, len(jobs))
	for _, j := range jobs {
		f, _ := json.Marshal(j.Fields)
		res, err := tx.Exec(`INSERT INTO jobs (printer, status, bytes, description, template, fields, copies, counter_tpl, counter_val, created_at)
			VALUES (?,?,?,?,?,?,?,?,?,?)`, printer, StatusPending, j.Bytes, j.Description, j.Template, string(f), j.Copies,
			j.CounterTpl, j.CounterVal, unix(now))
		if err != nil {
			return nil, err
		}
		id, _ := res.LastInsertId()
		ids = append(ids, id)
	}
	return ids, tx.Commit()
}

// GetJob returns a job without its bytes.
func (st *Store) GetJob(id int64) (*Job, error) {
	j, err := scanJob(st.db.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return j, err
}

// ListJobs lists jobs, newest first. Empty printer or status mean any.
func (st *Store) ListJobs(printer, status string, limit int) ([]*Job, error) {
	rows, err := st.db.Query(`SELECT `+jobCols+` FROM jobs WHERE (?1='' OR printer=?1) AND (?2='' OR status=?2) ORDER BY id DESC LIMIT ?3`,
		printer, status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// PendingCount is the number of jobs waiting for the printer. It changes nothing.
func (st *Store) PendingCount(printer string) (int, error) {
	var n int
	err := st.db.QueryRow(`SELECT COUNT(*) FROM jobs WHERE printer=? AND status='pending'`, printer).Scan(&n)
	return n, err
}

// ClaimNext hands out the oldest pending job of the printer and marks it sent, atomically.
// It returns nil when there is none.
func (st *Store) ClaimNext(printer string, now time.Time) (*Job, []byte, error) {
	tx, err := st.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	var id int64
	var b []byte
	err = tx.QueryRow(`SELECT id, bytes FROM jobs WHERE printer=? AND status='pending' ORDER BY id LIMIT 1`, printer).Scan(&id, &b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	res, err := tx.Exec(`UPDATE jobs SET status='sent', sent_at=? WHERE id=? AND status='pending'`, unix(now), id)
	if err != nil {
		return nil, nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, nil, ErrConflict
	}
	j, err := scanJob(tx.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE id=?`, id))
	if err != nil {
		return nil, nil, err
	}
	return j, b, tx.Commit()
}

// Ack records the outcome of a sent job. A job that is already done or failed accepts the
// same outcome again (the relay retries its ack); a job that timed out without an ack
// accepts a late ack, because it may well have printed. ok commits the job's counter.
func (st *Store) Ack(id int64, ok bool, printerStatus []string, errText string, now time.Time) (*Job, error) {
	tx, err := st.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	j, err := scanJob(tx.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	switch {
	case j.Status == StatusSent, j.Status == StatusFailed && j.timedOut:
	case j.Status == StatusDone && ok, j.Status == StatusFailed && !ok:
		return j, nil // the same ack again
	default:
		return nil, ErrConflict // still pending, or the opposite outcome of a settled job
	}
	status := StatusFailed
	if ok {
		status, errText = StatusDone, ""
	}
	if printerStatus == nil {
		printerStatus = []string{}
	}
	ps, _ := json.Marshal(printerStatus)
	if _, err := tx.Exec(`UPDATE jobs SET status=?, error=?, printer_status=?, timed_out=0, finished_at=? WHERE id=?`,
		status, errText, string(ps), unix(now), id); err != nil {
		return nil, err
	}
	if ok && j.counterTpl != "" {
		if _, err := tx.Exec(`INSERT INTO counters (name, last) VALUES (?,?) ON CONFLICT(name) DO UPDATE SET last=MAX(last, excluded.last)`,
			j.counterTpl, j.Counter); err != nil {
			return nil, err
		}
	}
	j, err = scanJob(tx.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE id=?`, id))
	if err != nil {
		return nil, err
	}
	return j, tx.Commit()
}

// Requeue copies a done or failed job as a new pending job.
func (st *Store) Requeue(id int64, now time.Time, limit int) (*Job, error) {
	tx, err := st.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	j, err := scanJob(tx.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if j.Status != StatusDone && j.Status != StatusFailed {
		return nil, ErrConflict
	}
	if n, err := pendingCount(tx, j.Printer); err != nil {
		return nil, err
	} else if limit > 0 && n+1 > limit {
		return nil, ErrLimit
	}
	res, err := tx.Exec(`INSERT INTO jobs (printer, status, bytes, description, template, fields, copies, counter_tpl, counter_val, requeue_of, created_at)
		SELECT printer, 'pending', bytes, description, template, fields, copies, counter_tpl, counter_val, id, ? FROM jobs WHERE id=?`, unix(now), id)
	if err != nil {
		return nil, err
	}
	nid, _ := res.LastInsertId()
	nj, err := scanJob(tx.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE id=?`, nid))
	if err != nil {
		return nil, err
	}
	return nj, tx.Commit()
}

// DeletePending deletes a job that has not been handed out.
func (st *Store) DeletePending(id int64) error {
	res, err := st.db.Exec(`DELETE FROM jobs WHERE id=? AND status='pending'`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	if _, err := st.GetJob(id); err != nil {
		return err
	}
	return ErrConflict
}

// ExpireSent fails the jobs that were sent before cutoff and never acknowledged. They are
// not sent again (the label may have been printed). It returns how many.
func (st *Store) ExpireSent(cutoff, now time.Time) (int, error) {
	res, err := st.db.Exec(`UPDATE jobs SET status='failed', error=?, timed_out=1, finished_at=? WHERE status='sent' AND sent_at<=?`,
		ErrNoAck, unix(now), unix(cutoff))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// Prune deletes finished jobs older than cutoff.
func (st *Store) Prune(cutoff time.Time) (int, error) {
	res, err := st.db.Exec(`DELETE FROM jobs WHERE status IN ('done','failed') AND finished_at>0 AND finished_at<?`, unix(cutoff))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// ---- printers ----------------------------------------------------------------

// EnsurePrinter creates the printer profile if it does not exist.
func (st *Store) EnsurePrinter(id string, settings []byte, now time.Time) error {
	_, err := st.db.Exec(`INSERT OR IGNORE INTO printers (id, settings, updated_at) VALUES (?,?,?)`, id, string(settings), unix(now))
	return err
}

// PrinterSettings returns the stored settings JSON of a printer.
func (st *Store) PrinterSettings(id string) ([]byte, error) {
	var s string
	err := st.db.QueryRow(`SELECT settings FROM printers WHERE id=?`, id).Scan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return []byte(s), err
}

// SetPrinterSettings replaces the settings JSON of a printer.
func (st *Store) SetPrinterSettings(id string, settings []byte, now time.Time) error {
	res, err := st.db.Exec(`UPDATE printers SET settings=?, updated_at=? WHERE id=?`, string(settings), unix(now), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrNotFound
	}
	return nil
}

// ---- templates ---------------------------------------------------------------

// UserTemplates returns the stored template JSON by name.
func (st *Store) UserTemplates() (map[string][]byte, error) {
	rows, err := st.db.Query(`SELECT name, json FROM templates ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]byte{}
	for rows.Next() {
		var n, j string
		if err := rows.Scan(&n, &j); err != nil {
			return nil, err
		}
		out[n] = []byte(j)
	}
	return out, rows.Err()
}

// UserTemplate returns one stored template.
func (st *Store) UserTemplate(name string) ([]byte, error) {
	var j string
	err := st.db.QueryRow(`SELECT json FROM templates WHERE name=?`, name).Scan(&j)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return []byte(j), err
}

// PutTemplate inserts or replaces a template; maxCount bounds the number of templates.
func (st *Store) PutTemplate(name string, raw []byte, now time.Time, maxCount int) error {
	tx, err := st.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	var dummy string
	err = tx.QueryRow(`SELECT name FROM templates WHERE name=?`, name).Scan(&dummy)
	if errors.Is(err, sql.ErrNoRows) {
		if err := tx.QueryRow(`SELECT COUNT(*) FROM templates`).Scan(&n); err != nil {
			return err
		}
		if n >= maxCount {
			return ErrLimit
		}
	} else if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO templates (name, json, updated_at) VALUES (?,?,?)
		ON CONFLICT(name) DO UPDATE SET json=excluded.json, updated_at=excluded.updated_at`, name, string(raw), unix(now)); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteTemplate removes a stored template.
func (st *Store) DeleteTemplate(name string) error {
	res, err := st.db.Exec(`DELETE FROM templates WHERE name=?`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrNotFound
	}
	return nil
}
