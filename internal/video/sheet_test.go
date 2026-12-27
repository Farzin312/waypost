package video

import (
	_ "image/jpeg"
	_ "image/png"
	"strings"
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

func TestReadTilesCountsOnlyCompletePictures(t *testing.T) {
	const tile = "P6 1 1 255\nRGB"
	for _, tail := range []string{"P6 1 1 255\nR", "bad"} {
		tiles, err := readTiles(strings.NewReader(tile+tail), 2)
		if err == nil || len(tiles) != 1 {
			t.Errorf("%q: %d complete tiles, %v", tail, len(tiles), err)
		}
	}
}
