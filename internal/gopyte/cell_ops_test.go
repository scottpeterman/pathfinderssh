// internal/gopyte/cell_ops_test.go
// The width grid must survive every in-row edit. Each case writes wide glyphs,
// applies one edit sequence, and checks both the invariant (no fragment of a
// wide glyph anywhere) and what a following narrow write looks like -- the
// second half is where the old behaviour actually hurt.
package gopyte

import (
	"strings"
	"testing"
)

func feedWide(t *testing.T, cols int, seq ...string) *WideCharScreen {
	t.Helper()
	w := NewWideCharScreen(cols, 5, 100)
	st := NewStream(w, false)
	for _, s := range seq {
		st.Feed(s)
	}
	return w
}

// assertWidthsSound fails on any width-0 cell not preceded by a width-2 cell,
// or any width-2 cell not followed by a width-0 cell.
func assertWidthsSound(t *testing.T, w *WideCharScreen, y int) {
	t.Helper()
	ws := w.cellWidths[y]
	for x, v := range ws {
		switch v {
		case 0:
			if x == 0 || ws[x-1] != 2 {
				t.Fatalf("row %d col %d: orphan continuation; widths=%v", y, x, ws)
			}
		case 2:
			if x+1 >= len(ws) || ws[x+1] != 0 {
				t.Fatalf("row %d col %d: wide lead without continuation; widths=%v", y, x, ws)
			}
		}
	}
}

func row0(w *WideCharScreen) string {
	chars, widths := w.screenRow(0)
	return strings.TrimRight(collapse(renderRow(chars, widths)), " ")
}

// collapse drops continuation markers so assertions read as text.
func collapse(s string) string {
	return strings.ReplaceAll(s, string(ContinuationRune), "")
}

// assertAllNarrow fails unless cols [0,n) of row y are width 1.
func assertAllNarrow(t *testing.T, w *WideCharScreen, y, n int) {
	t.Helper()
	for x := 0; x < n; x++ {
		if w.cellWidths[y][x] != 1 {
			t.Fatalf("row %d col %d: width %d after erase; widths=%v", y, x, w.cellWidths[y][x], w.cellWidths[y][:n])
		}
	}
}

func TestELResetsWidths(t *testing.T) {
	// Before: erased cells kept 2/0, so copy, find and the cursor treated
	// blanks as halves of glyphs that were no longer there.
	w := feedWide(t, 20, "漢字漢字", "\r", "\x1b[K")
	assertAllNarrow(t, w, 0, 8)
	w2 := feedWide(t, 20, "漢字漢字", "\x1b[2K", "\r", "abcd")
	assertWidthsSound(t, w2, 0)
	if got := row0(w2); got != "abcd" {
		t.Fatalf("row = %q, want %q", got, "abcd")
	}
}

func TestED2ResetsWidths(t *testing.T) {
	w := feedWide(t, 20, "漢字漢字", "\x1b[2J")
	assertAllNarrow(t, w, 0, 8)
}

func TestDCHShiftsWidthsWithText(t *testing.T) {
	// "a漢b": delete 'a', the wide glyph and 'b' move left together.
	w := feedWide(t, 20, "a漢b", "\r", "\x1b[P")
	assertWidthsSound(t, w, 0)
	if got := row0(w); got != "漢b" {
		t.Fatalf("row = %q, want %q", got, "漢b")
	}
	if w.cellWidths[0][0] != 2 || w.cellWidths[0][1] != 0 || w.cellWidths[0][2] != 1 {
		t.Fatalf("widths = %v", w.cellWidths[0][:4])
	}
}

func TestDCHThroughHalfAWideGlyphBlanksTheRest(t *testing.T) {
	// Deleting the left half leaves no fragment behind.
	w := feedWide(t, 20, "a漢b", "\r\x1b[C", "\x1b[P")
	assertWidthsSound(t, w, 0)
	if got := row0(w); got != "a b" {
		t.Fatalf("row = %q, want %q", got, "a b")
	}
}

func TestICHShiftsWidthsWithText(t *testing.T) {
	w := feedWide(t, 20, "漢b", "\r", "\x1b[2@")
	assertWidthsSound(t, w, 0)
	if got := row0(w); got != "  漢b" {
		t.Fatalf("row = %q, want %q", got, "  漢b")
	}
}

func TestICHPushingWideGlyphOffTheMargin(t *testing.T) {
	// A wide glyph straddling the right margin after the shift is removed
	// whole, not left as a lead with no continuation.
	w := feedWide(t, 6, "abcd漢", "\r", "\x1b[1@")
	assertWidthsSound(t, w, 0)
	if got := row0(w); got != " abcd" {
		t.Fatalf("row = %q, want %q", got, " abcd")
	}
}

func TestECHOnRightHalfBlanksLeftHalf(t *testing.T) {
	w := feedWide(t, 20, "漢x", "\r\x1b[C", "\x1b[X")
	assertWidthsSound(t, w, 0)
	if got := row0(w); got != "  x" {
		t.Fatalf("row = %q, want %q", got, "  x")
	}
}

func TestWideOverLeftHalfOfWide(t *testing.T) {
	// Writing a wide glyph one column into another orphans the old
	// continuation at x+2; it must come out blank.
	w := feedWide(t, 20, "漢字", "\r\x1b[C", "字")
	assertWidthsSound(t, w, 0)
}

func TestDCHShiftsAttributes(t *testing.T) {
	// Red 'b' after plain 'a': delete 'a', the red must move with the 'b'.
	w := feedWide(t, 20, "a\x1b[31mb\x1b[0m", "\r", "\x1b[P")
	if w.attrs[0][0].Fg != "red" {
		t.Fatalf("col 0 fg = %q, want red", w.attrs[0][0].Fg)
	}
}
