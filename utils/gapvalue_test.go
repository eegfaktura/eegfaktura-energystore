package utils

import (
	"testing"
	"time"

	"at.ourproject/energystore/model"
	"github.com/stretchr/testify/assert"
)

func TestGapSlot(t *testing.T) {
	day := time.Date(2026, 6, 2, 0, 0, 0, 0, time.Local)
	gaps := NewGapDays([]model.DateGap{{From: day.UnixMilli(), To: day.UnixMilli()}})
	at := day.Add(8 * time.Hour)

	inactive, gapValue := GapSlot(at, gaps, false)
	assert.True(t, inactive, "gap without value is like outside the window")
	assert.False(t, gapValue)

	inactive, gapValue = GapSlot(at, gaps, true)
	assert.False(t, inactive, "a value is never hidden by a gap")
	assert.True(t, gapValue)

	inactive, gapValue = GapSlot(day.AddDate(0, 0, 1), gaps, false)
	assert.False(t, inactive, "outside the gap: unchanged")
	assert.False(t, gapValue)
	inactive, gapValue = GapSlot(at, nil, true)
	assert.False(t, inactive)
	assert.False(t, gapValue)
}

func TestSlotQuality(t *testing.T) {
	v, l3 := SlotQuality([]float64{1, 0, 0, 2, 0, 0}, []int{0, 0, 0, 1, 3, 0}, 1, 3)
	assert.True(t, v)
	assert.True(t, l3)
	v, l3 = SlotQuality([]float64{1, 0, 0}, []int{0, 0, 0}, 0, 3)
	assert.False(t, v, "L0 only is no value")
	assert.False(t, l3)
	v, _ = SlotQuality([]float64{1}, nil, 0, 3)
	assert.True(t, v, "a value without quality counts as L1")
}

func TestGapValue(t *testing.T) {
	assert.True(t, GapValue([]float64{0, 0, 0, 0, 2, 0}, []int{1, 1, 1, 0, 1, 0}, 1, 3), "a non-zero value with a quality")
	assert.False(t, GapValue([]float64{0, 0, 0}, []int{1, 1, 1}, 0, 3), "L1 zeros (Excel import of empty cells) are no value")
	assert.False(t, GapValue([]float64{5, 0}, []int{0, 0}, 0, 2), "L0 is no value")
	assert.True(t, GapValue([]float64{5}, nil, 0, 2), "a value without quality counts as L1")
}
