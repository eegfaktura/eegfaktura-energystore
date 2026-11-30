package calculation

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"at.ourproject/energystore/internal/testsupport"
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store/ebow"
	"at.ourproject/energystore/utils"
)

// Stage 2 of the concept "Tagessummen im energystore (v1)": the dashboard queries from the hour values of the
// day sums give the results of the rows within 1e-6 kWh per value, with the same segments, names, counts and
// order. Only the quality of the summary changes: it counts the last consumer and producer of a row too
// (decision on open question 7b).

const (
	dashTenant = "TE100289"
	dashEcId   = "RC100289"
	dashDelta  = 1e-6 // kWh per value
	dashLastQH = "CP/2025/12/01/00/00/00"
)

// dashRows builds 2025 up to the row last (included) as the importer stores it: local wall-clock ids, the
// autumn double hour summed into one row, the spring hour missing. No rows on 1 Jan (the first row is a
// Thursday), 1 Apr, 1 and 15 Jun; no 00:00 row on 20 Aug; consumer 2 joins on 10 May (shorter rows before).
// Qualities mostly 1, some 0, 2 and 3; none in February.
func dashRows(last string) []*model.RawSourceLine {
	rnd := rand.New(rand.NewSource(2892))
	val := func(max float64) float64 { return float64(rnd.Int63n(int64(max*1e7))) / 1e7 }
	qov := func() int {
		switch r := rnd.Intn(4000); {
		case r < 2:
			return 3
		case r < 6:
			return 2
		case r < 7:
			return 0
		}
		return 1
	}
	skipDays := map[string]bool{"2025/01/01": true, "2025/04/01": true, "2025/06/01": true, "2025/06/15": true}
	join := time.Date(2025, 5, 10, 0, 0, 0, 0, time.Local)
	byId := map[string]*model.RawSourceLine{}
	var lines []*model.RawSourceLine
	for ts := time.Date(2025, 1, 1, 0, 0, 0, 0, time.Local); ; ts = ts.Add(15 * time.Minute) {
		day := fmt.Sprintf("%.4d/%.2d/%.2d", ts.Year(), ts.Month(), ts.Day())
		id := fmt.Sprintf("CP/%s/%.2d/%.2d/00", day, ts.Hour(), ts.Minute())
		if id > last {
			return lines
		}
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
			if ts.Month() != time.February {
				l.QoVConsumers, l.QoVProducers = make([]int, 3*consumers), make([]int, 4)
			}
			byId[id] = l
			lines = append(lines, l)
		}
		for i := range l.Consumers {
			l.Consumers[i] += val(0.5)
		}
		for i := range l.Producers {
			l.Producers[i] += val(3)
		}
		for _, q := range [][]int{l.QoVConsumers, l.QoVProducers} {
			for i := range q {
				q[i] = qov()
			}
		}
	}
}

func dashMeta() []*model.CounterPointMeta {
	m := func(name string, idx int, dir model.MeterDirection, from, until string) *model.CounterPointMeta {
		return &model.CounterPointMeta{ID: name, Name: name, SourceIdx: idx, Dir: dir,
			PeriodStart: from + " 00:00:00", PeriodEnd: until + " 23:45:00"}
	}
	return []*model.CounterPointMeta{
		m("C0", 0, model.CONSUMER_DIRECTION, "01.01.2025", "31.12.2025"),
		m("C1", 1, model.CONSUMER_DIRECTION, "01.01.2025", "20.08.2025"),
		m("C2", 2, model.CONSUMER_DIRECTION, "10.05.2025", "31.12.2025"),
		m("P0", 0, model.PRODUCER_DIRECTION, "01.01.2025", "31.12.2025"),
		m("P1", 1, model.PRODUCER_DIRECTION, "30.03.2025", "26.10.2025"),
	}
}

// dashStore opens the store of dashTenant/dashEcId through the pool, as the queries do, with lines.
func dashStore(t *testing.T, lines []*model.RawSourceLine) *ebow.BowStorage {
	t.Helper()
	db := testsupport.TempStore(t, dashTenant, dashEcId)
	require.NoError(t, db.SetMeta(&model.RawSourceMeta{Id: "cpmeta/0", CounterPoints: dashMeta(), NumberOfMetering: 5}))
	require.NoError(t, db.SetLines(lines))
	return db
}

// asJSON is a result as generic JSON; the parts of a combined report (in map order) are sorted by name.
func asJSON(t *testing.T, v interface{}) []interface{} {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	var out []interface{}
	require.NoError(t, json.Unmarshal(b, &out))
	name := func(v interface{}) string { s, _ := v.(map[string]interface{})["reportName"].(string); return s }
	sort.SliceStable(out, func(i, j int) bool { return name(out[i]) < name(out[j]) })
	return out
}

// requireClose: got has the shape, names, counts and qualities of want, and every value within dashDelta.
func requireClose(t *testing.T, want, got interface{}, path string) {
	t.Helper()
	switch w := want.(type) {
	case map[string]interface{}:
		g, ok := got.(map[string]interface{})
		require.True(t, ok, path)
		require.Len(t, g, len(w), path)
		for k := range w {
			requireClose(t, w[k], g[k], path+"."+k)
		}
	case []interface{}:
		g, ok := got.([]interface{})
		require.True(t, ok, path)
		require.Len(t, g, len(w), path)
		for i := range w {
			requireClose(t, w[i], g[i], fmt.Sprintf("%s[%d]", path, i))
		}
	case float64:
		require.InDelta(t, w, got, dashDelta, path)
	default:
		require.Equal(t, w, got, path)
	}
}

// commonQoV is the quality of the summary from the hour values: the worst value other than 1 of G.01 of all
// consumers (production of all producers) in the rows of the days first..last, 0 if there is none.
func commonQoV(lines []*model.RawSourceLine, first, last time.Time) [2]int {
	var cons, prod int
	from := fmt.Sprintf("CP/%.4d/%.2d/%.2d/", first.Year(), first.Month(), first.Day())
	until := fmt.Sprintf("CP/%.4d/%.2d/%.2d/~", last.Year(), last.Month(), last.Day())
	for _, l := range lines {
		if l.Id < from || l.Id > until {
			continue
		}
		for i := 0; i+2 < len(l.Consumers) && i < len(l.QoVConsumers); i += 3 {
			if v := l.QoVConsumers[i]; v != 1 {
				cons = max(cons, v)
			}
		}
		for i := 0; i+1 < len(l.Producers) && i < len(l.QoVProducers); i += 2 {
			if v := l.QoVProducers[i]; v != 1 {
				prod = max(prod, v)
			}
		}
	}
	return [2]int{cons, prod}
}

// withSummaryQoV sets the qualities of the summary in want (a summary or a combined report) to the common QoV.
func withSummaryQoV(want []interface{}, qov [2]int) []interface{} {
	for _, part := range want {
		m := part.(map[string]interface{})
		if data, ok := m["reportData"]; ok {
			if m["reportName"] == "summary" {
				withSummaryQoV(data.([]interface{}), qov)
			}
			continue
		}
		m["qoVConsumer"], m["qoVProducer"] = float64(qov[0]), float64(qov[1])
	}
	return want
}

type dashQuery struct {
	name string
	run  func(start, end time.Time) (interface{}, error)
}

var dashQueries = []dashQuery{
	{"intraday", func(s, e time.Time) (interface{}, error) { return IntraDayReport(dashTenant, dashEcId, s, e) }},
	{"loadcurve", func(s, e time.Time) (interface{}, error) { return LoadCurveReport(dashTenant, dashEcId, s, e) }},
	{"combined", func(s, e time.Time) (interface{}, error) {
		return CombinedReports(dashTenant, dashEcId, []string{"loadcurve", "intraday", "summary", "report"}, s, e)
	}},
}

// compareDashboard runs every query over every period from the rows (switch off), then from an empty and a
// filled day-sum store, and compares; combined (made of the others) over the first period and months only (CI time).
func compareDashboard(t *testing.T, db *ebow.BowStorage, lines []*model.RawSourceLine, periods [][2]time.Time) {
	for n, p := range periods {
		for _, q := range dashQueries {
			if q.name == "combined" && n > 0 && p[1].Sub(p[0]) > 31*24*time.Hour {
				continue
			}
			t.Run(fmt.Sprintf("%s %s-%s", q.name, p[0].Format("2006-01-02"), p[1].Format("2006-01-02")), func(t *testing.T) {
				t.Cleanup(func() { require.NoError(t, db.DropDaySums()) })
				setDaySums(t, false)
				rows, err := q.run(p[0], p[1])
				require.NoError(t, err)
				want := asJSON(t, rows)
				if q.name == "combined" {
					want = withSummaryQoV(want, commonQoV(lines, p[0], p[1]))
				}
				setDaySums(t, true)
				for i, state := range []string{"empty store", "filled store"} {
					got, err := q.run(p[0], p[1])
					require.NoError(t, err)
					requireClose(t, want, asJSON(t, got), state)
					if i == 0 && p[0].Year() == 2025 && (q.name == "intraday" || p[1].Sub(p[0]) > 24*time.Hour) {
						require.Positive(t, storedDaySums(t, db), "read from the hour values")
					}
				}
			})
		}
	}
}

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.Local) }

// dashMonths: first row on the 2nd, both DST switches, empty days, the end of the data and its single row.
var dashMonths = []time.Month{time.January, time.March, time.June, time.October, time.November, time.December}

// dashPeriods are the periods of the web (local midnight of the first and of the last day): year (month
// segments), half years (weeks), months (days), a year without data, a period over the year end,
// six weeks over the spring DST switch, the end of the data; one day (quarter hours of the load curve, rows).
// Under the race detector a selection that still passes every path: the year, the spring switch with its gap
// day, the end of the data, the autumn switch day and its month.
func dashPeriods() [][2]time.Time {
	if raceEnabled {
		return [][2]time.Time{
			{day(2025, 1, 1), day(2025, 12, 31)}, {day(2025, 3, 10), day(2025, 4, 20)},
			{day(2025, 11, 1), day(2025, 12, 10)}, {day(2025, 10, 26), day(2025, 10, 26).Add(23*time.Hour + 45*time.Minute)},
			{day(2025, 10, 1), day(2025, 10, 31)},
		}
	}
	periods := [][2]time.Time{
		{day(2025, 1, 1), day(2025, 12, 31)}, {day(2024, 1, 1), day(2024, 12, 31)},
		{day(2025, 1, 1), day(2025, 6, 30)}, {day(2025, 7, 1), day(2025, 12, 31)},
		{day(2024, 12, 1), day(2025, 11, 30)}, {day(2025, 3, 10), day(2025, 4, 20)},
		{day(2025, 11, 1), day(2025, 12, 10)}, {day(2025, 10, 26), day(2025, 10, 26).Add(23*time.Hour + 45*time.Minute)},
	}
	for _, m := range dashMonths {
		periods = append(periods, [2]time.Time{day(2025, m, 1), day(2025, m+1, 0)})
	}
	return periods
}

// The data end with a single row at Monday 1 Dec 00:00: the last segment of a load curve of days, weeks or months
// that starts there is reported from both paths (fixed error 261130-mm6).
func TestDashboardFromHours(t *testing.T) {
	lines := dashRows(dashLastQH)
	compareDashboard(t, dashStore(t, lines), lines, dashPeriods())
}

// The data end at 00:15: the last segment is reported.
func TestDashboardFromHoursLastSegment(t *testing.T) {
	lines := dashRows("CP/2025/12/01/00/15/00")
	compareDashboard(t, dashStore(t, lines), lines, [][2]time.Time{
		{day(2025, 11, 1), day(2025, 12, 10)}, {day(2025, 11, 20), day(2025, 12, 10)}, {day(2025, 12, 1), day(2025, 12, 31)},
	})
}

// Summary of every period code; its quality counts every meter (common QoV).
func TestDashboardSummaryFromHours(t *testing.T) {
	lines := dashRows(dashLastQH)
	db := dashStore(t, lines)
	type period struct {
		code          string
		year, segment int
	}
	periods := []period{{"Y", 2025, 0}, {"Y", 2024, 0}, {"YH", 2025, 1}, {"YH", 2025, 2}}
	periods = append(periods, period{"YQ", 2025, 1}, period{"YQ", 2025, 4})
	for _, m := range dashMonths {
		periods = append(periods, period{"YM", 2025, int(m)})
	}
	if raceEnabled { // a selection, see dashPeriods
		periods = []period{{"Y", 2025, 0}, {"YQ", 2025, 4}, {"YM", 2025, int(time.March)}}
	}
	for _, p := range periods {
		t.Run(fmt.Sprintf("%s%d-%d", p.code, p.year, p.segment), func(t *testing.T) {
			t.Cleanup(func() { require.NoError(t, db.DropDaySums()) })
			start, end, err := utils.PeriodToStartEndTime(p.year, p.segment, p.code)
			require.NoError(t, err)
			setDaySums(t, false)
			rows, err := EnergySummary(dashTenant, dashEcId, p.year, p.segment, p.code)
			require.NoError(t, err)
			want := withSummaryQoV(asJSON(t, rows), commonQoV(lines, start, end))
			setDaySums(t, true)
			for _, state := range []string{"empty store", "filled store"} {
				got, err := EnergySummary(dashTenant, dashEcId, p.year, p.segment, p.code)
				require.NoError(t, err)
				requireClose(t, want, asJSON(t, got), state)
			}
		})
	}
}
