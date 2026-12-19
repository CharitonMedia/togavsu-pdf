package modkit

import (
	"fmt"
	"regexp"
	"testing"
	"time"
)

func TestNewIDIsAUUIDv7(t *testing.T) {
	re := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	a, b := NewID(now), NewID(now.Add(time.Millisecond))
	for _, id := range []string{a, b} {
		if !re.MatchString(id) || !IsID(id) {
			t.Fatalf("not a UUIDv7: %s", id)
		}
	}
	if a[:8]+a[9:13] != fmt.Sprintf("%012x", now.UnixMilli()) || b <= a {
		t.Fatalf("time order: %s %s", a, b)
	}
	for _, bad := range []string{"", "019b3c4d5e6f7a8b9c0d1e2f3a4b5c6d", "019b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6", "019B3C4D-5E6F-7A8B-9C0D-1E2F3A4B5C6D", "../../etc/passwd"} {
		if IsID(bad) {
			t.Errorf("IsID(%q)", bad)
		}
	}
}
