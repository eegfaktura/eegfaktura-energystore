package calculation

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"at.ourproject/energystore/internal/testsupport"
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store/ebow"
	"at.ourproject/energystore/utils"
)

// The daily values (POST /eeg/v2/{ecid}/daily): per meter and day the value of /report YM bit for bit, the
// quarter hours that arrived and their merged QoV; from the day sums and, with the switch off, from the rows.

func dayOf(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.Local) }

// testWindow is a meter entry as the endpoint hands it to Daily.Meter: the window in epoch ms of local days.
type testWindow struct {
	MeterId     string
	From, Until int64
}

// dailyMeters are the meters of yearRequest and three more windows: C0 until a 1st without rows (1 Jun), C1 a
// second time, P0 only on 20 Aug (no 00:00 row: /report does not count the day).
func dailyMeters() []*testWindow {
	var out []*testWindow
	for _, p := range yearRequest().ParticipantReports {
		m := p.Meters[0]
		out = append(out, &testWindow{MeterId: m.MeterId, From: m.From, Until: m.Until})
	}
	ms := func(y int, m time.Month, d int) int64 { return dayOf(y, m, d).UnixMilli() }
	return append(out,
		&testWindow{MeterId: "C0", From: ms(2025, 3, 15), Until: ms(2025, 6, 1)},
		&testWindow{MeterId: "C1", From: ms(2025, 10, 1), Until: ms(2025, 10, 31)},
		&testWindow{MeterId: "P0", From: ms(2025, 8, 20), Until: ms(2025, 8, 20)})
}

// testSlot and testDay are one day of the compact answer, read back per day (testDays).
type testSlot struct {
	Value             float64
	QuarterHours, QoV int
}

type testDay struct {
	Date                                             string
	Consumption, Allocation, Utilization, Production *testSlot
}

type testMeter struct {
	MeterId string
	Days    []testDay
}

// dailyValues runs the daily values of first..last for meters as the endpoint does: LoadDaily, then Meter per
// entry.
func dailyValues(t *testing.T, first, last time.Time, meters []*testWindow) []*model.DailyMeterValues {
	t.Helper()
	ids := make([]string, len(meters))
	for i, m := range meters {
		ids[i] = m.MeterId
	}
	d, err := LoadDaily(dashTenant, dashEcId, first, last, ids)
	require.NoError(t, err)
	var out []*model.DailyMeterValues
	for _, m := range meters {
		v, err := d.Meter(m.MeterId, m.From, m.Until)
		require.NoError(t, err)
		out = append(out, v)
	}
	return out
}

// testDays reads the compact form back per day: every column has as many elements as days from FirstDate, and
// FirstDate is null exactly without days.
func testDays(t *testing.T, values []*model.DailyMeterValues) []testMeter {
	t.Helper()
	var out []testMeter
	for _, v := range values {
		c := v.Columns
		n := -1
		for _, col := range []*model.DailyColumn{c.Consumption, c.Allocation, c.Utilization, c.Production} {
			if col == nil {
				continue
			}
			require.NotNil(t, col.Value, v.MeterId)
			require.NotNil(t, col.QuarterHours, v.MeterId)
			require.NotNil(t, col.QoV, v.MeterId)
			if n < 0 {
				n = len(col.Value)
			}
			require.Len(t, col.Value, n, v.MeterId)
			require.Len(t, col.QuarterHours, n, v.MeterId)
			require.Len(t, col.QoV, n, v.MeterId)
		}
		m := testMeter{MeterId: v.MeterId, Days: []testDay{}}
		n = max(n, 0)
		require.Equal(t, n > 0, v.FirstDate != nil, v.MeterId)
		if v.FirstDate != nil {
			first, err := time.ParseInLocation(time.DateOnly, *v.FirstDate, time.Local)
			require.NoError(t, err)
			slot := func(col *model.DailyColumn, k int) *testSlot {
				if col == nil {
					return nil
				}
				return &testSlot{col.Value[k], col.QuarterHours[k], col.QoV[k]}
			}
			for k := 0; k < n; k++ {
				m.Days = append(m.Days, testDay{Date: first.AddDate(0, 0, k).Format(time.DateOnly),
					Consumption: slot(c.Consumption, k), Allocation: slot(c.Allocation, k),
					Utilization: slot(c.Utilization, k), Production: slot(c.Production, k)})
			}
		}
		out = append(out, m)
	}
	return out
}

func dailyYear(t *testing.T) []*model.DailyMeterValues {
	t.Helper()
	return dailyValues(t, dayOf(2025, 1, 1), dayOf(2025, 12, 31), dailyMeters())
}

// monthReports runs /report YM of every month of 2025 with the windows of meters.
func monthReports(t *testing.T, db *ebow.BowStorage, meters []*testWindow) [12]*model.ReportResponse {
	t.Helper()
	var out [12]*model.ReportResponse
	for m := 1; m <= 12; m++ {
		req := &model.ReportResponse{}
		for _, d := range meters {
			req.ParticipantReports = append(req.ParticipantReports, model.ParticipantReport{ParticipantId: d.MeterId,
				Meters: []*model.MeterReport{{MeterId: d.MeterId, From: d.From, Until: d.Until}}})
		}
		out[m-1] = mayReport(t, periodReport(t, db, 'M', 2025, m, req))
	}
	return out
}

func at(v []float64, i int) float64 {
	if i < len(v) {
		return v[i]
	}
	return 0
}

// requireAsReport: every listed day has the values of /report YM for the day, every day of 2025 not listed has 0
// there.
func requireAsReport(t *testing.T, values []*model.DailyMeterValues, reports [12]*model.ReportResponse) {
	t.Helper()
	for k, m := range testDays(t, values) {
		listed := map[string]testDay{}
		for _, d := range m.Days {
			listed[d.Date] = d
		}
		for day := dayOf(2025, 1, 1); day.Year() == 2025; day = day.AddDate(0, 0, 1) {
			in := reports[day.Month()-1].ParticipantReports[k].Meters[0].Report.Intermediate
			i, d := day.Day()-1, listed[day.Format(time.DateOnly)]
			value := func(s *testSlot) float64 {
				if s == nil {
					return 0
				}
				return s.Value
			}
			msg := fmt.Sprintf("%d %s %s", k, m.MeterId, day.Format(time.DateOnly))
			require.Equal(t, at(in.Consumption, i), value(d.Consumption), msg)
			require.Equal(t, at(in.Production, i), value(d.Production), msg)
			require.Equal(t, at(in.Allocation, i), value(d.Allocation), msg)
			require.Equal(t, at(in.Utilization, i), value(d.Utilization), msg)
		}
	}
}

// expectedQuality counts in the lines of a day the quarter hours of column col (consumer i: 3i+k) with QoV 1..3
// and their largest QoV (1 when none).
func expectedQuality(lines []*model.RawSourceLine, consumer bool, col int) (int, int) {
	n, qov := 0, 1
	for _, l := range lines {
		q := l.QoVProducers
		if consumer {
			q = l.QoVConsumers
		}
		if col < len(q) && q[col] >= 1 && q[col] <= 3 {
			n, qov = n+1, max(qov, q[col])
		}
	}
	return n, qov
}

func TestDailyValuesAsReport(t *testing.T) {
	lines := dashRows(dashLastQH)
	db := dashStore(t, lines)
	byDay := map[string][]*model.RawSourceLine{}
	for _, l := range lines {
		byDay[l.Id[3:13]] = append(byDay[l.Id[3:13]], l) // CP/2025/05/02/...
	}

	setDaySums(t, false)
	fromRows := dailyYear(t)
	requireAsReport(t, fromRows, monthReports(t, db, dailyMeters()))
	require.Zero(t, storedDaySums(t, db), "switch off: nothing stored")

	setDaySums(t, true)
	empty, filled := dailyYear(t), dailyYear(t)
	assert.Equal(t, 335, storedDaySums(t, db), "up to 1 Dec, the last day with rows")
	want, _ := json.Marshal(fromRows)
	for name, got := range map[string][]*model.DailyMeterValues{"empty store": empty, "filled store": filled} {
		b, _ := json.Marshal(got)
		require.Equal(t, string(want), string(b), name)
	}
	requireAsReport(t, filled, monthReports(t, db, dailyMeters()))

	days := map[string]int{}
	filledDays := testDays(t, filled)
	for k, m := range filledDays {
		days[fmt.Sprint(k, m.MeterId)] = len(m.Days)
		for _, d := range m.Days {
			day, err := time.ParseInLocation(time.DateOnly, d.Date, time.Local)
			require.NoError(t, err)
			meta := dashMeta()[map[string]int{"C0": 0, "C1": 1, "C2": 2, "P0": 3, "P1": 4}[m.MeterId]]
			slots := []*testSlot{d.Consumption, d.Allocation, d.Utilization}
			width := 3
			if meta.Dir == model.PRODUCER_DIRECTION {
				slots, width = []*testSlot{d.Production, d.Allocation}, 2
			}
			for c, s := range slots {
				n, qov := expectedQuality(byDay[day.Format("2006/01/02")], width == 3, width*meta.SourceIdx+c)
				require.Equal(t, [2]int{n, qov}, [2]int{s.QuarterHours, s.QoV}, "%s %s column %d", m.MeterId, d.Date, c)
			}
		}
	}
	// C1 2/10-8/20 without 20 Aug (no 00:00 row), C2 from 10 May, P1 30 Mar-26 Oct; NODATA has no meta record; P0 on
	// 20 Aug only: not counted
	assert.Equal(t, map[string]int{"0C0": 365, "1C1": 191, "2C2": 236, "3P0": 365, "4P1": 211, "5NODATA": 0,
		"6C0": 79, "7C1": 31, "8P0": 0}, days)

	c0 := map[string]testDay{}
	for _, d := range filledDays[0].Days {
		c0[d.Date] = d
	}
	for date, want := range map[string]int{"2025-01-01": 0, "2025-02-03": 0, "2025-03-30": 92, "2025-06-15": 0,
		"2025-08-20": 95, "2025-10-26": 96, "2025-12-01": 1, "2025-12-02": 0} {
		assert.LessOrEqual(t, c0[date].Consumption.QuarterHours, want, date) // a random QoV 0 may take one
		assert.GreaterOrEqual(t, c0[date].Consumption.QuarterHours, want-2, date)
	}
	assert.Equal(t, testSlot{QoV: 1}, *c0["2025-06-15"].Consumption, "a day without rows")
	assert.Equal(t, testSlot{Value: c0["2025-02-03"].Consumption.Value, QoV: 1}, *c0["2025-02-03"].Consumption,
		"rows without QoV (February) count as not arrived")
	assert.NotZero(t, c0["2025-02-03"].Consumption.Value,
		"but their energy is in the value: a day with value != 0 and quarterHours 0 (README: keep it)")
}

// A write drops the day sum: the next request shows the new value and quality, as /report does.
func TestDailyValuesAfterWrite(t *testing.T) {
	db := dashStore(t, dashRows(dashLastQH))
	setDaySums(t, true)
	day := dayOf(2025, 5, 2)
	meters := func() []*model.DailyMeterValues {
		m := dailyValues(t, day, day, []*testWindow{{MeterId: "C0", From: day.UnixMilli(), Until: day.UnixMilli()}})
		require.Len(t, testDays(t, m)[0].Days, 1)
		return m
	}
	before := testDays(t, meters())[0].Days[0].Consumption
	require.NoError(t, db.SetLines([]*model.RawSourceLine{{Id: "CP/2025/05/02/12/00/00",
		Consumers: []float64{1000, 0, 0, 0, 0, 0, 0, 0, 0}, QoVConsumers: []int{3, 0, 0, 0, 0, 0, 0, 0, 0}}}))
	after := meters()
	afterDay := testDays(t, after)[0].Days[0]
	assert.Greater(t, afterDay.Consumption.Value, before.Value+900)
	assert.Equal(t, 3, afterDay.Consumption.QoV)
	report := mayReport(t, periodReport(t, db, 'M', 2025, 5, &model.ReportResponse{ParticipantReports: []model.ParticipantReport{
		{ParticipantId: "C0", Meters: []*model.MeterReport{{MeterId: "C0", From: day.UnixMilli(), Until: day.UnixMilli()}}}}}))
	assert.Equal(t, report.ParticipantReports[0].Meters[0].Report.Intermediate.Consumption[1], afterDay.Consumption.Value)

	setDaySums(t, false)
	assert.Equal(t, after, meters(), "as computed from the rows")
}

// QoV merge as v3's QualityRules.mergeQov over the quarter hours that arrived; one consumer, one producer, one
// day, partly delivered.
func TestDailyValuesQuality(t *testing.T) {
	day := dayOf(2026, 3, 29) // spring change: 92 quarter hours
	var lines []*model.RawSourceLine
	for ts := day; ts.Before(day.AddDate(0, 0, 1)); ts = ts.Add(15 * time.Minute) {
		id, _ := utils.ConvertUnixTimeToRowId("CP/", ts)
		qc := []int{1, 1, 1} // G.01 measured, G.02 one replaced, G.03 replaced and estimated
		qp := []int{1, 0}    // producer: G.01 measured, P.01 never delivered
		switch ts.Hour() {
		case 5:
			qc[1] = 2
		case 6:
			qc[2] = 2
		case 7:
			qc[2] = 3
		}
		if ts.Hour() >= 20 { // the consumer delivered until 20:00 only
			qc = []int{0, 0, 0}
		}
		lines = append(lines, &model.RawSourceLine{Id: id, Consumers: []float64{1, 0.5, 0.25}, Producers: []float64{2, 0},
			QoVConsumers: qc, QoVProducers: qp})
	}
	dashStore(t, lines)
	setDaySums(t, true)
	got := testDays(t, dailyValues(t, day, day, []*testWindow{
		{MeterId: "C0", From: day.UnixMilli(), Until: day.UnixMilli()},
		{MeterId: "P0", From: day.UnixMilli(), Until: day.UnixMilli()}}))
	c, p := got[0].Days[0], got[1].Days[0]
	assert.Equal(t, testSlot{Value: 92, QuarterHours: 76, QoV: 1}, *c.Consumption)
	assert.Equal(t, testSlot{Value: 46, QuarterHours: 76, QoV: 2}, *c.Allocation)
	assert.Equal(t, testSlot{Value: 23, QuarterHours: 76, QoV: 3}, *c.Utilization)
	assert.Equal(t, testSlot{Value: 184, QuarterHours: 92, QoV: 1}, *p.Production)
	assert.Equal(t, testSlot{Value: 0, QuarterHours: 0, QoV: 1}, *p.Allocation)
	assert.Nil(t, c.Production)
	assert.Nil(t, p.Consumption)
}

// A community without meta record gets no days, no columns and no stored sums, as /report gives it no values.
func TestDailyValuesWithoutMeta(t *testing.T) {
	db := testsupport.TempStore(t, dashTenant, dashEcId)
	setDaySums(t, true)
	from, until := dayOf(2025, 1, 1).UnixMilli(), dayOf(2025, 1, 31).UnixMilli()
	got := dailyValues(t, dayOf(2025, 1, 1), dayOf(2025, 1, 31), []*testWindow{{MeterId: "C0", From: from, Until: until}})
	b, err := json.Marshal(got[0])
	require.NoError(t, err)
	assert.JSONEq(t, `{"meterId":"C0","from":"2025-01-01","until":"2025-01-31","direction":null,"firstDate":null,"columns":{}}`,
		string(b))
	assert.Zero(t, storedDaySums(t, db))
}

// A meter with an empty window (P0 on 20 Aug only, no 00:00 row) has its columns with empty arrays, not null.
func TestDailyValuesEmptyWindow(t *testing.T) {
	dashStore(t, dashRows(dashLastQH))
	setDaySums(t, true)
	day := dayOf(2025, 8, 20).UnixMilli()
	got := dailyValues(t, dayOf(2025, 8, 1), dayOf(2025, 8, 31), []*testWindow{{MeterId: "P0", From: day, Until: day}})
	b, err := json.Marshal(got[0])
	require.NoError(t, err)
	empty := `{"value":[],"quarterHours":[],"qov":[]}`
	assert.JSONEq(t, fmt.Sprintf(`{"meterId":"P0","from":"2025-08-20","until":"2025-08-20","direction":"GENERATION",`+
		`"firstDate":null,"columns":{"production":%s,"allocation":%s}}`, empty, empty), string(b))
}

// The days of a window must be consecutive; a report time outside its day (a corrupt sum) would shift every later
// value of the compact form, so Check and Meter refuse it instead of answering.
func TestDailyMeterRefusesAGap(t *testing.T) {
	first := dayOf(2025, 3, 3)
	d := &Daily{first: first, cpMeta: map[string]*model.CounterPointMeta{
		"C0": {ID: "C0", SourceIdx: 0, Dir: model.CONSUMER_DIRECTION}}, idx: map[string]int{"C0": 0}}
	for i := 0; i < 5; i++ {
		s := &daySum{}
		d.at, d.sums, d.results = append(d.at, first.AddDate(0, 0, i)), append(d.sums, s), append(d.results, s.results())
	}
	from, until := first.UnixMilli(), first.AddDate(0, 0, 4).UnixMilli()
	v, err := d.Meter("C0", from, until)
	require.NoError(t, err)
	require.NoError(t, d.Check("C0", from, until))
	assert.Len(t, v.Columns.Consumption.Value, 5)
	assert.Equal(t, model.CONSUMER_DIRECTION, *v.Direction)

	d.at[2] = first.AddDate(0, 0, 10) // the third day no longer counts
	assert.ErrorIs(t, d.Check("C0", from, until), errDailyGap)
	v, err = d.Meter("C0", from, until)
	assert.ErrorIs(t, err, errDailyGap)
	assert.Nil(t, v, "no values, never shifted ones")
	require.NoError(t, d.Check("NODATA", from, until), "no meta record: no days to check")
}

// The Until check of /report YM: on the 1st of a month the day counts without its 00:00 row, on other days not.
func TestDailyValuesUntilWithoutMidnightRow(t *testing.T) {
	var lines []*model.RawSourceLine
	for _, day := range []time.Time{dayOf(2025, 9, 1), dayOf(2025, 9, 2)} {
		for ts := day.Add(15 * time.Minute); ts.Before(day.AddDate(0, 0, 1)); ts = ts.Add(15 * time.Minute) {
			id, _ := utils.ConvertUnixTimeToRowId("CP/", ts)
			lines = append(lines, &model.RawSourceLine{Id: id, Consumers: []float64{0.1, 0.05, 0.02}, QoVConsumers: []int{1, 1, 1}})
		}
	}
	db := dashStore(t, lines)
	setDaySums(t, true)
	ms := func(d int) int64 { return dayOf(2025, 9, d).UnixMilli() }
	meters := []*testWindow{{MeterId: "C0", From: ms(1), Until: ms(1)}, {MeterId: "C0", From: ms(1), Until: ms(2)}}
	got := testDays(t, dailyValues(t, dayOf(2025, 9, 1), dayOf(2025, 9, 2), meters))
	require.Len(t, got[0].Days, 1, "1 Sep counts")
	require.Len(t, got[1].Days, 1, "2 Sep does not")
	assert.Equal(t, 95, got[0].Days[0].Consumption.QuarterHours)
	sep := monthReports(t, db, meters)[8]
	in := sep.ParticipantReports[1].Meters[0].Report.Intermediate
	assert.Equal(t, in.Consumption[0], got[1].Days[0].Consumption.Value)
	assert.Equal(t, 0.0, at(in.Consumption, 1), "/report does not count 2 Sep either")
}

// No metering point: no store work, nothing computed or stored.
func TestDailyValuesWithoutMeters(t *testing.T) {
	db := dashStore(t, dashRows("CP/2025/01/03/00/00/00"))
	setDaySums(t, true)
	d, err := LoadDaily(dashTenant, dashEcId, dayOf(2025, 1, 1), dayOf(2025, 1, 31), nil)
	require.NoError(t, err)
	assert.Empty(t, d.sums)
	assert.Zero(t, storedDaySums(t, db))
}

// A metering point LoadDaily did not load gets its direction and no days, never the values of compact index 0
// (another metering point); Check passes it.
func TestDailyMeterNotLoaded(t *testing.T) {
	dashStore(t, dashRows(dashLastQH))
	setDaySums(t, true)
	first, last := dayOf(2025, 7, 1), dayOf(2025, 7, 31)
	d, err := LoadDaily(dashTenant, dashEcId, first, last, []string{"C0"})
	require.NoError(t, err)
	require.NoError(t, d.Check("C1", first.UnixMilli(), last.UnixMilli()))
	v, err := d.Meter("C1", first.UnixMilli(), last.UnixMilli())
	require.NoError(t, err)
	require.NotNil(t, v.Direction)
	assert.Equal(t, model.CONSUMER_DIRECTION, *v.Direction)
	assert.Nil(t, v.FirstDate)
	assert.Equal(t, model.DailyColumns{}, v.Columns)
}

// The sample check of the day sums (daysums.checkRate) under /daily: a stored sum that differs from its rows is
// replaced by the one computed again, in the compact form of the request (reduce). The meters come in reverse
// order, so a compact index differs from the SourceIdx: a full sum read by compact index would give another
// metering point's values.
func TestDailyValuesSampleCheck(t *testing.T) {
	db := dashStore(t, dashRows(dashLastQH))
	setDaySums(t, true)
	meters := dailyMeters()
	slices.Reverse(meters)
	first, last := dayOf(2025, 7, 1), dayOf(2025, 7, 31)
	want := testDays(t, dailyValues(t, first, last, meters)) // stores July
	july := monthReports(t, db, meters)[6]

	day := dayOf(2025, 7, 15)
	raw, err := db.GetDaySum(ebow.DaySumKey(day))
	require.NoError(t, err)
	stored, err := decodeDaySum(raw)
	require.NoError(t, err)
	for i := range stored.cons {
		stored.cons[i]++
	}
	require.NoError(t, db.PutDaySum(ebow.DaySumKey(day), stored.encode()))
	viper.Set(daySumsCheckRateKey, 1)
	old := pickSample
	pickSample = func(int) int { return 14 } // 15 July
	t.Cleanup(func() { pickSample = old })

	got := testDays(t, dailyValues(t, first, last, meters))
	assert.Equal(t, want, got, "the corrupt sum is replaced, in the compact form")
	for k, m := range got {
		in := july.ParticipantReports[k].Meters[0].Report.Intermediate
		for _, d := range m.Days {
			date, err := time.ParseInLocation(time.DateOnly, d.Date, time.Local)
			require.NoError(t, err)
			i := date.Day() - 1
			if d.Consumption != nil {
				require.Equal(t, at(in.Consumption, i), d.Consumption.Value, "%s %s", m.MeterId, d.Date)
			}
			if d.Production != nil {
				require.Equal(t, at(in.Production, i), d.Production.Value, "%s %s", m.MeterId, d.Date)
			}
		}
	}
}
