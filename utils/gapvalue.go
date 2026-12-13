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
func GapSlot(lineDate time.Time, gaps GapDays, hasValue bool) (inactive, gapValue bool) {
	if !gaps.Contains(lineDate) {
		return false, false
	}
	return !hasValue, hasValue
}

// GapDays holds the gaps of one metering point as local calendar day numbers (yyyymmdd, From and To
// inclusive), computed once per request: the lookup runs for every quarter hour of the report.
type GapDays [][2]int

// NewGapDays converts gaps (From and To are both days, To inclusive) to day numbers.
func NewGapDays(gaps []model.DateGap) GapDays {
	if len(gaps) == 0 {
		return nil
	}
	days := make(GapDays, len(gaps))
	for i, g := range gaps {
		days[i] = [2]int{localDayNumber(time.UnixMilli(g.From)), localDayNumber(time.UnixMilli(g.To))}
	}
	return days
}

// Contains reports whether lineDate lies on a local calendar day of one of the gaps. Days are compared,
// not instants: a day of 23 or 25 hours is whole.
func (g GapDays) Contains(lineDate time.Time) bool {
	if len(g) == 0 {
		return false
	}
	day := localDayNumber(lineDate)
	for _, r := range g {
		if day >= r[0] && day <= r[1] {
			return true
		}
	}
	return false
}
