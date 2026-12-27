package calculation

import (
	"errors"
	"time"

	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store"
	"at.ourproject/energystore/store/ebow"
	"at.ourproject/energystore/utils"
)

// Daily values (concept "Tagessummen im energystore (v1)", "v3: was in den energystore wandern kann",
// platform#289): POST /eeg/v2/{ecid}/daily gives per metering point and local day the value of every column with
// the number of quarter hours that arrived and their merged QoV, for any range of up to DailyMaxDays days, in one
// call. Caller: eegfaktura-v3, for the day level only (the monthly /report and /raw calls of DailySums.kt and the
// day values of energy_quality_daily; not its hour and quarter-hour qualities). The values are those of /report YM
// for the day, bit for bit.
//
// Memory: LoadDaily keeps, per day of the range, only the columns of the requested metering points (dailyReducer;
// all 2,500 metering points of a community over a year: about 26 MB, one: about 1.5 MB), Meter computes one meter
// entry from them; the endpoint writes each entry and drops it (rest/daily.go).

// DailyMaxDays bounds a request to a year, leap day included: v3 reads at most a year per view.
const DailyMaxDays = 366

// DailyMaxMeters bounds the meter entries of a request: about four times the metering points of the largest
// community (2,630 with the inactive ones, November 2026), so a point may come with a second window.
const DailyMaxMeters = 10000

// DailyMaxMeterDays bounds the CPU time of a request (and the size of its answer): meter entries times days. Not
// the memory any more: the answer is streamed. About 45 bytes of JSON per meter day, at most about 90 MB; the
// largest community over a year is about 960,000 meter days (0.6 s, measured with 912,500), over a month 25 times
// less.
const DailyMaxMeterDays = 2000000

// Daily holds the day sums of a request's range, one per local day from first on, in the compact form of its
// metering points (dailyReducer; idx: the compact index of each), with the time /report hands each day to its
// From/Until check.
type Daily struct {
	first   time.Time
	cpMeta  map[string]*model.CounterPointMeta
	idx     map[string]int
	at      []time.Time
	sums    []*daySum
	results []*calcResults
}

// LoadDaily reads the day sums of the local days first..last (computed from the rows with daysums.enabled off)
// for the metering points meters, keeping only their values. Without meters and for a community without meta
// record it reads no sums: no store work, and /report gives such a community no values.
func LoadDaily(tenant, ecid string, first, last time.Time, meters []string) (*Daily, error) {
	d := &Daily{first: first}
	if len(meters) == 0 {
		return d, nil
	}
	db, err := ebow.OpenStorageForRead(tenant, ecid)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	if d.cpMeta, _, err = store.GetMetaInfo(db); err != nil && !errors.Is(err, ebow.ErrNotFound) {
		return nil, err
	}
	if len(d.cpMeta) == 0 {
		return d, nil
	}
	r := &dailyReducer{}
	d.idx = map[string]int{}
	for _, id := range meters {
		meta, ok := d.cpMeta[id]
		if _, seen := d.idx[id]; seen || !ok {
			continue
		}
		switch meta.Dir {
		case model.CONSUMER_DIRECTION:
			d.idx[id], r.cons = len(r.cons), append(r.cons, meta.SourceIdx)
		case model.PRODUCER_DIRECTION:
			d.idx[id], r.prod = len(r.prod), append(r.prod, meta.SourceIdx)
		}
	}
	if d.sums, err = dailySums(db, first, last, r); err != nil {
		return nil, err
	}
	for i, s := range d.sums {
		d.at = append(d.at, s.reportTime(first.AddDate(0, 0, i)))
		d.results = append(d.results, s.results())
	}
	return d, nil
}

// Meter computes the days of one meter entry with the window from..until (epoch ms, local days, both included):
// the days whose report time lies in the window (dayWindow, as /report YM). A metering point without meta record
// gets no direction and no columns; one whose columns LoadDaily did not load (not requested there, or a direction
// without columns) gets its direction and no days, never the values of another compact index. An error
// (errDailyGap) means the days are not consecutive; the compact form would shift every later value, so there is no
// answer then.
func (d *Daily) Meter(meterId string, from, until int64) (*model.DailyMeterValues, error) {
	out := &model.DailyMeterValues{MeterId: meterId, From: dateOf(from), Until: dateOf(until)}
	meta, ok := d.cpMeta[meterId]
	if !ok {
		return out, nil
	}
	dir := meta.Dir
	out.Direction = &dir
	idx, loaded := d.idx[meterId]
	if !loaded {
		return out, nil
	}
	start, n, err := d.days(newDayWindow(from, until))
	if err != nil {
		return nil, err
	}
	column := func() *model.DailyColumn {
		return &model.DailyColumn{Value: []float64{}, QuarterHours: []int{}, QoV: []int{}}
	}
	c := &out.Columns
	switch meta.Dir {
	case model.CONSUMER_DIRECTION:
		c.Consumption, c.Allocation, c.Utilization = column(), column(), column()
	case model.PRODUCER_DIRECTION:
		c.Production, c.Allocation = column(), column()
	}
	if n > 0 {
		date := d.first.AddDate(0, 0, start).Format(time.DateOnly)
		out.FirstDate = &date
	}
	for i := start; i < start+n; i++ {
		d.sums[i].appendMeterDay(c, meta.Dir, idx, d.results[i])
	}
	return out, nil
}

// Check returns the error Meter returns for the entry, without computing values: the endpoint checks every entry
// before the first byte.
func (d *Daily) Check(meterId string, from, until int64) error {
	if _, ok := d.idx[meterId]; !ok {
		return nil
	}
	_, _, err := d.days(newDayWindow(from, until))
	return err
}

var errDailyGap = errors.New("daily values: the days counted in a window are not consecutive")

// days returns the index of the first day the window counts and the number of days. They are consecutive: a
// day's report time lies within the day, so every day strictly between the window's first and last day counts,
// the first day counts, and only the last may be left out (261130-mm1). A gap (a report time outside its day,
// e.g. a corrupt sum) is errDailyGap.
func (d *Daily) days(w dayWindow) (start, n int, err error) {
	for i, at := range d.at {
		if !w.counts(at) {
			continue
		}
		if n > 0 && i != start+n {
			return 0, 0, errDailyGap
		}
		if n == 0 {
			start = i
		}
		n++
	}
	return start, n, nil
}

// dateOf is the local day of an epoch ms as "2006-01-02".
func dateOf(ms int64) string { return utils.TruncateToDay(time.UnixMilli(ms)).Format(time.DateOnly) }

// dailySums are the day sums of first..last, one per day, in the compact form of r; with the switch off
// computed from the rows and not stored.
func dailySums(db *ebow.BowStorage, first, last time.Time, r *dailyReducer) ([]*daySum, error) {
	if daySumsEnabled() {
		return loadDaySums(db, AllocDynamicV2, first, last, r.decode, r.reduce)
	}
	var sums []*daySum
	for day := first; !day.After(last); day = day.AddDate(0, 0, 1) {
		d, err := computeDaySum(db, AllocDynamicV2, day)
		if err != nil {
			return nil, err
		}
		sums = append(sums, r.reduce(d))
	}
	return sums, nil
}

// reportTime is the time /report YM hands the day to its day callback with (calcDailyScope, daySumScope), which
// it compares with From/Until: midnight on the 1st of the month and on a day without rows (no callback, the
// value stays 0), the time of the first row on every other day. So the Until day counts only with its 00:00 row
// (or on the 1st), as in /report (dayWindow: the known error energystore 261130-mm1, kept identical here; a fix
// changes both endpoints together).
func (d *daySum) reportTime(day time.Time) time.Time {
	if d.firstId == "" || day.Day() == 1 {
		return day
	}
	return d.first
}

// appendMeterDay appends the day of one metering point, compact index i (dailyReducer), to its columns, the
// values computed as participantReport adds a day to the empty intermediate values of /report YM: a consumer's
// rounded to 6 digits, a producer's added to 0.
func (d *daySum) appendMeterDay(c *model.DailyColumns, dir model.MeterDirection, i int, r *calcResults) {
	q := &d.quality
	switch dir {
	case model.CONSUMER_DIRECTION:
		value := func(m *model.Matrix) float64 { return utils.RoundToFixed(0+m.GetElm(i, 0), 6) }
		appendSlot(c.Consumption, q.consCount, q.consQoV, 3*i, value(r.rCons))
		appendSlot(c.Allocation, q.consCount, q.consQoV, 3*i+1, value(r.rShar))
		appendSlot(c.Utilization, q.consCount, q.consQoV, 3*i+2, value(r.rAlloc))
	case model.PRODUCER_DIRECTION:
		appendSlot(c.Production, q.prodCount, q.prodQoV, 2*i, 0+r.rProd.GetElm(i, 0))
		appendSlot(c.Allocation, q.prodCount, q.prodQoV, 2*i+1, 0+r.rDist.GetElm(i, 0))
	}
}
