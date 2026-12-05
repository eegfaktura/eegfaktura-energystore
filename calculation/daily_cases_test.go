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

// Edge cases of the daily values (POST /eeg/v2/{ecid}/daily); the helpers are in daily_test.go.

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
