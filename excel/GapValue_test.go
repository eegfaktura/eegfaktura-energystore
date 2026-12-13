package excel

import (
	"fmt"
	"testing"
	"time"

	"at.ourproject/energystore/mocks"
	"at.ourproject/energystore/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/xuri/excelize/v2"
)

// gapValueExport runs the export of 01.-02.01.2023 for the test community; the first consumer has the whole
// of 02.01. as a supply gap (platform#310). Quarter hours of the first consumer (slots 0-2):
//
//	s=10   01.01. 02:30  L3 on slot 0, outside the gap
//	s=100  02.01. 01:00  L3 on slot 0, inside the gap: a value
//	s=110  02.01. 03:30  no value at all, inside the gap: counts like outside the window
//	s=120  02.01. 06:00  partial: slot 0 and 2 without quality (L0), slot 1 L2, inside the gap: a value; its L0 slots are no L0
//
// Every other quarter hour has three L1 values of 1.
func gapValueExport(t *testing.T) *excelize.File {
	t.Helper()
	resetTestData()
	t.Cleanup(resetTestData) // the gap must not reach other tests of the shared fixture
	gapDay := time.Date(2023, time.January, 2, 0, 0, 0, 0, time.Local).UnixMilli()
	exportCps.Cps[0].Gaps = []model.DateGap{{From: gapDay, To: gapDay}}

	start := time.Date(2023, time.January, 1, 0, 0, 0, 0, time.Local)
	entries := make([]*model.RawSourceLine, 0, 192)
	for s := 0; s < 192; s++ {
		ts := start.Add(time.Duration(s) * 15 * time.Minute)
		l := &model.RawSourceLine{
			Id: fmt.Sprintf("CP/%.4d/%.2d/%.2d/%.2d/%.2d/00/",
				ts.Year(), int(ts.Month()), ts.Day(), ts.Hour(), ts.Minute()),
			Consumers:    []float64{1, 1, 1, 1, 1, 1},
			Producers:    []float64{1, 1, 1, 1},
			QoVConsumers: []int{1, 1, 1, 1, 1, 1},
			QoVProducers: []int{1, 1, 1, 1},
		}
		switch s {
		case 10, 100:
			l.QoVConsumers[0] = 3
		case 110:
			l.Consumers[0], l.Consumers[1], l.Consumers[2] = 0, 0, 0
			l.QoVConsumers[0], l.QoVConsumers[1], l.QoVConsumers[2] = 0, 0, 0
		case 120:
			l.QoVConsumers[0], l.QoVConsumers[1], l.QoVConsumers[2] = 0, 2, 0
		}
		entries = append(entries, l)
	}

	mockRange := &mocks.MockBowRange{Entries: entries}
	mockRange.On("Next", mock.AnythingOfType("*model.RawSourceLine")).Return()
	mockBow := &mocks.MockBowStorage{}
	mockBow.On("GetMeta", "cpmeta/0").Return(exportTestMetaData)
	mockBow.On("GetLineRange", "CP", "2023/01/01/", "2023/01/03/").Return(mockRange)

	f := excelize.NewFile()
	t.Cleanup(func() { _ = f.Close() })
	runner := NewEnergyRunner([]Sheet{
		&SummarySheet{name: "Summary", excel: f},
		&EnergySheet{name: "Energiedaten", excel: f},
	})
	_, err := runner.run(mockBow, f, start, start.AddDate(0, 0, 2), exportCps)
	assert.NoError(t, err)
	return f
}

// Rule: a value in a gap counts like in an active quarter hour (sums, quality), a gap quarter hour
// without a value stays out; the metering point cell has the gap colour and the note names the day.
func TestSummaryValueInGapCountsAndMarks(t *testing.T) {
	f := gapValueExport(t)
	rows, err := f.GetRows("Summary")
	assert.NoError(t, err)

	assert.Equal(t, "2", rows[12][8], "L3: s=10 outside and s=100 inside the gap")
	assert.Equal(t, "", rows[12][6], "L0 (empty = none): in a gap a missing value is no L0, neither the empty s=110 nor the partial s=120")
	assert.Equal(t, "1", rows[12][7], "L2 of the partial quarter hour")
	assert.Equal(t, "191", rows[12][9], "the values in the gap are summed, the empty gap quarter hour is not")

	assert.Equal(t, gapValueColor, fillColor(t, f, "Summary", "A13"), "metering point cell has the gap colour")
	assert.Equal(t, "", fillColor(t, f, "Summary", "A14"), "the second consumer has no gap")

	comments, err := f.GetComments("Summary")
	assert.NoError(t, err)
	byCell := map[string]string{}
	for _, c := range comments {
		text := ""
		for _, r := range c.Paragraph {
			text += r.Text
		}
		byCell[c.Cell] = text
	}
	assert.Equal(t, "Werte in Versorgungslücke: 02.01.2023 – klären", byCell["A13"])
	assert.NotContains(t, byCell, "A14")
}

func TestDayRanges(t *testing.T) {
	assert.Equal(t, "02.01.2023", dayRanges([]string{"02.01.2023"}))
	assert.Equal(t, "12.10.–14.10.2026", dayRanges([]string{"12.10.2026", "13.10.2026", "14.10.2026"}))
	assert.Equal(t, "30.10.–02.11.2026, 05.11.2026",
		dayRanges([]string{"30.10.2026", "31.10.2026", "01.11.2026", "02.11.2026", "05.11.2026"}))
	assert.Equal(t, "30.12.2026–02.01.2027", dayRanges([]string{"30.12.2026", "31.12.2026", "01.01.2027", "02.01.2027"}))
}
