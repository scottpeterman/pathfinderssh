package ui

import (
	"testing"

	"github.com/scottpeterman/pathfinderssh/internal/gopyte"
)

func TestJoinCopyRows(t *testing.T) {
	rows := []gopyte.CopyRow{
		{Text: "ssh-rsa AAAA", Wrapped: true},
		{Text: "BBBB user@h", Wrapped: true},
		{Text: "ost", Wrapped: false},
		{Text: "next   ", Wrapped: false},
	}
	cases := []struct {
		name       string
		rows       []gopyte.CopyRow
		sCol, eCol int
		want       string
	}{
		{"whole wrapped line then next", rows, 0, 80, "ssh-rsa AAAABBBB user@host\r\nnext"},
		{"starts mid-row, ends mid-wrap", rows[:2], 8, 4, "AAAABBBB"},
		{"single row trims", rows[3:], 0, 80, "next"},
		{"seam space kept", []gopyte.CopyRow{{Text: "abcdefghi ", Wrapped: true}, {Text: "jk"}}, 0, 80, "abcdefghi jk"},
		{"hard breaks unchanged", []gopyte.CopyRow{{Text: "a"}, {Text: "b"}}, 0, 80, "a\r\nb"},
	}
	for _, c := range cases {
		if got := joinCopyRows(c.rows, c.sCol, c.eCol); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
