package excel

import (
	"archive/zip"
	"io"

	"github.com/klauspost/compress/flate"
	"github.com/xuri/excelize/v2"
)

// newWorkbook is the empty workbook of the export.
func newWorkbook() *excelize.File { return excelize.NewFile().SetZipWriter(newZipWriter) }

// newZipWriter compresses the workbook with the deflate of klauspost/compress: the same format as compress/flate and
// about the same size, but less than half its time, which was 30 % of an export (platform#332).
func newZipWriter(w io.Writer) excelize.ZipWriter {
	z := zip.NewWriter(w)
	z.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(out, 5)
	})
	return z
}
