// internal/gopyte/cell_ops.go
// In-row edits (ICH, DCH, ECH, EL, ED) that keep Chars, Attrs and Widths in
// step.
//
// NativeScreen's versions predate the width grid: they shift or blank the
// rune slice only. After any of them runs on a row that held a double-width
// glyph, Widths still describes the old layout, and the damage shows up
// later and somewhere else:
//
//   - a cell erased by EL keeps width 0, so renderRow emits ContinuationRune
//     for it and whatever is drawn there next renders blank;
//   - drawing a narrow char into a stale width-0 cell sends clearCellAt to
//     blank the cell to its LEFT -- the character just drawn -- which is the
//     "every other character vanishes after a CJK line was cleared" symptom;
//   - DCH shifts runes left under a width grid that does not move, so every
//     glyph after the deleted one sits on the wrong width entry (readline
//     backspacing through CJK), and attributes do not shift either, so
//     colours stay behind while text moves.
//
// anytermqt avoids this class of bug structurally: a Cell carries ch, attrs
// and the continuation flag together, so any copy moves all three. Here the
// three are parallel slices on the store Row, so every edit below moves all
// three explicitly, then repairs any glyph the edit cut in half.
//
// These override NativeScreen's promoted methods for HistoryScreen, and so
// for WideCharScreen, which embeds it. The Stream reaches them through the
// listener interface, so no dispatch change is needed. They run under the
// caller's feed lock like every other VT handler.
package gopyte

// rowLen is the usable length of live row y across all three slices. They
// are the same length in steady state; min() keeps a row that lags a resize
// by one beat from indexing past the end of any of them.
func (h *HistoryScreen) rowLen(y int) int {
	if y < 0 || y >= len(h.buffer) || y >= len(h.attrs) || y >= len(h.cellWidths) {
		return 0
	}
	return min(len(h.buffer[y]), len(h.attrs[y]), len(h.cellWidths[y]), h.columns)
}

// setWrapped sets the soft-wrap flag on live row y.
func (h *HistoryScreen) setWrapped(y int, v bool) {
	if r := h.store.Line(y); r != nil {
		r.Wrapped = v
	}
}

func (h *HistoryScreen) blankCell(y, x int) {
	h.buffer[y][x] = ' '
	h.attrs[y][x] = DefaultAttributes()
	h.cellWidths[y][x] = 1
}

// blankSpan blanks [from, to) on row y, clamped to the row.
func (h *HistoryScreen) blankSpan(y, from, to int) {
	n := h.rowLen(y)
	from = max(from, 0)
	to = min(to, n)
	for x := from; x < to; x++ {
		h.blankCell(y, x)
	}
	// Blanking the last column ends any soft wrap: the row no longer
	// carries content up to the edge.
	if from < to && to == n {
		h.setWrapped(y, false)
	}
}

// repairWide blanks any half of a double-width glyph whose other half is no
// longer where it should be, checking cells [from, to) on row y. A width-2
// cell must be followed by a width-0 cell, and a width-0 cell must follow a
// width-2 cell; anything else is a fragment, and fragments render as a glyph
// overspilling onto an unrelated cell or as a gap that swallows text.
//
// Left to right is sufficient: blanking a broken lead makes its old
// continuation fail the check on the very next iteration.
func (h *HistoryScreen) repairWide(y, from, to int) {
	n := h.rowLen(y)
	from = max(from, 0)
	to = min(to, n)
	w := h.cellWidths[y]
	for x := from; x < to; x++ {
		switch w[x] {
		case 0:
			if x == 0 || w[x-1] != 2 {
				h.blankCell(y, x)
			}
		case 2:
			if x+1 >= n || w[x+1] != 0 {
				h.blankCell(y, x)
			}
		}
	}
}

// liveRow reports the cursor row if it is addressable. Every edit snaps to
// the live screen first: while scrollback is being viewed, buffer/attrs/
// cellWidths alias HISTORY rows, and editing them would rewrite scrollback.
func (h *HistoryScreen) liveRow() (int, bool) {
	h.snapToLive()
	y := h.cursor.Y
	return y, h.rowLen(y) > 0
}

// InsertCharacters (ICH) opens count blank cells at the cursor, pushing the
// rest of the row right; cells pushed past the margin are lost.
func (h *HistoryScreen) InsertCharacters(count int) {
	y, ok := h.liveRow()
	if !ok {
		return
	}
	n := h.rowLen(y)
	x := h.cursor.X
	if x < 0 || x >= n {
		return
	}
	count = min(max(count, 1), n-x)

	copy(h.buffer[y][x+count:n], h.buffer[y][x:n-count])
	copy(h.attrs[y][x+count:n], h.attrs[y][x:n-count])
	copy(h.cellWidths[y][x+count:n], h.cellWidths[y][x:n-count])
	h.blankSpan(y, x, x+count)
	// Whatever overflowed was pushed off the edge; the row ends where it
	// ends now, not on the next row.
	h.setWrapped(y, false)

	h.repairWide(y, 0, n)
	h.store.Touch()
}

// DeleteCharacters (DCH) removes count cells at the cursor, pulling the rest
// of the row left and filling the right margin with blanks.
func (h *HistoryScreen) DeleteCharacters(count int) {
	y, ok := h.liveRow()
	if !ok {
		return
	}
	n := h.rowLen(y)
	x := h.cursor.X
	if x < 0 || x >= n {
		return
	}
	count = min(max(count, 1), n-x)

	copy(h.buffer[y][x:n-count], h.buffer[y][x+count:n])
	copy(h.attrs[y][x:n-count], h.attrs[y][x+count:n])
	copy(h.cellWidths[y][x:n-count], h.cellWidths[y][x+count:n])
	h.blankSpan(y, n-count, n)

	h.repairWide(y, 0, n)
	h.store.Touch()
}

// EraseCharacters (ECH) blanks count cells from the cursor without moving
// anything.
func (h *HistoryScreen) EraseCharacters(count int) {
	y, ok := h.liveRow()
	if !ok {
		return
	}
	x := h.cursor.X
	h.blankSpan(y, x, x+max(count, 1))
	h.repairWide(y, 0, h.rowLen(y))
	h.store.Touch()
}

// EraseInLine (EL): 0 cursor to end, 1 start to cursor inclusive, 2 whole row.
func (h *HistoryScreen) EraseInLine(how int, private bool) {
	y, ok := h.liveRow()
	if !ok {
		return
	}
	h.eraseInRow(y, how)
	h.store.Touch()
}

func (h *HistoryScreen) eraseInRow(y, how int) {
	n := h.rowLen(y)
	switch how {
	case 0:
		h.blankSpan(y, h.cursor.X, n)
	case 1:
		h.blankSpan(y, 0, h.cursor.X+1)
	case 2:
		h.blankSpan(y, 0, n)
	default:
		return
	}
	h.repairWide(y, 0, n)
}

// EraseInDisplay (ED): 0 cursor to end, 1 start to cursor, 2 and 3 the whole
// screen. 3 clears the visible screen only, as before; scrollback is not
// touched.
func (h *HistoryScreen) EraseInDisplay(how int) {
	h.snapToLive()
	cy := h.cursor.Y
	switch how {
	case 0:
		h.eraseInRow(cy, 0)
		for y := cy + 1; y < len(h.buffer); y++ {
			h.blankSpan(y, 0, h.rowLen(y))
		}
	case 1:
		h.eraseInRow(cy, 1)
		for y := 0; y < cy && y < len(h.buffer); y++ {
			h.blankSpan(y, 0, h.rowLen(y))
		}
	case 2, 3:
		for y := 0; y < len(h.buffer); y++ {
			h.blankSpan(y, 0, h.rowLen(y))
		}
	default:
		return
	}
	h.store.Touch()
}
