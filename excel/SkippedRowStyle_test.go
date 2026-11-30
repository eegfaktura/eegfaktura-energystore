package excel

import (
	"bytes"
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
func skippedRowWorkbook(t *testing.T) *excelize.File {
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
	return f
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
	f := skippedRowWorkbook(t)
	out := captureLog(t)

	_ = ImportExcelEnergyFileNew(context.Background(), f, "Sheet1", setupMock()) // no energy data: error expected

	assertSkippedSummary(t, out.String())
}

// The import streams an opened file: the worksheet is never loaded into memory (excelize keeps a loaded sheet
// in f.Sheet; SetCellStyle, GetCellStyle, GetCellValue and the like load it, and Rows then marshals it back).
func TestImportStreamsTheSheet(t *testing.T) {
	buf, err := skippedRowWorkbook(t).WriteToBuffer()
	require.NoError(t, err)
	f, closeFile, err := OpenReader(bytes.NewReader(buf.Bytes()), "stream.xlsx")
	require.NoError(t, err)
	t.Cleanup(closeFile)

	_ = ImportExcelEnergyFileNew(context.Background(), f, "Sheet1", setupMock()) // no energy data: error expected

	_, loaded := f.Sheet.Load("xl/worksheets/sheet1.xml")
	assert.False(t, loaded, "the import loaded the whole worksheet")
}

func assertSkippedSummary(t *testing.T, log string) {
	t.Helper()
	assert.Equal(t, 1, strings.Count(log, "Could not handle row format"), "one line per sheet")
	assert.Contains(t, log, "Could not handle row format, 3 rows skipped; first skipped row 3")
	assert.NotContains(t, log, "cell style")
	assert.NotContains(t, log, "unknown row")
	assert.NotContains(t, log, "uploaded content")
}
