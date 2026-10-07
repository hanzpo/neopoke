// Package db opens the shared SQLite file. Several processes write it (the daemon
// and the recipes), so a busy lock is waited out instead of failing, and WAL keeps
// readers from blocking.
package db

import (
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// BusyRetryDelays are the bounded retries after busy_timeout gives up.
var BusyRetryDelays = []time.Duration{100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond}

// Open returns a handle on path (":memory:" for tests). One connection per handle:
// SQLite allows one writer anyway, and a single connection keeps an in-memory
// database shared by every store that uses the handle.
func Open(path string) (*sql.DB, error) {
	dsn := path
	if path != ":memory:" {
		dsn = "file:" + (&url.URL{Path: path}).EscapedPath()
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	dsn += sep + "_pragma=busy_timeout(5000)"
	d, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	d.SetConnMaxIdleTime(0)
	d.SetConnMaxLifetime(0)
	if path != ":memory:" {
		if err := RetryBusy(func() error { _, err := d.Exec("pragma journal_mode = wal"); return err }); err != nil {
			d.Close()
			return nil, err
		}
	} else if err := d.Ping(); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// RetryBusy retries only SQLite lock contention, with the default delays.
func RetryBusy(op func() error) error { return RetryBusyWith(op, BusyRetryDelays) }

// RetryBusyWith retries op while it fails with SQLITE_BUSY (any extended code),
// sleeping delays[i] before attempt i+1. Other errors return at once.
func RetryBusyWith(op func() error, delays []time.Duration) error {
	for attempt := 0; ; attempt++ {
		err := op()
		if err == nil || !IsBusy(err) || attempt >= len(delays) {
			return err
		}
		time.Sleep(delays[attempt])
	}
}

// BusyError lets tests (and callers) fake a SQLite result code.
type BusyError interface{ Code() int }

// IsBusy reports whether err is SQLITE_BUSY or one of its extended codes.
func IsBusy(err error) bool {
	var se *sqlite.Error
	if errors.As(err, &se) {
		return se.Code()&0xff == sqlite3.SQLITE_BUSY
	}
	var be BusyError
	if errors.As(err, &be) {
		return be.Code()&0xff == sqlite3.SQLITE_BUSY
	}
	return false
}

// Now is SQLite's strftime('%Y-%m-%dT%H:%M:%fZ','now') in Go, the format every
// timestamp column uses.
func Now() string { return ISO(time.Now()) }

// ISO formats t like JavaScript's Date.toISOString(): UTC with milliseconds.
func ISO(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// NullString turns "" into SQL NULL.
func NullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Ptr returns a pointer to v (for nullable columns and JSON fields).
func Ptr[T any](v T) *T { return &v }
