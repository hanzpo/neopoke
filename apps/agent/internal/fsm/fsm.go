// Package fsm keeps a row's state to the moves its machine allows. A move is one
// conditional update (where state is one the move may leave), so two writers racing
// can't both win, and every move that happens is logged with its reason.
package fsm

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// Machine lists, for each state, the states it may move to.
type Machine struct {
	Table string
	// Column holds the state; Stamp, when set, is a column set to now on every move.
	Column, Stamp string
	Moves         map[string][]string
	// Log is the table moves are written to (subject, from_state, to_state, note, at).
	Log string
}

// ErrMove is a move the machine doesn't allow from the row's current state.
type ErrMove struct{ From, To string }

func (e ErrMove) Error() string { return fmt.Sprintf("can't go from %s to %s", e.From, e.To) }

// Can is whether to is reachable from from in one move.
func (m Machine) Can(from, to string) bool { return slices.Contains(m.Moves[from], to) }

// From are the states that may move to to.
func (m Machine) From(to string) []string {
	var out []string
	for from, tos := range m.Moves {
		if slices.Contains(tos, to) {
			out = append(out, from)
		}
	}
	slices.Sort(out)
	return out
}

// States are every state the machine names.
func (m Machine) States() []string {
	seen := map[string]bool{}
	for from, tos := range m.Moves {
		seen[from] = true
		for _, t := range tos {
			seen[t] = true
		}
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

// Schema is the move log's DDL.
func (m Machine) Schema() string {
	return fmt.Sprintf(`create table if not exists %s (
		id integer primary key,
		subject integer not null,
		from_state text not null,
		to_state text not null,
		note text not null default '',
		at text not null default (strftime('%%Y-%%m-%%dT%%H:%%M:%%fZ','now'))
	);
	create index if not exists %s_subject on %s (subject, id)`, m.Log, m.Log, m.Log)
}

// Exec is what Move needs: a *sql.DB or a *sql.Tx.
type Exec interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

// Move takes row id to state to, setting the extra columns with it. It fails with
// ErrMove when the row's state can't move there, and with sql.ErrNoRows when there's
// no such row. A move to the state the row is already in is allowed only when the
// machine lists it.
func (m Machine) Move(x Exec, id int64, to, note string, set map[string]any) (from string, err error) {
	if err := x.QueryRow(fmt.Sprintf("select %s from %s where id = ?", m.Column, m.Table), id).Scan(&from); err != nil {
		return "", err
	}
	if !m.Can(from, to) {
		return from, ErrMove{from, to}
	}
	cols := []string{m.Column + " = ?"}
	args := []any{to}
	if m.Stamp != "" {
		cols = append(cols, m.Stamp+" = strftime('%Y-%m-%dT%H:%M:%fZ','now')")
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		cols = append(cols, k+" = ?")
		args = append(args, set[k])
	}
	args = append(args, id, from)
	r, err := x.Exec(fmt.Sprintf("update %s set %s where id = ? and %s = ?", m.Table, strings.Join(cols, ", "), m.Column), args...)
	if err != nil {
		return from, err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		// Someone moved it between the read and the write; report what it is now.
		var now string
		x.QueryRow(fmt.Sprintf("select %s from %s where id = ?", m.Column, m.Table), id).Scan(&now)
		return now, ErrMove{now, to}
	}
	if m.Log != "" && from != to {
		if _, err := x.Exec(fmt.Sprintf("insert into %s (subject, from_state, to_state, note) values (?, ?, ?, ?)", m.Log), id, from, to, note); err != nil {
			return from, err
		}
	}
	return from, nil
}

// Check fails when the machine names a move to a state it never defines moves from
// and that isn't listed as terminal, so a typo can't strand a row.
func (m Machine) Check(terminal ...string) error {
	for _, s := range m.States() {
		if _, ok := m.Moves[s]; !ok && !slices.Contains(terminal, s) {
			return fmt.Errorf("%s: state %q has no moves and isn't terminal", m.Table, s)
		}
	}
	return nil
}

// Path is the shortest run of moves from from to to, avoiding the states in skip, or
// nil when there's none. The result starts after from and ends with to.
func (m Machine) Path(from, to string, skip ...string) []string {
	if from == to {
		return []string{}
	}
	prev := map[string]string{from: ""}
	queue := []string{from}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		for _, n := range m.Moves[s] {
			if _, seen := prev[n]; seen || slices.Contains(skip, n) {
				continue
			}
			prev[n] = s
			if n == to {
				var out []string
				for at := to; at != from; at = prev[at] {
					out = append([]string{at}, out...)
				}
				return out
			}
			queue = append(queue, n)
		}
	}
	return nil
}
