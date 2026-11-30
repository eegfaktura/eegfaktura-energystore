package excel

import (
	"context"
	"strings"
	"testing"

	"at.ourproject/energystore/internal/testsupport/logcapture"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/xuri/excelize/v2"
)

// skippedRowWorkbook has rows the importer cannot handle (not a header, not a date) in A3 to A5;
// A3 has a style of its own; rows 1 and 2 are empty.
func skippedRowWorkbook(t *testing.T) (*excelize.File, int) {
	t.Helper()
	f := excelize.NewFile()
	t.Cleanup(func() { _ = f.Close() })
	require.NoError(t, f.SetCellValue("Sheet1", "A3", "unknown row"))
	require.NoError(t, f.SetCellValue("Sheet1", "B3", 1.5))
	require.NoError(t, f.SetCellValue("Sheet1", "A4", "uploaded content 1"))
	require.NoError(t, f.SetCellValue("Sheet1", "A5", "uploaded content 2"))
	style, err := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true, Italic: true}})
	require.NoError(t, err)
	require.NoError(t, f.SetCellStyle("Sheet1", "A3", "A3", style))
	return f, style
}

func captureLog(t *testing.T) *logcapture.Buffer {
	t.Helper()
	return logcapture.Capture(t, "LOG_LEVEL=info")
}

// Skipped rows give one warning per sheet with the count and the first skipped row, and no cell
// content. The style of the first cell is no longer named (until 261030-mm2 it was always 0, then
// right): reading it made excelize load the whole sheet into memory, on every EDA file (its first
// row, the disclaimer, is skipped). The styled cell stays in the workbook: a style must not matter.
func TestSkippedRowSummary_New(t *testing.T) {
	f, _ := skippedRowWorkbook(t)
	out := captureLog(t)

	_ = ImportExcelEnergyFileNew(context.Background(), f, "Sheet1", setupMock()) // no energy data: error expected

	assertSkippedSummary(t, out.String())
}

func assertSkippedSummary(t *testing.T, log string) {
	t.Helper()
	assert.Equal(t, 1, strings.Count(log, "Could not handle row format"), "one line per sheet")
	assert.Contains(t, log, "Could not handle row format, 3 rows skipped; first skipped row 3")
	assert.NotContains(t, log, "cell style")
	assert.NotContains(t, log, "unknown row")
	assert.NotContains(t, log, "uploaded content")
}
