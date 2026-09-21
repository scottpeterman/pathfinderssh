// internal/gopyte/softwrap_test.go
// Row.Wrapped: set by autowrap, cleared by an explicit last-column write or
// any erase of the last column, carried into scrollback by value.
package gopyte

import "testing"

func copyRows(w *WideCharScreen) []CopyRow {
	return w.GetCopyRowsInRange(0, w.HistoryScreen.Store().Scrollback()+w.lines)
}

// joined mirrors the UI's join for whole rows.
func joined(rows []CopyRow) string {
	out := ""
	for i, r := range rows {
		out += r.Text
		if i < len(rows)-1 && !r.Wrapped {
			out += "\n"
		}
	}
	return out
}

func TestAutowrapMarksRow(t *testing.T) {
	w := feedWide(t, 20, "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQC7 user@host", "\r\n", "next")
	rows := copyRows(w)
	if !rows[0].Wrapped || !rows[1].Wrapped || rows[2].Wrapped {
		t.Fatalf("wrapped flags = %v %v %v, want true true false", rows[0].Wrapped, rows[1].Wrapped, rows[2].Wrapped)
	}
	got := joined(rows[:4])
	want := "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQC7 user@host\nnext"
	if got != want {
		t.Fatalf("joined = %q, want %q", got, want)
	}
}

func TestSpaceAtWrapSeamIsKept(t *testing.T) {
	// "abcdefghi " fills row 0 with the space in the last column.
	w := feedWide(t, 10, "abcdefghi jk")
	if got := joined(copyRows(w)[:2]); got != "abcdefghi jk" {
		t.Fatalf("joined = %q", got)
	}
}

func TestExactlyFullRowIsAHardBreak(t *testing.T) {
	// Pending wrap then CR LF: nothing overflowed, so no join.
	w := feedWide(t, 10, "0123456789", "\r\n", "abc")
	if copyRows(w)[0].Wrapped {
		t.Fatal("row that exactly filled the width was marked wrapped")
	}
}

func TestWrapSurvivesScrollIntoHistory(t *testing.T) {
	w := feedWide(t, 10, "aaaaaaaaaabbbbb\r\n")
	for i := 0; i < 8; i++ {
		NewStream(w, false).Feed("x\r\n")
	}
	if w.HistoryScreen.Store().Scrollback() < 2 {
		t.Fatal("test did not push rows into scrollback")
	}
	if got := joined(copyRows(w)[:2]); got != "aaaaaaaaaabbbbb" {
		t.Fatalf("joined = %q", got)
	}
}

func TestEraseClearsWrap(t *testing.T) {
	w := feedWide(t, 10, "aaaaaaaaaabbb", "\x1b[A\r", "\x1b[2K")
	if copyRows(w)[0].Wrapped {
		t.Fatal("EL 2 left the row marked wrapped")
	}
}

func TestRewriteToLastColumnUnwraps(t *testing.T) {
	// readline redraws a wrapped line in place; the rewrite reaches the last
	// column without overflowing, then CR LF ends the line.
	w := feedWide(t, 10, "aaaaaaaaaabbb", "\x1b[A\r", "cccccccccc", "\r\n")
	if copyRows(w)[0].Wrapped {
		t.Fatal("explicit write to the last column did not clear the wrap")
	}
}
