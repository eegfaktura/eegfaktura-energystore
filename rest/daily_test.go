package rest_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"at.ourproject/energystore/internal/testsupport/apitest"
	"at.ourproject/energystore/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// POST /eeg/v2/{ecid}/daily (platform#289). The auth matrix (TestAuthMatrix) and the member rules
// (perMeter, memberClasses) cover it with the other routes; here: the answer, the range and the ecId.

// dailyBody asks for cp on the stored day (1 June 2026), as the other per-meter bodies, without a meter window.
func dailyBody(cp string) string {
	return `{"from":"2026-06-01","to":"2026-06-01","meters":[{"meterId":"` + cp + `"}]}`
}

// threeDays asks for cp from 31 May to 2 June 2026 without a meter window.
func threeDays(cp string) string {
	return `{"from":"2026-05-31","to":"2026-06-02","meters":[{"meterId":"` + cp + `"}]}`
}

func daily(t *testing.T, rec interface{ Bytes() []byte }) model.DailyAnswer {
	t.Helper()
	var r model.DailyAnswer
	require.NoError(t, json.Unmarshal(rec.Bytes(), &r))
	return r
}

func TestDailyAnswersAsReport(t *testing.T) {
	seed(t)
	h := apitest.Router()
	rec := apitest.Do(h, apitest.Request{Method: "POST", Path: "/eeg/v2/" + ecId + "/daily", Header: appHeader(), Body: threeDays(meter)})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	got := daily(t, rec.Body)
	require.Len(t, got.Meters, 1)
	m := got.Meters[0]
	assert.Equal(t, [2]string{"2026-05-31", "2026-06-02"}, [2]string{m.From, m.Until}, "no window: the whole range")
	require.NotNil(t, m.Direction)
	assert.Equal(t, model.CONSUMER_DIRECTION, *m.Direction)
	require.NotNil(t, m.FirstDate)
	assert.Equal(t, "2026-05-31", *m.FirstDate, "three days from 31 May")
	c := m.Columns.Consumption
	require.NotNil(t, c)
	assert.Equal(t, []int{0, 96, 0}, c.QuarterHours, "31 May and 2 June without rows")
	assert.Equal(t, []int{1, 1, 1}, c.QoV)
	assert.Equal(t, 0.0, c.Value[0])
	assert.Nil(t, m.Columns.Production)
	for _, col := range []*model.DailyColumn{m.Columns.Allocation, m.Columns.Utilization} {
		require.NotNil(t, col)
		assert.Len(t, col.Value, 3)
	}

	var report model.ReportResponse
	rec = apitest.Do(h, apitest.Request{Method: "POST", Path: "/eeg/v2/" + ecId + "/report", Header: appHeader(), Body: routes()[0].body})
	require.Equal(t, 200, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &report))
	in := report.ParticipantReports[0].Meters[0].Report.Intermediate
	assert.Equal(t, in.Consumption[0], c.Value[1])
	assert.Equal(t, in.Allocation[0], m.Columns.Allocation.Value[1])
	assert.Equal(t, in.Utilization[0], m.Columns.Utilization.Value[1])
}

func TestDailyRange(t *testing.T) {
	seed(t)
	h := apitest.Router()
	for body, want := range map[string]int{
		`{"from":"2026-01-01","to":"2026-12-31","meters":[]}`:                   200,
		`{"from":"2024-01-01","to":"2024-12-31","meters":[]}`:                   200, // leap year
		`{"from":"2026-01-01","to":"2027-01-01","meters":[]}`:                   200, // 366 days
		`{"from":"2026-01-01","to":"2027-01-02","meters":[]}`:                   400, // 367 days
		`{"from":"2026-06-02","to":"2026-06-01","meters":[]}`:                   400,
		`{"from":"2026-06-01","to":"2026-06-01","meters":[]}`:                   200,
		`{"from":"01.06.2026","to":"2026-06-01","meters":[]}`:                   400,
		`{"from":"2026-06-01","meters":[]}`:                                     400,
		`{"from":"2026-06-01","to":"2026-06-01","meters":[{"from":0}]}`:         400,
		`{"from":"2026-06-01","to":"2026-06-01","meters":[null]}`:               400,
		`{"from":"2026-06-01","to":"2026-06-01","meters":[{"meterId":"AT1"}]}`:  200,
		`{"from":"2026-06-01","to":"2026-06-01","meters":{"meterId":"AT1"}}`:    400,
		`{"from":"2026-06-01","to":"2026-06-01","meters":[{"meterId":"AT1"}],}`: 400,
		// the window of a meter: local days as the range, missing, "" or null for the range
		`{"from":"2026-06-01","to":"2026-06-01","meters":[{"meterId":"AT1","from":"2026-06-01","until":"2026-06-01"}]}`: 200,
		`{"from":"2026-06-01","to":"2026-06-01","meters":[{"meterId":"AT1","from":"","until":null}]}`:                   200,
		`{"from":"2026-06-01","to":"2026-06-01","meters":[{"meterId":"AT1","from":"2026-13-01"}]}`:                      400,
		`{"from":"2026-06-01","to":"2026-06-01","meters":[{"meterId":"AT1","until":"01.06.2026"}]}`:                     400,
		`{"from":"2026-06-01","to":"2026-06-01","meters":[{"meterId":"AT1","from":1780264800000}]}`:                     400, // epoch ms no more
	} {
		rec := apitest.Do(h, apitest.Request{Method: "POST", Path: "/eeg/v2/" + ecId + "/daily", Header: appHeader(), Body: body})
		assert.Equal(t, want, rec.Code, "%s: %s", body, rec.Body.String())
	}
}

// A request without meters gets "meters": [], not null.
func TestDailyWithoutMeters(t *testing.T) {
	seed(t)
	rec := apitest.Do(apitest.Router(), apitest.Request{Method: "POST", Path: "/eeg/v2/" + ecId + "/daily", Header: appHeader(),
		Body: `{"from":"2026-06-01","to":"2026-06-01"}`})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"from":"2026-06-01","to":"2026-06-01","meters":[]}`, rec.Body.String())
}

// An unknown and an invalid ecId get the answer /report gives them.
func TestDailyEcIdAsReport(t *testing.T) {
	seed(t)
	h := apitest.Router()
	for _, ec := range []string{"RC100009", "-ab"} {
		report := apitest.Do(h, apitest.Request{Method: "POST", Path: "/eeg/v2/" + ec + "/report", Header: appHeader(), Body: routes()[0].body})
		rec := apitest.Do(h, apitest.Request{Method: "POST", Path: "/eeg/v2/" + ec + "/daily", Header: appHeader(), Body: dailyBody(meter)})
		assert.Equal(t, report.Code, rec.Code, "%s: %s", ec, rec.Body.String())
		if rec.Code == 200 {
			m := daily(t, rec.Body).Meters[0]
			assert.Nil(t, m.FirstDate, "%s: no energy, no days", ec)
			assert.Equal(t, model.DailyColumns{}, m.Columns, "%s: no energy, no columns", ec)
		}
	}
}

// A member reads its own meter only for the days it was its own; an explicit window is cut the same way.
func TestDailyMemberWindow(t *testing.T) {
	b := startBackendWindow(t, `"2026-06-01"`, `"2026-06-01"`)
	h := memberRouter(t, b.URL)
	for _, body := range []string{threeDays(meter),
		`{"from":"2026-05-31","to":"2026-06-02","meters":[{"meterId":"` + meter + `","from":"2026-05-31","until":"2026-06-02"}]}`} {
		rec := send(h, memberAuth, "POST", "/eeg/v2/"+ecId+"/daily", body)
		require.Equal(t, 200, rec.Code, rec.Body.String())
		m := daily(t, rec.Body).Meters[0]
		assert.Equal(t, [2]string{"2026-06-01", "2026-06-01"}, [2]string{m.From, m.Until})
		require.NotNil(t, m.FirstDate)
		assert.Equal(t, "2026-06-01", *m.FirstDate)
		assert.Len(t, m.Columns.Consumption.Value, 1)
	}
}

// Size limits: a body over 4 MB, more than 10,000 meter entries and more than 2,000,000 meter days are refused
// with 400.
func TestDailyLimits(t *testing.T) {
	seed(t)
	h := apitest.Router()
	metersTo := func(n int, to string) string {
		var b strings.Builder
		b.WriteString(`{"from":"2026-01-01","to":"` + to + `","meters":[`)
		for i := 0; i < n; i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, `{"meterId":"AT%031d"}`, i)
		}
		b.WriteString(`]}`)
		return b.String()
	}
	big := `{"from":"2026-06-01","to":"2026-06-01","meters":[],"x":"` + strings.Repeat("a", 4<<20) + `"}`
	for name, c := range map[string]struct {
		body string
		want int
	}{
		"body over 4 MB": {big, 400},
		"10,001 meters":  {metersTo(10001, "2026-01-01"), 400},
		"10,000 meters":  {metersTo(10000, "2026-01-01"), 200},
		// 2026-01-01..2026-12-31 is 365 days: 5,480 × 365 = 2,000,200 (the March and October days count once)
		"2,000,200 meter days": {metersTo(5480, "2026-12-31"), 400},
	} {
		rec := apitest.Do(h, apitest.Request{Method: "POST", Path: "/eeg/v2/" + ecId + "/daily", Header: appHeader(), Body: c.body})
		assert.Equal(t, c.want, rec.Code, "%s: %s", name, truncate(rec.Body.String()))
	}
}
