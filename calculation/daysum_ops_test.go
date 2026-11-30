package calculation

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"at.ourproject/energystore/internal/testsupport/logcapture"
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store"
	"at.ourproject/energystore/store/ebow"
)

// Acceptance criteria 4, 6 and 7 of the concept, the check of stored sums and the stored format.

func mayRequest() *model.ReportResponse {
	r := yearRequest()
	r.ParticipantReports = r.ParticipantReports[:3]
	return r
}

func mayReport(t *testing.T, out string) *model.ReportResponse {
	t.Helper()
	var r model.ReportResponse
	require.NoError(t, json.Unmarshal([]byte(out), &r))
	return &r
}

func TestDaySumEncodeDecode(t *testing.T) {
	for _, d := range []*daySum{
		{},
		{firstId: "CP/2025/10/26/00/15/00", lastId: "CP/2025/10/26/23/45/00", cons: []float64{1.5, -0.000001},
			shar: []float64{0}, alloc: []float64{2, 3}, prod: []float64{0.12345678901}, dist: nil,
			hours: [24]store.HourValues{2: {Consumed: 1.25, Allocated: 0.5, Distributed: 0.25, Produced: 3, Unused: 0.1,
				QoVConsumer: 3, QoVProducer: -1}},
			quality: dayQuality{consCount: []uint8{96, 0, 92}, consQoV: []uint8{1, 0, 3}, prodCount: []uint8{100}, prodQoV: []uint8{2}}},
	} {
		got, err := decodeDaySum(d.encode())
		require.NoError(t, err)
		assert.Equal(t, d.encode(), got.encode())
		head, _, err := decodeDayHours(d.encode())
		require.NoError(t, err)
		assert.Equal(t, [3]interface{}{d.firstId, d.lastId, d.hours}, [3]interface{}{head.firstId, head.lastId, head.hours})
		if d.firstId != "" {
			assert.Equal(t, time.Date(2025, 10, 26, 0, 15, 0, 0, time.Local), got.first)
		}
	}
	valid := (&daySum{firstId: "CP/2025/10/26/00/00/00", cons: []float64{1}}).encode()
	// {1, 0, 0}: an empty day of version 1 (no last row id, no hours) is computed again
	for _, b := range [][]byte{nil, {1, 0, 0}, valid[:len(valid)-1], append(valid, 0)} {
		_, err := decodeDaySum(b)
		assert.ErrorIs(t, err, errDaySumFormat)
	}
}

// Criterion 7: with the switch off nothing is read or stored, and writing rows still drops stored sums.
func TestDaySumsSwitchOff(t *testing.T) {
	db := rowStore(t, yearRows(), yearMeta()...)
	setDaySums(t, true)
	periodReport(t, db, 'M', 2025, 5, mayRequest())
	require.Equal(t, 31, storedDaySums(t, db))

	setDaySums(t, false)
	require.NoError(t, db.SetLines([]*model.RawSourceLine{{Id: "CP/2025/05/02/00/00/00", Consumers: []float64{9, 9, 9}}}))
	require.Equal(t, 30, storedDaySums(t, db), "the import dropped 2 May")
	require.NoError(t, db.DropDaySums())
	periodReport(t, db, 'M', 2025, 5, mayRequest())
	assert.Zero(t, storedDaySums(t, db))
}

// Criterion 6: a report with time windows takes the rows; a stored sum is neither read nor written.
func TestDaySumsNotForTimeWindows(t *testing.T) {
	db := rowStore(t, yearRows(), yearMeta()...)
	zvt := func() *model.ReportResponse {
		r := mayRequest()
		r.ParticipantReports[0].Meters[0].TimeWindows = []model.TimeWindow{{Key: "T1", From: "06:00", To: "08:00"}}
		return r
	}
	setDaySums(t, false)
	want := periodReport(t, db, 'M', 2025, 5, zvt())

	setDaySums(t, true)
	require.NoError(t, db.PutDaySum("DAY/2025/05/02", (&daySum{firstId: "CP/2025/05/02/00/00/00", cons: []float64{1e6}}).encode()))
	assert.Equal(t, want, periodReport(t, db, 'M', 2025, 5, zvt()))
	assert.Equal(t, 1, storedDaySums(t, db))
}

// Criterion 4: while a writer holds the lock, the report neither waits nor stores a sum; afterwards it shows
// what the writer wrote. Forced order: the test holds LockWrites itself.
func TestDaySumsReportDuringImport(t *testing.T) {
	db := rowStore(t, yearRows(), yearMeta()...)
	setDaySums(t, true)
	unlock := db.LockWrites()
	during := mayRequest()
	done := make(chan error)
	go func() { done <- CalculateMonthlyPeriodV2(db, during, AllocDynamicV2, 2025, 5) }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Minute):
		t.Fatal("the report waits for the lock")
	}
	assert.Zero(t, storedDaySums(t, db))

	// the import writes 2 May while it holds the lock
	require.NoError(t, db.SetLines([]*model.RawSourceLine{{Id: "CP/2025/05/02/00/00/00", Consumers: []float64{9, 9, 9}}}))
	unlock()

	after := periodReport(t, db, 'M', 2025, 5, mayRequest())
	assert.NotEqual(t, during.TotalConsumption, mayReport(t, after).TotalConsumption)
	setDaySums(t, false)
	assert.Equal(t, periodReport(t, db, 'M', 2025, 5, mayRequest()), after)
}

// The check computes a stored day again; a difference is logged as an error, the sum dropped and the
// report uses the computed day.
func TestDaySumCheck(t *testing.T) {
	db := rowStore(t, yearRows(), yearMeta()...)
	setDaySums(t, false)
	want := periodReport(t, db, 'M', 2025, 5, mayRequest())

	setDaySums(t, true)
	periodReport(t, db, 'M', 2025, 5, mayRequest())
	stale := (&daySum{firstId: "CP/2025/05/02/00/00/00", cons: []float64{1e6}}).encode()
	require.NoError(t, db.PutDaySum("DAY/2025/05/02", stale))

	viper.Set(daySumsCheckRateKey, 1)
	t.Cleanup(func() { viper.Set(daySumsCheckRateKey, nil) })
	pick := pickSample
	pickSample = func(int) int { return 1 } // 2 May
	t.Cleanup(func() { pickSample = pick })
	logs := logcapture.Capture(t)

	assert.Equal(t, want, periodReport(t, db, 'M', 2025, 5, mayRequest()))
	assert.Contains(t, logs.String(), "day sum differs from its rows")
	assert.True(t, strings.Contains(logs.String(), "DAY/2025/05/02") && strings.Contains(logs.String(), "RC100289"))
	_, err := db.GetDaySum("DAY/2025/05/02")
	assert.ErrorIs(t, err, ebow.ErrNotFound)

	logs = logcapture.Capture(t)
	periodReport(t, db, 'M', 2025, 5, mayRequest())
	assert.NotContains(t, logs.String(), "differs", "a correct sum passes the check")
}

// A segment outside the year (YM13) and a community without meta record take the rows and store nothing.
func TestDaySumsOnlyForValidPeriods(t *testing.T) {
	db := rowStore(t, yearRows(), yearMeta()...)
	setDaySums(t, true)
	periodReport(t, db, 'M', 2024, 13, mayRequest())
	periodReport(t, db, 'Q', 2024, 5, mayRequest())
	assert.Zero(t, storedDaySums(t, db))

	empty, err := ebow.OpenStorageTest("TE100290", "RC100290", t.TempDir())
	require.NoError(t, err)
	defer empty.CloseTestDriver()
	periodReport(t, empty, 'M', 2025, 5, mayRequest())
	assert.Zero(t, storedDaySums(t, empty))
}

// A report stores no empty sums after the last day with rows of its period: none for years without data.
func TestDaySumsNoEmptySumsWithoutData(t *testing.T) {
	db := rowStore(t, yearRows(), yearMeta()...)
	for _, year := range []int{1900, 2024, 5000, 50000} {
		setDaySums(t, false)
		want := periodReport(t, db, 'Y', year, 0, mayRequest())
		setDaySums(t, true)
		assert.Equal(t, want, periodReport(t, db, 'Y', year, 0, mayRequest()), "year %d", year)
		assert.Zero(t, storedDaySums(t, db), "year %d", year)
	}
}

// decodeDayHours alone refuses another version and an entry that ends within the row ids or the hours.
func TestDecodeDayHoursRejects(t *testing.T) {
	valid := (&daySum{firstId: "CP/2025/10/26/00/00/00", lastId: "CP/2025/10/26/23/45/00"}).encode()
	hoursEnd := 1 + 2 + len("CP/2025/10/26/00/00/00") + 2 + len("CP/2025/10/26/23/45/00") + 24*hourSize
	_, _, err := decodeDayHours(valid[:hoursEnd])
	require.NoError(t, err, "the hours alone are enough")
	old := append([]byte{daySumVersion - 1}, valid[1:]...)
	for name, b := range map[string][]byte{"older version": old, "within the ids": valid[:5],
		"within the hours": valid[:hoursEnd-1]} {
		_, _, err := decodeDayHours(b)
		assert.ErrorIs(t, err, errDaySumFormat, name)
	}
}
