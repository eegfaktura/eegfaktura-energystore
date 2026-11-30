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

// DailyMaxDays bounds a request to a year, leap day included: v3 reads at most a year per view.
const DailyMaxDays = 366

// DailyMaxMeters bounds the meter entries of a request: about four times the metering points of the largest
// community (2,630 with the inactive ones, November 2026), so a point may come with a second window.
const DailyMaxMeters = 10000

// DailyMaxMeterDays bounds the answer: meter entries times days. One meter day is about 170 bytes of JSON, so
// at most about 340 MB; the largest community over a year is about 960,000 (165 MB), over a month 25 times less.
const DailyMaxMeterDays = 2000000

// DailyValues fills the Days of meters for the local days first..last from the day sums (computed from the rows
// with daysums.enabled off). A metering point without meta record (no energy received yet) and a community
// without any meta record get no days, as /report gives them no values.
func DailyValues(tenant, ecid string, first, last time.Time, meters []*model.DailyMeter) error {
	if len(meters) == 0 {
		return nil
	}
	windows := make([]dayWindow, len(meters))
	for i, m := range meters {
		m.Days = []model.DailyDay{}
		windows[i] = newDayWindow(m.From, m.Until)
	}
	db, err := ebow.OpenStorage(tenant, ecid)
	if err != nil {
		return err
	}
	defer db.Close()

	cpMeta, _, err := store.GetMetaInfo(db)
	if err != nil && !errors.Is(err, ebow.ErrNotFound) {
		return err
	}
	if len(cpMeta) == 0 {
		return nil
	}
	sums, err := dailySums(db, first, last)
	if err != nil {
		return err
	}
	for i, d := range sums {
		day := first.AddDate(0, 0, i)
		at, date, results := d.reportTime(day), day.Format(time.DateOnly), d.results()
		for j, m := range meters {
			if meta, ok := cpMeta[m.MeterId]; ok && windows[j].counts(at) {
				m.Days = append(m.Days, d.meterDay(date, meta, results))
			}
		}
	}
	return nil
}

// dailySums are the day sums of first..last, one per day; with the switch off computed from the rows and not
// stored.
func dailySums(db *ebow.BowStorage, first, last time.Time) ([]*daySum, error) {
	if daySumsEnabled() {
		return loadDaySums(db, AllocDynamicV2, first, last, decodeDaySum)
	}
	var sums []*daySum
	for day := first; !day.After(last); day = day.AddDate(0, 0, 1) {
		d, err := computeDaySum(db, AllocDynamicV2, day)
		if err != nil {
			return nil, err
		}
		sums = append(sums, d)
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

// meterDay is the day of one metering point, its values computed as participantReport adds a day to the empty
// intermediate values of /report YM: a consumer's rounded to 6 digits, a producer's added to 0.
func (d *daySum) meterDay(date string, meta *model.CounterPointMeta, r *calcResults) model.DailyDay {
	out := model.DailyDay{Date: date}
	q, i := &d.quality, meta.SourceIdx
	switch meta.Dir {
	case model.CONSUMER_DIRECTION:
		value := func(m *model.Matrix) float64 { return utils.RoundToFixed(0+m.GetElm(i, 0), 6) }
		out.Consumption = slot(q.consCount, q.consQoV, 3*i, value(r.rCons))
		out.Allocation = slot(q.consCount, q.consQoV, 3*i+1, value(r.rShar))
		out.Utilization = slot(q.consCount, q.consQoV, 3*i+2, value(r.rAlloc))
	case model.PRODUCER_DIRECTION:
		out.Production = slot(q.prodCount, q.prodQoV, 2*i, 0+r.rProd.GetElm(i, 0))
		out.Allocation = slot(q.prodCount, q.prodQoV, 2*i+1, 0+r.rDist.GetElm(i, 0))
	}
	return out
}
