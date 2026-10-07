package db

import (
	"errors"
	"testing"
	"time"
)

type codeErr struct{ code int }

func (e codeErr) Error() string { return "database is locked" }
func (e codeErr) Code() int     { return e.code }

func TestBusyRetriedThenSucceeds(t *testing.T) {
	attempts := 0
	err := RetryBusyWith(func() error {
		attempts++
		if attempts == 1 {
			return codeErr{5}
		}
		if attempts == 2 {
			return codeErr{261}
		}
		return nil
	}, []time.Duration{0, 0, 0})
	if err != nil || attempts != 3 {
		t.Fatalf("err=%v attempts=%d", err, attempts)
	}
}

func TestBusyRetriesBounded(t *testing.T) {
	attempts := 0
	busy := codeErr{5}
	err := RetryBusyWith(func() error { attempts++; return busy }, []time.Duration{0, 0})
	if !errors.Is(err, busy) || attempts != 3 {
		t.Fatalf("err=%v attempts=%d", err, attempts)
	}
}

func TestNonContentionNotRetried(t *testing.T) {
	attempts := 0
	corrupt := codeErr{11}
	err := RetryBusy(func() error { attempts++; return corrupt })
	if !errors.Is(err, corrupt) || attempts != 1 {
		t.Fatalf("err=%v attempts=%d", err, attempts)
	}
}

func TestOpenFileUsesWAL(t *testing.T) {
	d, err := Open(t.TempDir() + "/x.db")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var mode string
	if err := d.QueryRow("pragma journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("mode=%q err=%v", mode, err)
	}
	var fts string
	if _, err := d.Exec("create virtual table f using fts5(x)"); err != nil {
		t.Fatalf("fts5 unavailable: %v", err)
	}
	_ = fts
}

func TestISO(t *testing.T) {
	got := ISO(time.Date(2026, 9, 30, 3, 59, 0, 123456789, time.UTC))
	if got != "2026-09-30T03:59:00.123Z" {
		t.Fatal(got)
	}
}
