package calculation

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store/ebow"
)

// Acceptance criteria 1 and 2 of the concept "Tagessummen im energystore (v1)": the report from day sums is
// byte for byte the report from the rows.

// setDaySums turns the day sums on or off until the test ends, without the random check (it would repair a
// wrong sum now and then and hide the fault).
func setDaySums(t *testing.T, on bool) {
	t.Helper()
	viper.Set(daySumsEnabledKey, on)
	viper.Set(daySumsCheckRateKey, 0)
	t.Cleanup(func() {
		viper.Set(daySumsEnabledKey, nil)
		viper.Set(daySumsCheckRateKey, nil)
	})
}

// rowStore opens a store under t.TempDir() with the meta record of cps and the lines.
func rowStore(t *testing.T, lines []*model.RawSourceLine, cps ...*model.CounterPointMeta) *ebow.BowStorage {
	t.Helper()
	db, err := ebow.OpenStorageTest("TE100289", "RC100289", t.TempDir())
	require.NoError(t, err)
	t.Cleanup(db.CloseTestDriver)
	require.NoError(t, db.SetMeta(&model.RawSourceMeta{Id: "cpmeta/0", CounterPoints: cps, NumberOfMetering: len(cps)}))
	require.NoError(t, db.SetLines(lines))
	return db
}

// periodReport runs the report of period code Y, H, Q or M through the functions of EnergyReportV2 and
// returns its JSON.
func periodReport(t *testing.T, db *ebow.BowStorage, code byte, year, segment int, report *model.ReportResponse) string {
	t.Helper()
	var err error
	switch code {
	case 'M':
		err = CalculateMonthlyPeriodV2(db, report, AllocDynamicV2, year, segment)
	case 'H':
		err = CalculateBiAnnualPeriodV2(db, report, AllocDynamicV2, year, segment)
	case 'Q':
		err = CalculateQuarterlyPeriodV2(db, report, AllocDynamicV2, year, segment)
	default:
		err = CalculateAnnualPeriodV2(db, report, AllocDynamicV2, year)
	}
	require.NoError(t, err)
	out, err := json.MarshalIndent(report, "", "  ")
	require.NoError(t, err)
	return string(out)
}

func storedDaySums(t *testing.T, db *ebow.BowStorage) int {
	t.Helper()
	sums, err := db.GetDaySums("DAY/0000", "DAY/9999")
	require.NoError(t, err)
	return len(sums)
}

// Criterion 1: the golden report (without its time windows, which take the rows) from an empty and from a
// filled day-sum store.
func TestDaySumsGolden(t *testing.T) {
	lines, cpMeta, _ := reportFixture(8, 3, 4)
	var cps []*model.CounterPointMeta
	for _, m := range cpMeta {
		cps = append(cps, m)
	}
	db := rowStore(t, lines, cps...)

	raw, err := os.ReadFile("testdata/report_golden.json")
	require.NoError(t, err)
	var want model.ReportResponse
	require.NoError(t, json.Unmarshal(raw, &want))
	withoutWindows := func(r *model.ReportResponse) *model.ReportResponse {
		for _, p := range r.ParticipantReports {
			for _, m := range p.Meters {
				m.TimeWindows = nil
				if m.Report != nil {
					m.Report.Buckets = nil
				}
			}
		}
		return r
	}
	wantJSON, err := json.MarshalIndent(withoutWindows(&want), "", "  ")
	require.NoError(t, err)

	setDaySums(t, true)
	require.Equal(t, string(wantJSON), periodReport(t, db, 'M', 2024, 1, withoutWindows(reportRequest(8, 3))), "empty store")
	require.Equal(t, 4, storedDaySums(t, db), "1-4 Jan; the days after the last row are not stored")
	require.Equal(t, string(wantJSON), periodReport(t, db, 'M', 2024, 1, withoutWindows(reportRequest(8, 3))), "filled store")
}

// yearRows builds 2025 as the importer stores it: local wall-clock ids, the autumn double hour summed into
// one row, the spring hour missing. Consumer 2 joins on 10 May (shorter rows before), no rows on 1 Jan,
// 1 Apr, 15 Jun and in December, no 00:00 row on 20 Aug (Until of consumer 1).
func yearRows() []*model.RawSourceLine {
	rnd := rand.New(rand.NewSource(289))
	val := func(max float64) float64 { return float64(rnd.Int63n(int64(max*1e7))) / 1e7 }
	skipDays := map[string]bool{"2025/01/01": true, "2025/04/01": true, "2025/06/15": true}
	join := time.Date(2025, 5, 10, 0, 0, 0, 0, time.Local)
	byId := map[string]*model.RawSourceLine{}
	var lines []*model.RawSourceLine
	for ts := time.Date(2025, 1, 1, 0, 0, 0, 0, time.Local); ts.Month() != time.December; ts = ts.Add(15 * time.Minute) {
		day := fmt.Sprintf("%.4d/%.2d/%.2d", ts.Year(), ts.Month(), ts.Day())
		id := fmt.Sprintf("CP/%s/%.2d/%.2d/00", day, ts.Hour(), ts.Minute())
		if skipDays[day] || id == "CP/2025/08/20/00/00/00" {
			continue
		}
		consumers := 3
		if ts.Before(join) {
			consumers = 2
		}
		l, ok := byId[id]
		if !ok {
			l = &model.RawSourceLine{Id: id, Consumers: make([]float64, 3*consumers), Producers: make([]float64, 4)}
			byId[id] = l
			lines = append(lines, l)
		}
		for i := range l.Consumers {
			l.Consumers[i] += val(0.5)
		}
		for i := range l.Producers {
			l.Producers[i] += val(3)
		}
	}
	return lines
}

func yearRequest() *model.ReportResponse {
	ms := func(y int, m time.Month, d int) int64 { return time.Date(y, m, d, 0, 0, 0, 0, time.Local).UnixMilli() }
	meter := func(id string, from, until int64) model.ParticipantReport {
		return model.ParticipantReport{ParticipantId: "P-" + id, Meters: []*model.MeterReport{{MeterId: id, From: from, Until: until}}}
	}
	return &model.ReportResponse{ParticipantReports: []model.ParticipantReport{
		meter("C0", ms(2025, 1, 1), ms(2025, 12, 31)),
		meter("C1", ms(2025, 2, 10), ms(2025, 8, 20)),
		meter("C2", ms(2025, 5, 10), ms(2025, 12, 31)),
		meter("P0", ms(2025, 1, 1), ms(2025, 12, 31)),
		meter("P1", ms(2025, 3, 30), ms(2025, 10, 26)),
		meter("NODATA", ms(2025, 1, 1), ms(2025, 12, 31)),
	}}
}

func yearMeta() []*model.CounterPointMeta {
	return []*model.CounterPointMeta{
		{Name: "C0", SourceIdx: 0, Dir: model.CONSUMER_DIRECTION}, {Name: "C1", SourceIdx: 1, Dir: model.CONSUMER_DIRECTION},
		{Name: "C2", SourceIdx: 2, Dir: model.CONSUMER_DIRECTION},
		{Name: "P0", SourceIdx: 0, Dir: model.PRODUCER_DIRECTION}, {Name: "P1", SourceIdx: 1, Dir: model.PRODUCER_DIRECTION},
	}
}

// Criterion 2: every period of a year with the special cases, and a year without data; from an empty and
// from a filled day-sum store.
func TestDaySumsBitIdentical(t *testing.T) {
	db := rowStore(t, yearRows(), yearMeta()...)
	type period struct {
		code          byte
		year, segment int
	}
	periods := []period{{'Y', 2025, 0}, {'Y', 2024, 0}, {'H', 2025, 1}, {'H', 2025, 2}}
	for q := 1; q <= 4; q++ {
		periods = append(periods, period{'Q', 2025, q})
	}
	for m := 1; m <= 12; m++ {
		periods = append(periods, period{'M', 2025, m})
	}
	if raceEnabled { // a selection (race_on_test.go): year, half year, quarter, both DST months, the end of the data
		periods = []period{{'Y', 2025, 0}, {'H', 2025, 2}, {'Q', 2025, 1}, {'M', 2025, 3}, {'M', 2025, 10}, {'M', 2025, 11}}
	}
	for _, p := range periods {
		t.Run(fmt.Sprintf("%c%d-%d", p.code, p.year, p.segment), func(t *testing.T) {
			t.Cleanup(func() { require.NoError(t, db.DropDaySums()) })
			setDaySums(t, false)
			want := periodReport(t, db, p.code, p.year, p.segment, yearRequest())
			require.Zero(t, storedDaySums(t, db), "switch off: nothing stored")

			setDaySums(t, true)
			require.Equal(t, want, periodReport(t, db, p.code, p.year, p.segment, yearRequest()), "empty store")
			require.Equal(t, wantStored(p.code, p.year, p.segment), storedDaySums(t, db))
			require.Equal(t, want, periodReport(t, db, p.code, p.year, p.segment, yearRequest()), "filled store")
		})
	}
}

// wantStored is the number of day sums a report of the period stores on yearRows: every day up to the last day
// with rows of the period (30 Nov 2025), empty days before it included.
func wantStored(code byte, year, segment int) int {
	if year != 2025 {
		return 0
	}
	first, months := time.Date(year, 1, 1, 0, 0, 0, 0, time.Local), 12
	switch code {
	case 'H':
		first, months = first.AddDate(0, 6*(segment-1), 0), 6
	case 'Q':
		first, months = first.AddDate(0, 3*(segment-1), 0), 3
	case 'M':
		first, months = first.AddDate(0, segment-1, 0), 1
	}
	last := first.AddDate(0, months, -1)
	if lastRow := time.Date(2025, 11, 30, 0, 0, 0, 0, time.Local); last.After(lastRow) {
		last = lastRow
	}
	n := 0
	for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
		n++
	}
	return n
}
