package video

import "testing"

func TestParseFrameRange(t *testing.T) {
	for value, want := range map[string]FrameRange{
		"0-0": {0, 0}, "0-95": {0, 95}, "7-9": {7, 9}, "007-9": {7, 9}, "2147483600-2147483647": {2147483600, 2147483647},
	} {
		if got, err := ParseFrameRange(value); err != nil || *got != want {
			t.Errorf("%q gives %v, %v", value, got, err)
		}
	}
	for _, value := range []string{
		"", "-", "5", "5-", "-5", "-1-5", "1--5", "1-2-3", "+1-2", "1-+2", " 1-2", "1-2 ", "1 - 2", "1.0-2", "1-2.5", "1e1-12",
		"0x1-0x2", "1_0-1_2", "a-b", "NaN-NaN", "1:2", "1–2", "١-٢", "0-2147483648", "0-99999999999999999999",
		"1-0", "95-0", "0-96", "4-100", "0-2147483647",
	} {
		if got, err := ParseFrameRange(value); err == nil || got != nil {
			t.Errorf("%q accepted as %v", value, got)
		}
	}
}

func TestInvalidSourceSheetRangesAreRefusedBeforeDecode(t *testing.T) {
	for _, span := range []FrameRange{{-1, 0}, {1, 0}, {0, sheetMost}} {
		target := new(sheetTarget)
		if _, err := target.writeSourceSheet(nil, 0, make([]float64, sheetMost+1), SheetOptions{Frames: &span}, &FrameCounts{}); err == nil {
			t.Errorf("accepted invalid range %v", span)
		}
	}
}
