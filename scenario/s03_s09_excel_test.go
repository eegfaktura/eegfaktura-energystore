package scenario_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"at.ourproject/energystore/excel"
	"at.ourproject/energystore/internal/testsupport"
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store/ebow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sheet = "ConsumptionDataReport"

func uploadExcel(t *testing.T, rows []excelRow, direction string, withMeterCode bool) error {
	t.Helper()
	f := excelWorkbook(t, direction, withMeterCode, rows)
	return excel.ImportFile(context.Background(), tenant, ecId, "upload.xlsx", sheet, workbookBytes(t, f))
}

func storedLine(t *testing.T, id string) *model.RawSourceLine {
	t.Helper()
	db, err := ebow.OpenStorage(tenant, ecId)
	require.NoError(t, err)
	defer db.Close()
	l := &model.RawSourceLine{Id: id}
	require.NoError(t, db.GetLine(l), id)
	return l
}

// dayRows is one normal day of Excel rows with G.01 = cons(i), G.02 = share(i), G.03 = cover(i).
func dayRows(day time.Time) []excelRow {
	var rows []excelRow
	for i, ts := range testsupport.QuarterHours(day) {
		rows = append(rows, excelRow{ts: ts.Format("02.01.2006 15:04:05"),
			g1: fmt.Sprint(cons(i)), g2: fmt.Sprint(share(i)), g3: fmt.Sprint(cover(i))})
	}
	return rows
}

// S9 (base) — a valid EDA report imports every slot with its values and the meta record.
func TestS09_ExcelImport(t *testing.T) {
	community(t)
	require.NoError(t, uploadExcel(t, dayRows(june1), "CONSUMPTION", true))

	c := raw(t, consumer, june1, june1)
	require.Len(t, c, 96)
	for i, d := range c {
		testsupport.InDelta(t, cons(i), d.Value[0], "G.01 slot %d", i)
		testsupport.InDelta(t, share(i), d.Value[1], "G.02 slot %d", i)
		testsupport.InDelta(t, cover(i), d.Value[2], "G.03 slot %d", i)
	}
}

// S9 — an unknown "Energy direction" must be refused with an error, not a panic (known-errors #27).
func TestS09_ExcelUnknownDirection(t *testing.T) {
	community(t)
	assert.NotPanics(t, func() {
		assert.Error(t, uploadExcel(t, dayRows(june1), "SIDEWAYS", true))
	})
}

// S9 — a decimal comma ("1,5") must not become 0 silently (known-errors #28, F13).
func TestS09_ExcelDecimalComma(t *testing.T) {
	community(t)
	rows := []excelRow{{ts: "01.06.2026 00:00:00", g1: "1,5", g2: "0", g3: "0"}}
	err := uploadExcel(t, rows, "CONSUMPTION", true)
	if err == nil {
		testsupport.InDelta(t, 1.5, storedLine(t, "CP/2026/06/01/00/00/00").Consumers[0])
	}
}

// S9 — a sheet without the Metercode header must be an error, not an import of zero meters
// (known-errors #28, F13).
func TestS09_ExcelWithoutMeterCodeHeader(t *testing.T) {
	community(t)
	assert.Error(t, uploadExcel(t, dayRows(june1), "CONSUMPTION", false))
}

// S9 — a value cell that is not a number is an error, not a stored 0 (known-errors #28, F13).
func TestS09_ExcelUnreadableValue(t *testing.T) {
	community(t)
	rows := []excelRow{{ts: "01.06.2026 00:00:00", g1: "n/a", g2: "0", g3: "0"}}
	assert.Error(t, uploadExcel(t, rows, "CONSUMPTION", true))
}

// S9 — a sheet without energy rows is an error and leaves the stored metering points alone
// (known-errors #28: it rewrote cpmeta/0 without any metering point).
func TestS09_ExcelWithoutRowsKeepsMeta(t *testing.T) {
	community(t)
	importMQTT(t, consumerMsg(june1, 4, "L1"))
	assert.Error(t, uploadExcel(t, nil, "CONSUMPTION", true))

	db, err := ebow.OpenStorage(tenant, ecId)
	require.NoError(t, err)
	defer db.Close()
	meta, err := db.GetMeta("cpmeta/0")
	require.NoError(t, err)
	require.Len(t, meta.CounterPoints, 1)
	assert.Equal(t, consumer, meta.CounterPoints[0].Name)
}

// S3 (Excel) — a TF column replaces the base value; it is not added to it.
func TestS03_ExcelTFReplacesBase(t *testing.T) {
	community(t)
	rows := []excelRow{{ts: "01.06.2026 00:00:00", g1: "1", g2: "0", g3: "0", g1TF: "0.8"}}
	require.NoError(t, uploadExcel(t, rows, "CONSUMPTION", true))
	testsupport.InDelta(t, 0.8, storedLine(t, "CP/2026/06/01/00/00/00").Consumers[0])
}

// S3 (Excel) — the autumn hour appears twice; the one stored key holds the sum of both rows, each with its TF
// value where it has one, else its base value (known-errors #29, platform#330).
func TestS03_ExcelAutumnHourWithTF(t *testing.T) {
	for _, tc := range []struct {
		name     string
		tf1, tf2 string
		want     float64
	}{
		{"both rows with TF", "1.6", "2.4", 4},
		{"TF in the first row only", "1.6", "0", 4.6},
		{"TF in the second row only", "0", "2.4", 4.4},
		{"no TF value", "0", "0", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			community(t)
			rows := []excelRow{
				{ts: "25.10.2026 02:00:00", g1: "2", g2: "0", g3: "0", g1TF: tc.tf1},
				{ts: "25.10.2026 02:00:00", g1: "3", g2: "0", g3: "0", g1TF: tc.tf2},
			}
			require.NoError(t, uploadExcel(t, rows, "CONSUMPTION", true))
			testsupport.InDelta(t, tc.want, storedLine(t, "CP/2026/10/25/02/00/00").Consumers[0])
		})
	}
}
