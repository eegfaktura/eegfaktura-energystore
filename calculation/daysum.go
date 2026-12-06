package calculation

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"math/rand"
	"time"

	"github.com/spf13/viper"

	"at.ourproject/energystore/internal/logging/glog"
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store"
	"at.ourproject/energystore/store/ebow"
	"at.ourproject/energystore/utils"
)

// Day sums (concept "Tagessummen im energystore (v1)", approach B, platform#289): the report keeps what
// calcDailyScope hands to the day callback for one calendar day, so a later report reads one entry per day
// instead of 96 rows with the values of every metering point. Settings:
//   - daysums.enabled (default true): read and store day sums; off, the report reads the rows as before.
//     Writing rows drops the sums of their days in either case (store/ebow/daysum.go).
//   - daysums.checkRate (default 0.01): share of reports that compute one stored day again from its rows.
const (
	daySumsEnabledKey   = "daysums.enabled"
	daySumsCheckRateKey = "daysums.checkRate"
	// daySumVersion: bump it on every change to the per-day calculation (appendResults, AllocDynamicV2, the
	// 6-digit rounding of appendEnergyToParticipantMeter, store.HourValues.AddLine) or to the encoding. A stored
	// sum of another version is computed again and overwritten; without the bump the report would read the old
	// values. 2: last row id and hour values (stage 2). 3: quarter hours and QoV per value column
	// (daysum_quality.go). 4: the hour QoV is the worst of every value column (store.mergeQoV, #30).
	daySumVersion = 4
	// daySumRowPrefix: day sums are sums of the CP rows, the rows SetLinesRaw drops them for.
	daySumRowPrefix = "CP"
)

func init() {
	viper.SetDefault(daySumsEnabledKey, true)
	viper.SetDefault(daySumsCheckRateKey, 0.01)
}

// pickSample chooses the day the check computes again; tests replace it.
var pickSample = rand.Intn

// daySum is the day callback's input of one day: the rounded consumer values and the producer values, by
// SourceIdx (by compact index after dailyReducer, for /daily), and the first row of the day, whose time the
// callback compares with From/Until. A day without rows has no first row and no values. The id of the last row and
// the hour values are for the dashboard queries (daysum_dashboard.go), the quality for the daily values (daily.go).
type daySum struct {
	firstId, lastId               string
	first                         time.Time
	cons, shar, alloc, prod, dist []float64
	hours                         [24]store.HourValues
	quality                       dayQuality
}

func daySumsEnabled() bool { return viper.GetBool(daySumsEnabledKey) }

func daySumCheckRate() float64 { return viper.GetFloat64(daySumsCheckRateKey) }

// encode: version byte, first and last row id (uint16 length each), the hours (encodeHours, first, so the
// dashboard queries read only them), then cons, shar, alloc, prod, dist as uint32 length and float64 values,
// then the quality (dayQuality.encode), little endian.
func (d *daySum) encode() []byte {
	buf := []byte{daySumVersion}
	for _, id := range []string{d.firstId, d.lastId} {
		buf = binary.LittleEndian.AppendUint16(buf, uint16(len(id)))
		buf = append(buf, id...)
	}
	buf = encodeHours(buf, &d.hours)
	for _, v := range [][]float64{d.cons, d.shar, d.alloc, d.prod, d.dist} {
		buf = binary.LittleEndian.AppendUint32(buf, uint32(len(v)))
		for _, f := range v {
			buf = binary.LittleEndian.AppendUint64(buf, math.Float64bits(f))
		}
	}
	return d.quality.encode(buf)
}

var errDaySumFormat = errors.New("day sum: unknown format")

func decodeDaySum(b []byte) (*daySum, error) { return decodeEntry(b, nil) }

// decodeEntry reads an entry of encode, the one place that knows the layout. Without r it reads everything; with
// r (dailyReducer, /daily) it skips the hours and keeps only r's metering points in its compact layout.
func decodeEntry(b []byte, r *dailyReducer) (*daySum, error) {
	d, b, err := decodeDayIds(b)
	if err != nil {
		return nil, err
	}
	var cons, prod []int // nil: all
	ok := true
	if r == nil {
		b, ok = decodeHours(b, &d.hours)
	} else {
		cons, prod = append([]int{}, r.cons...), append([]int{}, r.prod...) // never nil: none requested is none
		if ok = len(b) >= 24*hourSize; ok {
			b = b[24*hourSize:]
		}
	}
	for k, v := range []*[]float64{&d.cons, &d.shar, &d.alloc, &d.prod, &d.dist} {
		pick := cons
		if k >= 3 {
			pick = prod
		}
		if ok {
			*v, b, ok = decodeFloats(b, pick)
		}
	}
	q := &d.quality
	for k, v := range []*[]uint8{&q.consCount, &q.consQoV, &q.prodCount, &q.prodQoV} {
		pick, width := cons, 3
		if k >= 2 {
			pick, width = prod, 2
		}
		if ok {
			*v, b, ok = decodeBytes(b, pick, width)
		}
	}
	if !ok || len(b) != 0 {
		return nil, errDaySumFormat
	}
	if d.firstId != "" {
		if d.first, err = utils.ConvertRowIdToTime(daySumRowPrefix, d.firstId); err != nil {
			return nil, errDaySumFormat
		}
	}
	return d, nil
}

// decodeFloats reads a uint32 length and as many float64 values; pick nil keeps all, otherwise the values at
// pick (0 past the end).
func decodeFloats(b []byte, pick []int) (vals []float64, rest []byte, ok bool) {
	if len(b) < 4 {
		return nil, b, false
	}
	l := int(binary.LittleEndian.Uint32(b))
	if b = b[4:]; len(b) < 8*l {
		return nil, b, false
	}
	at := func(i int) float64 { return math.Float64frombits(binary.LittleEndian.Uint64(b[8*i:])) }
	if pick == nil {
		vals = make([]float64, l)
		for i := range vals {
			vals[i] = at(i)
		}
	} else {
		vals = make([]float64, len(pick))
		for j, i := range pick {
			if i < l {
				vals[j] = at(i)
			}
		}
	}
	return vals, b[8*l:], true
}

// decodeBytes reads a uint32 length and as many quality bytes; pick nil keeps all, otherwise the width columns
// of every index in pick (pickCols).
func decodeBytes(b []byte, pick []int, width int) (vals []uint8, rest []byte, ok bool) {
	if len(b) < 4 {
		return nil, b, false
	}
	n := int(binary.LittleEndian.Uint32(b))
	if b = b[4:]; len(b) < n {
		return nil, b, false
	}
	if pick == nil {
		return append([]uint8(nil), b[:n]...), b[n:], true
	}
	return pickCols(b[:n], pick, width), b[n:], true
}

// results are the day's values as the day callback takes them; a SourceIdx past the end reads 0.
func (d *daySum) results() *calcResults {
	vector := func(v []float64) *model.Matrix { return model.MakeMatrix(v, len(v), 1) }
	return &calcResults{rCons: vector(d.cons), rShar: vector(d.shar), rAlloc: vector(d.alloc),
		rProd: vector(d.prod), rDist: vector(d.dist)}
}

// computeDaySum runs the loop of calcDailyScope over the rows of one day. The matrices grow with the rows
// (no meta sizing), so the sum depends on the rows only; a metering point added later reads 0 in it.
func computeDaySum(db *ebow.BowStorage, allocFunc AllocationHandlerV2, day time.Time) (*daySum, error) {
	iter := db.GetLinePrefix(ebow.DayRowPrefix(daySumRowPrefix, day))
	defer iter.Close()
	d := &daySum{}
	results := newCalcResult(&model.CounterPointMetaInfo{})
	var _line model.RawSourceLine
	for iter.Next(&_line) {
		line := _line.Copy(0)
		ts, err := utils.ConvertRowIdToTime(daySumRowPrefix, line.Id)
		if err != nil {
			continue
		}
		if d.firstId == "" {
			d.firstId, d.first = line.Id, ts
		}
		d.lastId = line.Id
		d.hours[ts.Hour()].AddLine(&line)
		d.quality.addLine(&line)
		if err := appendResults(&line, allocFunc, results); err != nil {
			return nil, err
		}
	}
	if err := iter.Err(); err != nil {
		return nil, err
	}
	// the rounding of appendEnergyToParticipantMeter; it is idempotent, so rounding again there keeps the values
	d.cons = results.rCons.RoundToFixed(6).Elements
	d.shar = results.rShar.RoundToFixed(6).Elements
	d.alloc = results.rAlloc.RoundToFixed(6).Elements
	d.prod, d.dist = results.rProd.Elements, results.rDist.Elements
	return d, nil
}

// lazyDaySum computes a day without a stored sum and stores it, under TryLockWrites: a writer cannot change
// the rows between reading and storing. With the lock taken the report computes the day, stores nothing and
// does not wait. A day without rows is stored only with storeEmpty.
func lazyDaySum(db *ebow.BowStorage, allocFunc AllocationHandlerV2, day time.Time, storeEmpty bool) (*daySum, error) {
	unlock, ok := db.TryLockWrites()
	if !ok {
		return computeDaySum(db, allocFunc, day)
	}
	defer unlock()
	return storeDaySum(db, allocFunc, day, storeEmpty)
}

// loadDaySums returns the day sums of first..last, one per day: stored ones read without a lock, missing
// ones computed (and stored where possible). A day without rows is stored only before the last day with rows
// of the period: no sums for years without data or for days not delivered yet. For daySumCheckRate of the
// reports one stored day is checked. decode reads a stored sum (decodeDaySum, or decodeDayHours for the hours);
// each stored entry is decoded as it is read and not kept. reduce, if not nil, turns a computed sum into the
// form decode gives (dailyReducer).
func loadDaySums(db *ebow.BowStorage, allocFunc AllocationHandlerV2, first, last time.Time,
	decode func([]byte) (*daySum, error), reduce func(*daySum) *daySum) ([]*daySum, error) {
	if reduce == nil {
		reduce = func(d *daySum) *daySum { return d }
	}
	stored := map[string]*daySum{}
	err := db.EachDaySum(ebow.DaySumKey(first), ebow.DaySumKey(last), func(key string, raw []byte) error {
		if d, err := decode(raw); err == nil {
			stored[key] = d
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var sums []*daySum
	var fromStore, emptyComputed []int
	for day := first; !day.After(last); day = day.AddDate(0, 0, 1) {
		if d, ok := stored[ebow.DaySumKey(day)]; ok {
			fromStore = append(fromStore, len(sums))
			sums = append(sums, d)
			continue
		}
		full, err := lazyDaySum(db, allocFunc, day, false)
		if err != nil {
			return nil, err
		}
		d := reduce(full)
		if d.firstId == "" {
			emptyComputed = append(emptyComputed, len(sums))
		}
		sums = append(sums, d)
	}
	lastWithRows := -1
	for i, d := range sums {
		if d.firstId != "" {
			lastWithRows = i
		}
	}
	for _, i := range emptyComputed {
		if i > lastWithRows {
			break
		}
		// computed again under the lock: rows written since the first pass must not be stored as empty
		if _, err := lazyDaySum(db, allocFunc, first.AddDate(0, 0, i), true); err != nil {
			return nil, err
		}
	}
	if len(fromStore) > 0 && rand.Float64() < daySumCheckRate() {
		i := fromStore[pickSample(len(fromStore))]
		if fresh := checkDaySum(db, allocFunc, first.AddDate(0, 0, i)); fresh != nil {
			sums[i] = reduce(fresh)
		}
	}
	return sums, nil
}

// checkDaySum computes a stored day again from its rows. On a difference it logs an error, drops the stored
// sum and returns the computed one. It skips the check while a writer holds the lock (the rows may change).
func checkDaySum(db *ebow.BowStorage, allocFunc AllocationHandlerV2, day time.Time) *daySum {
	unlock, ok := db.TryLockWrites()
	if !ok {
		return nil
	}
	defer unlock()
	key := ebow.DaySumKey(day)
	raw, err := db.GetDaySum(key)
	if err != nil {
		return nil
	}
	fresh, err := computeDaySum(db, allocFunc, day)
	if err != nil {
		glog.Warningf("day sum not checked tenant=%s ecId=%s day=%s: %v", db.GetTenant(), db.GetEcId(), key, err)
		return nil
	}
	if bytes.Equal(raw, fresh.encode()) {
		return nil
	}
	glog.Errorf("day sum differs from its rows, discarded tenant=%s ecId=%s day=%s", db.GetTenant(), db.GetEcId(), key)
	if err := db.DeleteDaySum(key); err != nil {
		glog.Errorf("day sum %s not discarded tenant=%s ecId=%s: %v", key, db.GetTenant(), db.GetEcId(), err)
	}
	return fresh
}

// daySumScope hands the day sums to dayCb like calcDailyScope hands the rows' days: the first day runs with
// startDay as its date, every other day with the time of its first row, a day without rows not at all
// (except an empty first day, which runs with zeros).
func daySumScope(sums []*daySum, metaInfo *model.CounterPointMetaInfo, startDay time.Time, dayCb dayCallback) error {
	day := startDay
	results := newCalcResult(metaInfo)
	for _, d := range sums {
		if d.firstId == "" {
			continue
		}
		if d.first.YearDay() != day.YearDay() {
			if err := dayCb(day, results, nil); err != nil {
				glog.Errorf("Error Daily Summary: %s", err.Error())
			}
			day = d.first
		}
		results = d.results()
	}
	return dayCb(day, results, nil)
}

// calcPeriod runs the report of one period of year, first..last, from the day sums or, with time windows (ZVT),
// the switch off, a segment outside the year or no meta record (no data ever imported), from the CP rows of
// rows() as before.
func calcPeriod(db *ebow.BowStorage, report *model.ReportResponse, allocFunc AllocationHandlerV2, year int,
	first, last time.Time, rows func() ebow.IRange, switchIntermediate func(time.Time) int) error {
	cpMeta, metaInfo, err := store.GetMetaInfo(db)
	if err != nil {
		return err
	}
	reportValues := ConvertToMeterMap(report)
	if first.Year() == year && len(cpMeta) > 0 && len(distinctWindowRanges(reportValues.meters)) == 0 &&
		daySumsEnabled() {
		sums, err := loadDaySums(db, allocFunc, first, last, decodeDaySum, nil)
		if err != nil {
			return err
		}
		return participantReport(&reportValues, cpMeta, switchIntermediate, func(dayCb dayCallback) error {
			return daySumScope(sums, metaInfo, first, dayCb)
		})
	}
	iter := rows()
	defer iter.Close()
	return calcParticipantReport(iter, &reportValues, allocFunc, cpMeta, metaInfo, daySumRowPrefix, first, switchIntermediate)
}
