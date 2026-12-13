package utils

import (
	"time"

	"at.ourproject/energystore/model"
)

// SlotQuality reports whether one metering point (width 3 for consumers, 2 for producers) has a
// value (quality not L0) and an L3 value in the line. The import grows the arrays only up to the
// highest index written, so they may end inside the block: a missing value is L0, a value without
// quality counts as L1.
func SlotQuality(values []float64, qovs []int, idx, width int) (hasValue, hasL3 bool) {
	for k := idx * width; k < idx*width+width; k++ {
		if k >= len(values) {
			break
		}
		q := 1
		if k < len(qovs) {
			q = qovs[k]
		}
		hasValue = hasValue || q != 0
		hasL3 = hasL3 || q == 3
	}
	return hasValue, hasL3
}

// GapValue reports whether one metering point (width 3 for consumers, 2 for producers) has a value in
// the line that counts inside a supply gap: a slot with a quality other than L0 and a value other than 0.
// Zeros count as no value there (decision 13.12.): the Excel import writes an empty cell as an L1 zero,
// which would otherwise mark every correct gap of such a file. A missing quality counts as L1, as in
// SlotQuality.
func GapValue(values []float64, qovs []int, idx, width int) bool {
	for k := idx * width; k < idx*width+width && k < len(values); k++ {
		q := 1
		if k < len(qovs) {
			q = qovs[k]
		}
		if q != 0 && values[k] != 0 {
			return true
		}
	}
	return false
}

// GapSlot says how a quarter hour inside the active window is treated (platform#310): in a gap without
// a value it counts like outside the window (inactive); in a gap WITH a value the gap never hides it
// (gapValue): it counts like a normal active quarter hour and is reported for clarification. Outside
// every gap both are false.
// hasValue is GapValue of the metering point in the line.
func GapSlot(lineDate time.Time, gaps []model.DateGap, hasValue bool) (inactive, gapValue bool) {
	if !IsLineDateInGap(lineDate, gaps) {
		return false, false
	}
	return !hasValue, hasValue
}
