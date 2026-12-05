package store

import (
	"context"
	"database/sql"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

type Sample struct {
	At    time.Time
	Load  string
	Watts float64
	Volts float64
	Amps  float64
}

type Point struct {
	At    int64   `json:"t"`
	Load  string  `json:"load"`
	Watts float64 `json:"w"`
}

type Energy struct {
	Day  string  `json:"day"`
	Load string  `json:"load"`
	KWh  float64 `json:"kwh"`
}

type Segment struct {
	Source string `json:"source"`
	From   int64  `json:"from"`
	To     int64  `json:"to"`
}

type Event struct {
	At     int64  `json:"t"`
	Kind   string `json:"kind"`
	Load   string `json:"load,omitempty"`
	Detail string `json:"detail"`
}

const schema = `
PRAGMA journal_mode=WAL;
PRAGMA synchronous=NORMAL;
CREATE TABLE IF NOT EXISTS samples (ts INTEGER NOT NULL, load TEXT NOT NULL, w REAL NOT NULL, v REAL NOT NULL, a REAL NOT NULL, PRIMARY KEY (load, ts)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS samples_ts ON samples(ts);
CREATE TABLE IF NOT EXISTS sources (ts INTEGER PRIMARY KEY, source TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS events (id INTEGER PRIMARY KEY, ts INTEGER NOT NULL, kind TEXT NOT NULL, load TEXT NOT NULL DEFAULT '', detail TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS events_ts ON events(ts);
`

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) AddSamples(ctx context.Context, samples []Sample) error {
	if len(samples) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO samples (ts, load, w, v, a) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, x := range samples {
		if _, err := stmt.ExecContext(ctx, x.At.Unix(), x.Load, x.Watts, x.Volts, x.Amps); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) AddSource(ctx context.Context, at time.Time, source string) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO sources (ts, source) VALUES (?, ?)`, at.Unix(), source)
	return err
}

func (s *Store) LastSource(ctx context.Context) (string, time.Time, error) {
	var src string
	var ts int64
	err := s.db.QueryRowContext(ctx, `SELECT source, ts FROM sources ORDER BY ts DESC LIMIT 1`).Scan(&src, &ts)
	if err == sql.ErrNoRows {
		return "", time.Time{}, nil
	}
	return src, time.Unix(ts, 0), err
}

func (s *Store) AddEvent(ctx context.Context, e Event) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO events (ts, kind, load, detail) VALUES (?, ?, ?, ?)`, e.At, e.Kind, e.Load, e.Detail)
	return err
}

func (s *Store) Series(ctx context.Context, since time.Time, bucket time.Duration) ([]Point, error) {
	b := int64(bucket.Seconds())
	if b < 60 {
		b = 60
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT (ts / ?) * ? AS bucket, load, AVG(w)
		FROM samples WHERE ts >= ?
		GROUP BY bucket, load ORDER BY bucket, load`, b, b, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Point{}
	for rows.Next() {
		var p Point
		if err := rows.Scan(&p.At, &p.Load, &p.Watts); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) Energy(ctx context.Context, since time.Time, loc *time.Location) ([]Energy, error) {
	_, offset := since.In(loc).Zone()
	rows, err := s.db.QueryContext(ctx, `
		SELECT date(ts + ?, 'unixepoch') AS day, load, SUM(w) / 60.0 / 1000.0
		FROM samples WHERE ts >= ?
		GROUP BY day, load ORDER BY day, load`, offset, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Energy{}
	for rows.Next() {
		var e Energy
		if err := rows.Scan(&e.Day, &e.Load, &e.KWh); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) Sources(ctx context.Context, since, until time.Time) ([]Segment, error) {
	var first string
	err := s.db.QueryRowContext(ctx, `SELECT source FROM sources WHERE ts < ? ORDER BY ts DESC LIMIT 1`, since.Unix()).Scan(&first)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT ts, source FROM sources WHERE ts >= ? AND ts <= ? ORDER BY ts`, since.Unix(), until.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Segment{}
	cur, from := first, since.Unix()
	for rows.Next() {
		var ts int64
		var src string
		if err := rows.Scan(&ts, &src); err != nil {
			return nil, err
		}
		if src == cur {
			continue
		}
		if cur != "" && ts > from {
			out = append(out, Segment{Source: cur, From: from, To: ts})
		}
		cur, from = src, ts
	}
	if cur != "" && until.Unix() > from {
		out = append(out, Segment{Source: cur, From: from, To: until.Unix()})
	}
	return out, rows.Err()
}

func (s *Store) Events(ctx context.Context, limit int) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT ts, kind, load, detail FROM events ORDER BY ts DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.At, &e.Kind, &e.Load, &e.Detail); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) Prune(ctx context.Context, before time.Time) error {
	for _, q := range []string{
		`DELETE FROM samples WHERE ts < ?`,
		`DELETE FROM events WHERE ts < ?`,
		`DELETE FROM sources WHERE ts < (SELECT COALESCE(MAX(ts), 0) FROM sources WHERE ts < ?)`,
	} {
		if _, err := s.db.ExecContext(ctx, q, before.Unix()); err != nil {
			return err
		}
	}
	return nil
}
