package orchestration

import (
	"fmt"
	"strings"
	"testing"
)

func TestLimitedPathList(t *testing.T) {
	paths := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("file-%02d.txt", i+1)
		}
		return out
	}
	cases := []struct {
		name  string
		paths []string
		want  string
	}{
		{
			name:  "3 files",
			paths: paths(3),
			want:  strings.Join(paths(3), ", "),
		},
		{
			name:  "10 files",
			paths: paths(10),
			want:  strings.Join(paths(10), ", "),
		},
		{
			name:  "11 files",
			paths: paths(11),
			want:  strings.Join(paths(11)[:10], ", ") + ", and 1 more",
		},
		{
			name:  "676 files",
			paths: paths(676),
			want:  strings.Join(paths(676)[:10], ", ") + ", and 666 more",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := limitedPathList(tc.paths); got != tc.want {
				t.Fatalf("limitedPathList(%d files) = %q, want %q", len(tc.paths), got, tc.want)
			}
		})
	}
}
