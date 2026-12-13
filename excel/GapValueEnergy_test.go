package excel

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The gap colour (= L3 colour) has priority over L2/L0 in the sheet Energiedaten, also for empty slots of the gap quarter
// hour; outside the gap the quality colours stay; the other metering points are not touched.
func TestEnergySheetValueInGapIsMarked(t *testing.T) {
	f := gapValueExport(t)
	sheet := "Energiedaten"
	row := func(s int) int { return 11 + s }
	at := func(col string, s int) string { return fillColor(t, f, sheet, fmt.Sprintf("%s%d", col, row(s))) }

	assert.Equal(t, qovColorL3, at("B", 10), "L3 outside the gap keeps its colour")

	for _, col := range []string{"B", "C", "D"} {
		assert.Equal(t, gapValueColor, at(col, 100), "L3 value in the gap: gap colour wins, %s", col)
		assert.Equal(t, gapValueColor, at(col, 120), "partial quarter hour, %s", col)
		assert.Equal(t, gapValueColor, at(col, 105), "quarter hour in the gap with values: gap colour, %s", col)
	}
	v, _ := f.GetCellValue(sheet, fmt.Sprintf("B%d", row(100)))
	assert.Equal(t, "1", v, "the value stays visible")

	// partial quarter hour: the L2 slot shows its value, the L0 slots have the gap colour and are empty
	v, _ = f.GetCellValue(sheet, fmt.Sprintf("C%d", row(120)))
	assert.Equal(t, "1", v)
	for _, col := range []string{"B", "D"} {
		v, _ = f.GetCellValue(sheet, fmt.Sprintf("%s%d", col, row(120)))
		assert.Equal(t, "", v, col)
	}

	// the quarter hour in the gap without a value is empty and has no gap colour (like outside the window)
	for _, col := range []string{"B", "C", "D"} {
		assert.Equal(t, "", at(col, 110), "gap without value: unchanged, %s", col)
	}

	// the other consumer in a quarter hour of the gap is untouched
	assert.Equal(t, "", at("E", 100))
	assert.Equal(t, "", at("E", 105))
}
