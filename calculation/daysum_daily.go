package calculation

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

// decode reads the compact form straight from a stored entry (decodeEntry), skipping the hours and the other
// metering points; the result equals reduce(decodeDaySum(b)).
func (r *dailyReducer) decode(b []byte) (*daySum, error) { return decodeEntry(b, r) }
