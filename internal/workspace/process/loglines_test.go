package process

import (
	"reflect"
	"strings"
	"testing"
)

func TestReadLogLinesMatchesSplitLinesSemantics(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{name: "empty", content: ""},
		{name: "single no newline", content: "one"},
		{name: "single trailing newline", content: "one\n"},
		{name: "blank lines preserved", content: "one\n\nthree\n\n"},
		{name: "only newline", content: "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lines, total, err := readLogLines(strings.NewReader(tc.content), 0, 100)
			if err != nil {
				t.Fatal(err)
			}
			want := splitLines(tc.content)
			if len(want) == 0 {
				if total != 0 || lines != nil {
					t.Fatalf("empty content returned lines=%#v total=%d", lines, total)
				}
			} else if total != len(want) || !reflect.DeepEqual(lines, want) {
				t.Fatalf("lines=%q total=%d, want %q total=%d", lines, total, want, len(want))
			}
			if len(want) > 1 {
				part, partTotal, err := readLogLines(strings.NewReader(tc.content), 1, 1)
				if err != nil {
					t.Fatal(err)
				}
				if partTotal != len(want) || !reflect.DeepEqual(part, want[1:2]) {
					t.Fatalf("paged=%q total=%d, want %q total=%d", part, partTotal, want[1:2], len(want))
				}
			}
		})
	}
}
