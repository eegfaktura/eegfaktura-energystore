package calculation

import (
	"encoding/binary"
	"errors"
	"math"
	"time"

	"at.ourproject/energystore/internal/logging/glog"
	"at.ourproject/energystore/store"
	"at.ourproject/energystore/store/ebow"
)

// Dashboard queries from the day sums (concept "Tagessummen im energystore (v1)", stage 2, platform#289):
// /summary, /load-curve-report, /intra-day-report and /combined-report read the hour values of the day sums
// (store.HourValues) instead of the rows, with daysums.enabled on and a period of at most 12 months. A load
// curve of quarter hours (one day, over 12 months) and longer periods read the rows as before. A missing day
// sum is computed and stored as for the energy report.

// fromHours returns c as a store.HoursConsumer if it runs from the hour values.
func fromHours(c store.EnergyConsumer, start, end time.Time) (store.HoursConsumer, bool) {
	hc, ok := c.(store.HoursConsumer)
	return hc, ok && hc.TakesHours() && daySumsEnabled() && start.AddDate(0, 12, 0).Add(time.Minute).After(end)
}

// queryHours runs c over the day sums of the days of start..end (local dates, as store.Engine reads the rows).
func queryHours(tenant, ecid string, c store.HoursConsumer, start, end time.Time) error {
	db, err := ebow.OpenStorage(tenant, ecid)
	if err != nil {
		return err
	}
	defer db.Close()

	first := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.Local)
	last := time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, time.Local)
	sums, err := loadDaySums(db, AllocDynamicV2, first, last, func(b []byte) (*daySum, error) {
		d, _, err := decodeDayHours(b) // row ids and hours only, not the 25 kB of the meters (VIERE size)
		return d, err
	}, nil)
	if err != nil {
		return err
	}
	days := make([]store.DayHours, len(sums))
	for i, d := range sums {
		days[i] = store.DayHours{Day: first.AddDate(0, 0, i), FirstId: d.firstId, Hours: &d.hours}
	}
	return store.QueryHours(db, c, end, days)
}

// dashboardReport returns the result of c from the hour values, or rows() when c does not run from them.
func dashboardReport(name string, c store.EnergyConsumer, tenant, ecid string, start, end time.Time,
	rows func() ([]interface{}, error)) ([]interface{}, error) {
	hc, ok := fromHours(c, start, end)
	if !ok {
		return rows()
	}
	sm := time.Now()
	if err := queryHours(tenant, ecid, hc, start, end); err != nil && !errors.Is(err, ebow.ErrNoRows) {
		return nil, err
	}
	glog.V(5).Infof("Query %s from day sums took %v (%s)", name, time.Since(sm).Seconds(), tenant)
	return hc.GetResult(), nil
}

// IntraDayReport is store.QueryIntraDayReport, from the hour values where it can.
func IntraDayReport(tenant, ecid string, start, end time.Time) ([]interface{}, error) {
	c, _ := store.NewIntraDayFunction()
	return dashboardReport("Intra Day Report", c, tenant, ecid, start, end, func() ([]interface{}, error) {
		return store.QueryIntraDayReport(tenant, ecid, start, end)
	})
}

// LoadCurveReport is store.QueryLoadCurveReport, from the hour values where it can.
func LoadCurveReport(tenant, ecid string, start, end time.Time) ([]interface{}, error) {
	return dashboardReport("Load Curve Report", store.NewPeriodLoadCurve(start, end), tenant, ecid, start, end,
		func() ([]interface{}, error) { return store.QueryLoadCurveReport(tenant, ecid, start, end) })
}

// CombinedReports is store.QueryCombinedReports, from the hour values where every part can.
func CombinedReports(tenant, ecid string, reports []string, start, end time.Time) ([]interface{}, error) {
	c, _ := store.NewCombinedConsumers(reports, start, end)
	return dashboardReport("Combined Report", c, tenant, ecid, start, end, func() ([]interface{}, error) {
		return store.QueryCombinedReports(tenant, ecid, reports, start, end)
	})
}

// hourSize: one hour as Consumed, Allocated, Distributed, Produced, Unused as float64, QoVConsumer, QoVProducer as int32.
const hourSize = 5*8 + 2*4

// decodeDayHours reads the start of an entry: the row ids and the hours; rest is the remainder.
func decodeDayHours(b []byte) (d *daySum, rest []byte, err error) {
	d, b, err = decodeDayIds(b)
	if err != nil {
		return nil, nil, err
	}
	if b, ok := decodeHours(b, &d.hours); ok {
		return d, b, nil
	}
	return nil, nil, errDaySumFormat
}

// decodeDayIds reads the version and the first and last row id of an encoded day sum and returns the rest of b,
// which starts with the hours.
func decodeDayIds(b []byte) (d *daySum, rest []byte, err error) {
	if len(b) < 1 || b[0] != daySumVersion {
		return nil, nil, errDaySumFormat
	}
	d = &daySum{}
	b = b[1:]
	for _, id := range []*string{&d.firstId, &d.lastId} {
		if len(b) < 2 {
			return nil, nil, errDaySumFormat
		}
		n := int(binary.LittleEndian.Uint16(b))
		if b = b[2:]; len(b) < n {
			return nil, nil, errDaySumFormat
		}
		*id, b = string(b[:n]), b[n:]
	}
	return d, b, nil
}

// encodeHours appends the 24 hours to buf, little endian.
func encodeHours(buf []byte, hours *[24]store.HourValues) []byte {
	for _, h := range hours {
		for _, f := range []float64{h.Consumed, h.Allocated, h.Distributed, h.Produced, h.Unused} {
			buf = binary.LittleEndian.AppendUint64(buf, math.Float64bits(f))
		}
		buf = binary.LittleEndian.AppendUint32(buf, uint32(int32(h.QoVConsumer)))
		buf = binary.LittleEndian.AppendUint32(buf, uint32(int32(h.QoVProducer)))
	}
	return buf
}

// decodeHours reads the 24 hours of encodeHours and returns the rest of b; ok is false if b is too short.
func decodeHours(b []byte, hours *[24]store.HourValues) (rest []byte, ok bool) {
	if len(b) < len(hours)*hourSize {
		return b, false
	}
	for i := range hours {
		h := &hours[i]
		for j, f := range []*float64{&h.Consumed, &h.Allocated, &h.Distributed, &h.Produced, &h.Unused} {
			*f = math.Float64frombits(binary.LittleEndian.Uint64(b[8*j:]))
		}
		h.QoVConsumer = int(int32(binary.LittleEndian.Uint32(b[40:])))
		h.QoVProducer = int(int32(binary.LittleEndian.Uint32(b[44:])))
		b = b[hourSize:]
	}
	return b, true
}
