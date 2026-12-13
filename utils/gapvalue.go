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

// GapSlot says how a quarter hour inside the active window is treated (platform#310): in a gap without
// a value it counts like outside the window (inactive); in a gap WITH a value the gap never hides it
// (gapValue): it counts like a normal active quarter hour and is reported for clarification. Outside
// every gap both are false.
func GapSlot(lineDate time.Time, gaps []model.DateGap, hasValue bool) (inactive, gapValue bool) {
	if !IsLineDateInGap(lineDate, gaps) {
		return false, false
	}
	return !hasValue, hasValue
}
