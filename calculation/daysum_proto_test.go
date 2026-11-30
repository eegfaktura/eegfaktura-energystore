package calculation

// Prototype day sums (concept "Tagessummen im energystore (v1)", approach B, branch
// proto/tagessummen-2026-11-30). Throw-away code: it feeds the report from stored day sums through the
// unchanged report code (calcParticipantReport, calcDailyScope, appendEnergyToParticipantMeter) by swapping
// the row source periodLinePrefix/periodLineRange. A stored day sum goes in as one synthetic row per day:
// its consumer triples (consumption, share, allocation) and producer pairs (production, distribution) are
// the rounded day values, so the day callback sees exactly the values of today. ZVT windows are not covered.

import (
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store/ebow"
)

const daySumVersion = 1

// daySum is one entry DAY/jjjj/mm/tt: what goes into the day callback today, after the day rounding.
type daySum struct {
	firstId string // id of the first row of the day; the callback uses its time as the day's date
	rows    int
	cons    []float64 // per consumer (SourceIdx), rounded to 6 digits
	shar    []float64
	alloc   []float64
	prod    []float64 // per producer, unrounded
	dist    []float64
	hours   []float64 // stage 2: 24 × community (consumed, allocated, distributed, produced), unrounded; nil if off
}

func (d *daySum) encode() []byte {
	buf := []byte{daySumVersion}
	buf = binary.LittleEndian.AppendUint32(buf, uint32(d.rows))
	buf = binary.LittleEndian.AppendUint16(buf, uint16(len(d.firstId)))
	buf = append(buf, d.firstId...)
	for _, v := range [][]float64{d.cons, d.shar, d.alloc, d.prod, d.dist, d.hours} {
		buf = binary.LittleEndian.AppendUint32(buf, uint32(len(v)))
		for _, f := range v {
			buf = binary.LittleEndian.AppendUint64(buf, math.Float64bits(f))
		}
	}
	return buf
}

func decodeDaySum(b []byte) (*daySum, error) {
	if len(b) < 7 || b[0] != daySumVersion {
		return nil, fmt.Errorf("day sum: unknown format")
	}
	d := &daySum{rows: int(binary.LittleEndian.Uint32(b[1:]))}
	n := int(binary.LittleEndian.Uint16(b[5:]))
	d.firstId, b = string(b[7:7+n]), b[7+n:]
	for _, v := range []*[]float64{&d.cons, &d.shar, &d.alloc, &d.prod, &d.dist, &d.hours} {
		l := int(binary.LittleEndian.Uint32(b))
		b = b[4:]
		if l > 0 {
			*v = make([]float64, l)
			for i := range *v {
				(*v)[i] = math.Float64frombits(binary.LittleEndian.Uint64(b[8*i:]))
			}
		}
		b = b[8*l:]
	}
	return d, nil
}

// line is the day as one synthetic row for calcDailyScope.
func (d *daySum) line() model.RawSourceLine {
	at := func(v []float64, i int) float64 {
		if i < len(v) {
			return v[i]
		}
		return 0
	}
	nc := max(len(d.cons), len(d.shar), len(d.alloc))
	np := max(len(d.prod), len(d.dist))
	l := model.RawSourceLine{Id: d.firstId, Consumers: make([]float64, 3*nc), Producers: make([]float64, 2*np)}
	for i := 0; i < nc; i++ {
		l.Consumers[3*i], l.Consumers[3*i+1], l.Consumers[3*i+2] = at(d.cons, i), at(d.shar, i), at(d.alloc, i)
	}
	for i := 0; i < np; i++ {
		l.Producers[2*i], l.Producers[2*i+1] = at(d.prod, i), at(d.dist, i)
	}
	return l
}

// recordingRange passes the rows of one day through and notes the first id, the count and (stage 2) the
// community values per hour of the wall-clock hour in the row id.
type recordingRange struct {
	inner   ebow.IRange
	firstId string
	rows    int
	hours   []float64
}

func (r *recordingRange) Next(result interface{}) bool {
	if !r.inner.Next(result) {
		return false
	}
	line := result.(*model.RawSourceLine)
	if r.rows == 0 {
		r.firstId = line.Id
	}
	r.rows++
	if r.hours != nil {
		if parts := strings.Split(line.Id, "/"); len(parts) > 4 {
			if h, err := strconv.Atoi(parts[4]); err == nil && h >= 0 && h < 24 {
				s := r.hours[4*h : 4*h+4]
				for i := 0; i+2 < len(line.Consumers); i += 3 {
					s[0] += line.Consumers[i]
					s[1] += line.Consumers[i+1]
					s[2] += line.Consumers[i+2]
				}
				for i := 0; i+1 < len(line.Producers); i += 2 {
					s[3] += line.Producers[i]
				}
			}
		}
	}
	return true
}
func (r *recordingRange) Err() error { return r.inner.Err() }
func (r *recordingRange) Close()     { r.inner.Close() }

// protoStats counts what the day-sum source did during one report.
type protoStats struct{ cached, stored, unlocked int }

var (
	protoWithHours = true // stage 2: also keep the community values per hour
	protoLast      protoStats
)

func dayKey(d time.Time) string {
	return fmt.Sprintf("DAY/%.4d/%.2d/%.2d", d.Year(), d.Month(), d.Day())
}

// computeDaySum reads the rows of one day and runs today's day loop over them.
func computeDaySum(db *ebow.BowStorage, metaInfo *model.CounterPointMetaInfo, day time.Time) (*daySum, error) {
	it := &recordingRange{inner: db.GetLinePrefix(fmt.Sprintf("CP/%.4d/%.2d/%.2d/", day.Year(), day.Month(), day.Day()))}
	if protoWithHours {
		it.hours = make([]float64, 96)
	}
	defer it.Close()
	var res *calcResults
	err := calcDailyScope(it, AllocDynamicV2, metaInfo, day, "CP", nil,
		func(_ time.Time, r *calcResults, _ map[string]*calcResults) error { res = r; return nil })
	if err != nil {
		return nil, err
	}
	// the rounding of appendEnergyToParticipantMeter, same function on the same matrices
	res.rCons.RoundToFixed(6)
	res.rShar.RoundToFixed(6)
	res.rAlloc.RoundToFixed(6)
	return &daySum{firstId: it.firstId, rows: it.rows, hours: it.hours,
		cons: res.rCons.Elements, shar: res.rShar.Elements, alloc: res.rAlloc.Elements,
		prod: res.rProd.Elements, dist: res.rDist.Elements}, nil
}

// lazyDaySum computes a missing day and stores it under the write lock; with the lock taken by a writer it
// computes the day and stores nothing (TryLock, the report never waits for an import).
func lazyDaySum(db *ebow.BowStorage, metaInfo *model.CounterPointMetaInfo, day time.Time) (*daySum, error) {
	unlock, ok := db.TryLockWrites()
	if !ok {
		protoLast.unlocked++
		return computeDaySum(db, metaInfo, day)
	}
	defer unlock()
	key := dayKey(day)
	if raw, err := db.GetDaySum(key); err == nil {
		protoLast.cached++
		return decodeDaySum(raw)
	}
	d, err := computeDaySum(db, metaInfo, day)
	if err != nil {
		return nil, err
	}
	protoLast.stored++
	return d, db.PutDaySum(key, d.encode())
}

// daySumRange delivers the days first..last (inclusive) as synthetic rows; a day without rows delivers none,
// like the rows today.
func daySumRange(db *ebow.BowStorage, metaInfo *model.CounterPointMetaInfo, first, last time.Time) ebow.IRange {
	protoLast = protoStats{}
	have, err := db.GetDaySums(fmt.Sprintf("DAY/%.4d/", first.Year()))
	if err != nil {
		return &errRange{err}
	}
	if last.Year() != first.Year() {
		return &errRange{fmt.Errorf("prototype: period over two years")}
	}
	r := &sliceRange{}
	for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
		var ds *daySum
		if raw, ok := have[dayKey(d)]; ok {
			protoLast.cached++
			ds, err = decodeDaySum(raw)
		} else {
			ds, err = lazyDaySum(db, metaInfo, d)
		}
		if err != nil {
			return &errRange{err}
		}
		if ds.rows > 0 {
			l := ds.line()
			r.lines = append(r.lines, &l)
		}
	}
	return r
}

type errRange struct{ err error }

func (e *errRange) Next(interface{}) bool { return false }
func (e *errRange) Err() error            { return e.err }
func (e *errRange) Close()                {}

// useDaySums switches the reports to the day sums until the returned function is called.
func useDaySums() (restore func()) {
	prefix, rng := periodLinePrefix, periodLineRange
	periodLinePrefix = func(db *ebow.BowStorage, metaInfo *model.CounterPointMetaInfo, p string) ebow.IRange {
		var y, m int
		n, _ := fmt.Sscanf(p, "CP/%d/%d/", &y, &m)
		if n == 2 {
			first := time.Date(y, time.Month(m), 1, 0, 0, 0, 0, time.Local)
			return daySumRange(db, metaInfo, first, first.AddDate(0, 1, -1))
		}
		return daySumRange(db, metaInfo, time.Date(y, 1, 1, 0, 0, 0, 0, time.Local), time.Date(y, 12, 31, 0, 0, 0, 0, time.Local))
	}
	periodLineRange = func(db *ebow.BowStorage, metaInfo *model.CounterPointMetaInfo, _, key, until string) ebow.IRange {
		var y1, m1, y2, m2 int
		fmt.Sscanf(key, "%d/%d/", &y1, &m1)
		fmt.Sscanf(until, "%d/%d/", &y2, &m2)
		return daySumRange(db, metaInfo, time.Date(y1, time.Month(m1), 1, 0, 0, 0, 0, time.Local),
			time.Date(y2, time.Month(m2)+1, 0, 0, 0, 0, 0, time.Local))
	}
	return func() { periodLinePrefix, periodLineRange = prefix, rng }
}
