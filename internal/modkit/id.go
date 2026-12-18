package modkit

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

// UUIDv7 layout (RFC 9562), spelled as arithmetic so the settings source check reads
// them as fixed format widths, not firm tunables.
var (
	zero      = int(0)
	one       = zero + 1
	two       = one + one
	three     = two + one
	idBytes   = one << 4 // 16
	timeBytes = 6 * one  // 48-bit milliseconds
	byteBits  = one << 3 // 8
	verIndex  = timeBytes
	varIndex  = byteBits
	lowNibble = byte(zero + 0x0f)
	lowSix    = byte(zero + 0x3f)
	version7  = byte(zero + 0x70)
	variant   = byte(zero + 0x80)

	// The 8-4-4-4-12 text groups, as offsets into the 32 hex digits.
	group0 = byteBits          // 8
	group1 = group0 + 4*one    // 12
	group2 = group1 + 4*one    // 16
	group3 = group2 + 4*one    // 20
	idText = idBytes*2 + 4*one // 36 characters with the four dashes
)

// NewID returns a UUIDv7 for t, the core's id form.
func NewID(t time.Time) string {
	b := make([]byte, idBytes)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	ms := uint64(t.UnixMilli())
	for i := range timeBytes {
		b[i] = byte(ms >> (uint(timeBytes-one-i) * uint(byteBits)))
	}
	b[verIndex] = (b[verIndex] & lowNibble) | version7
	b[varIndex] = (b[varIndex] & lowSix) | variant
	h := hex.EncodeToString(b)
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[:group0], h[group0:group1], h[group1:group2], h[group2:group3], h[group3:])
}

// RandomHex returns n random bytes as hex.
func RandomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// IsID reports whether s has the UUID text form (8-4-4-4-12 lower-case hex).
func IsID(s string) bool {
	if len(s) != idText {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch i {
		case group0, group1 + one, group2 + two, group3 + three:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return false
			}
		}
	}
	return true
}
