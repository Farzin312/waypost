package video

import (
	_ "image/jpeg"
	_ "image/png"
	"testing"
)

// The digits are drawn by hand, so check that each one is there and its own.
func TestSheetDigits(t *testing.T) {
	seen := map[int]rune{}
	for _, digit := range "0123456789.:" {
		dots := sheetDigits[digit]
		if other, taken := seen[dots]; taken || dots == 0 {
			t.Errorf("%q looks like %q", digit, other)
		}
		seen[dots] = digit
	}
}
