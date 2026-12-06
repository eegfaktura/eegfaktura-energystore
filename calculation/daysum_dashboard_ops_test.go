package calculation

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store"
)

// Stage 2: when the dashboard queries take the rows, that a write drops the hour values, and the documented
// change of the summary's quality.

func jsonOf(t *testing.T, v interface{}) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// One day and over 12 months (quarter hours of the load curve) and periods over 12 months read the rows and
// store no day sum; the other queries store the sums of their days.
func TestDashboardRowsWhereHoursCannot(t *testing.T) {
	db := dashStore(t, dashRows(dashLastQH))
	setDaySums(t, true)
	oneDay, long := [2]time.Time{day(2025, 5, 5), day(2025, 5, 5)}, [2]time.Time{day(2024, 6, 1), day(2025, 12, 1)}
	for _, run := range []func() (interface{}, error){
		func() (interface{}, error) { return LoadCurveReport(dashTenant, dashEcId, oneDay[0], oneDay[1]) },
		func() (interface{}, error) { return LoadCurveReport(dashTenant, dashEcId, long[0], long[1]) },
		func() (interface{}, error) { return IntraDayReport(dashTenant, dashEcId, long[0], long[1]) },
		func() (interface{}, error) {
			return CombinedReports(dashTenant, dashEcId, []string{"intraday", "loadcurve"}, oneDay[0], oneDay[1])
		},
		// a combined report without any part answers null from the rows, it computes no day sum
		func() (interface{}, error) { return CombinedReports(dashTenant, dashEcId, nil, long[1], long[1]) },
		func() (interface{}, error) {
			return CombinedReports(dashTenant, dashEcId, []string{"report", "x"}, oneDay[0], oneDay[1])
		},
	} {
		_, err := run()
		require.NoError(t, err)
		require.Zero(t, storedDaySums(t, db))
	}
	_, err := IntraDayReport(dashTenant, dashEcId, oneDay[0], oneDay[1])
	require.NoError(t, err)
	require.Equal(t, 1, storedDaySums(t, db), "intra-day of one day")
	_, err = LoadCurveReport(dashTenant, dashEcId, day(2025, 5, 1), day(2025, 5, 31))
	require.NoError(t, err)
	require.Equal(t, 31, storedDaySums(t, db), "load curve of May")
}

// Criterion 7 for stage 2: with the switch off every query is the one of the rows and nothing is stored.
func TestDashboardSwitchOff(t *testing.T) {
	db := dashStore(t, dashRows(dashLastQH))
	setDaySums(t, false)
	start, end := day(2025, 3, 1), day(2025, 3, 31)
	got, err := IntraDayReport(dashTenant, dashEcId, start, end)
	require.NoError(t, err)
	want, err := store.QueryIntraDayReport(dashTenant, dashEcId, start, end)
	require.NoError(t, err)
	assert.Equal(t, jsonOf(t, want), jsonOf(t, got))
	got, err = LoadCurveReport(dashTenant, dashEcId, start, end)
	require.NoError(t, err)
	want, err = store.QueryLoadCurveReport(dashTenant, dashEcId, start, end)
	require.NoError(t, err)
	assert.Equal(t, jsonOf(t, want), jsonOf(t, got))
	_, err = CombinedReports(dashTenant, dashEcId, []string{"summary", "intraday"}, start, end)
	require.NoError(t, err)
	_, err = EnergySummary(dashTenant, dashEcId, 2025, 3, "YM")
	require.NoError(t, err)
	assert.Zero(t, storedDaySums(t, db))
}

// A write of rows drops the day sum with its hour values; the next query reads the new row.
func TestDashboardWriteDropsHours(t *testing.T) {
	db := dashStore(t, dashRows(dashLastQH))
	setDaySums(t, true)
	may := func() string {
		r, err := LoadCurveReport(dashTenant, dashEcId, day(2025, 5, 1), day(2025, 5, 31))
		require.NoError(t, err)
		return jsonOf(t, r)
	}
	before := may()
	_, err := db.GetDaySum("DAY/2025/05/05")
	require.NoError(t, err, "stored by the load curve")

	unlock := db.LockWrites()
	err = db.SetLines([]*model.RawSourceLine{{Id: "CP/2025/05/05/12/00/00", Consumers: []float64{100, 0, 0, 0, 0, 0},
		Producers: []float64{0, 0, 0, 0}}})
	unlock()
	require.NoError(t, err)
	_, err = db.GetDaySum("DAY/2025/05/05")
	require.Error(t, err, "dropped by the write")

	fromHours := may()
	assert.NotEqual(t, before, fromHours)
	setDaySums(t, false)
	requireClose(t, asJSON(t, json.RawMessage(may())), asJSON(t, json.RawMessage(fromHours)), "after the write")
}

// The summary counts the quality of the last consumer and producer of a row, from the rows and from the hour
// values alike, as the load curve and intra-day do (known-errors #30, ES-15; open question 7b before).
func TestDashboardSummaryCountsLastMeter(t *testing.T) {
	var lines []*model.RawSourceLine
	for h := 0; h < 24; h++ {
		lines = append(lines, &model.RawSourceLine{Id: "CP/2025/05/05/" + twoDigits(h) + "/00/00",
			Consumers: []float64{1, 0.5, 0.5, 2, 1, 1}, Producers: []float64{3, 1, 4, 2},
			QoVConsumers: []int{1, 1, 1, 1, 1, 1}, QoVProducers: []int{1, 1, 1, 1}})
	}
	lines[7].QoVConsumers[3], lines[9].QoVProducers[2] = 3, 2 // last consumer, last producer
	dashStore(t, lines)
	summary := func() *store.ReportData {
		r, err := EnergySummary(dashTenant, dashEcId, 2025, 5, "YM")
		require.NoError(t, err)
		return r.([]interface{})[0].(*store.ReportData)
	}
	setDaySums(t, false)
	rows := summary()
	assert.Equal(t, [2]int{3, 2}, [2]int{rows.QoVConsumer, rows.QoVProducer}, "rows: every meter")
	hours, err := store.QueryIntraDayReport(dashTenant, dashEcId, day(2025, 5, 1), day(2025, 5, 31))
	require.NoError(t, err)
	assert.Equal(t, 3, hours[7].(*store.ReportData).QoVConsumer, "intra-day counts them")
	assert.Equal(t, 2, hours[9].(*store.ReportData).QoVProducer, "intra-day counts them")

	assert.Equal(t, 3.0, combinedSummaryQoV(t), "combined of one day from the rows")

	setDaySums(t, true)
	assert.Equal(t, 3.0, combinedSummaryQoV(t), "combined of one day from the hour values")
	got := summary()
	assert.Equal(t, [2]int{3, 2}, [2]int{got.QoVConsumer, got.QoVProducer}, "hour values: every meter")
	assert.InDelta(t, 72, got.Consumed, dashDelta)
	assert.InDelta(t, 168, got.Produced, dashDelta)
	assert.Zero(t, got.Unused, "the summary leaves out the surplus, as from the rows")
}

// combinedSummaryQoV is qoVConsumer of the summary part of a combined report over 5 May 2025.
func combinedSummaryQoV(t *testing.T) float64 {
	t.Helper()
	r, err := CombinedReports(dashTenant, dashEcId, []string{"summary", "intraday"}, day(2025, 5, 5), day(2025, 5, 5))
	require.NoError(t, err)
	for _, part := range asJSON(t, r) {
		if m := part.(map[string]interface{}); m["reportName"] == "summary" {
			return m["reportData"].([]interface{})[0].(map[string]interface{})["qoVConsumer"].(float64)
		}
	}
	t.Fatal("no summary part")
	return 0
}

func twoDigits(n int) string { return string([]byte{byte('0' + n/10), byte('0' + n%10)}) }
