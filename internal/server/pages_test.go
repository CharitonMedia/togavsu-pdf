package server

import "testing"

// The page size labels: decimal bytes, kilobytes and megabytes, one decimal for KB
// and MB. A small PDF reads whole bytes instead of "0.0 MB", and a kilobyte count
// that would round up to a full megabyte is shown as megabytes, never "1000.0 KB".
func TestSizeLabel(t *testing.T) {
	cases := []struct {
		n    int64
		want string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{999, "999 B"},
		{1000, "1.0 KB"},
		{1536, "1.5 KB"},
		{999949, "999.9 KB"},
		{999950, "1.0 MB"},
		{1000000, "1.0 MB"},
		{1234567, "1.2 MB"},
	}
	for _, c := range cases {
		if got := sizeLabel(c.n); got != c.want {
			t.Errorf("sizeLabel(%d) = %q, want %q", c.n, got, c.want)
		}
	}
}
