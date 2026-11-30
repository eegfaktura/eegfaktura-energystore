package calculation

import (
	"encoding/binary"
	"math"

	"at.ourproject/energystore/utils"
)

// dailyReducer keeps of a day sum only what POST /eeg/v2/{ecid}/daily needs for the metering points of one
// request (review #128, item 8): the row ids and, in a compact layout, the values and the quality of the requested
// consumers cons and producers prod (SourceIdx each). Compact index j holds consumer cons[j] (cons, shar, alloc;
// quality columns 3j..3j+2) and producer prod[j] (prod, dist; 2j..2j+1); no hours. A SourceIdx past the end of
// the sum reads 0, as GetElm and slot read it from the full sum. So the memory follows the request, not the size of
// the community, and decode reads a stored entry without keeping it. The stored format is unchanged.
type dailyReducer struct{ cons, prod []int }

// reduce is the compact form of a computed (full) sum.
func (r *dailyReducer) reduce(d *daySum) *daySum {
	out := &daySum{firstId: d.firstId, lastId: d.lastId, first: d.first}
	pick := func(v []float64, idx []int) []float64 {
		picked := make([]float64, len(idx))
		for j, i := range idx {
			if i < len(v) {
				picked[j] = v[i]
			}
		}
		return picked
	}
	out.cons, out.shar, out.alloc = pick(d.cons, r.cons), pick(d.shar, r.cons), pick(d.alloc, r.cons)
	out.prod, out.dist = pick(d.prod, r.prod), pick(d.dist, r.prod)
	q := &out.quality
	q.consCount, q.consQoV = pickCols(d.quality.consCount, r.cons, 3), pickCols(d.quality.consQoV, r.cons, 3)
	q.prodCount, q.prodQoV = pickCols(d.quality.prodCount, r.prod, 2), pickCols(d.quality.prodQoV, r.prod, 2)
	return out
}

// pickCols takes the width columns of every index in idx from a quality column laid out as the row.
func pickCols(v []uint8, idx []int, width int) []uint8 {
	out := make([]uint8, width*len(idx))
	for j, i := range idx {
		for k := 0; k < width; k++ {
			if c := width*i + k; c < len(v) {
				out[width*j+k] = v[c]
			}
		}
	}
	return out
}

// decode reads the compact form straight from a stored entry (layout: daySum.encode), skipping the hours and
// the other metering points; the result equals reduce(decodeDaySum(b)).
func (r *dailyReducer) decode(b []byte) (*daySum, error) {
	d, b, err := decodeDayIds(b)
	if err != nil {
		return nil, err
	}
	if len(b) < 24*hourSize {
		return nil, errDaySumFormat
	}
	b = b[24*hourSize:]
	for k, v := range []*[]float64{&d.cons, &d.shar, &d.alloc, &d.prod, &d.dist} {
		idx := r.cons
		if k >= 3 {
			idx = r.prod
		}
		if len(b) < 4 {
			return nil, errDaySumFormat
		}
		l := int(binary.LittleEndian.Uint32(b))
		if b = b[4:]; len(b) < 8*l {
			return nil, errDaySumFormat
		}
		*v = make([]float64, len(idx))
		for j, i := range idx {
			if i < l {
				(*v)[j] = math.Float64frombits(binary.LittleEndian.Uint64(b[8*i:]))
			}
		}
		b = b[8*l:]
	}
	q := &d.quality
	for k, v := range []*[]uint8{&q.consCount, &q.consQoV, &q.prodCount, &q.prodQoV} {
		idx, width := r.cons, 3
		if k >= 2 {
			idx, width = r.prod, 2
		}
		if len(b) < 4 {
			return nil, errDaySumFormat
		}
		n := int(binary.LittleEndian.Uint32(b))
		if b = b[4:]; len(b) < n {
			return nil, errDaySumFormat
		}
		*v, b = pickCols(b[:n], idx, width), b[n:]
	}
	if len(b) != 0 {
		return nil, errDaySumFormat
	}
	if d.firstId != "" {
		if d.first, err = utils.ConvertRowIdToTime(daySumRowPrefix, d.firstId); err != nil {
			return nil, errDaySumFormat
		}
	}
	return d, nil
}
