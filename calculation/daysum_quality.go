package calculation

import (
	"encoding/binary"

	"at.ourproject/energystore/model"
)

// Quality of the day sums (concept "Tagessummen im energystore (v1)", "v3: was in den energystore wandern kann",
// platform#289): per metering point and value column the number of quarter hours that arrived on the day and
// their merged quality (QoV), for POST /eeg/v2/{ecid}/daily.
//
// A quarter hour has arrived when its QoV in the row is 1, 2 or 3. The import writes the QoV of every value it
// receives (L1, L2, L3; another method 0), the Excel upload 1, a delete and a reset set it back to 0. Neither the
// row nor a value != 0 says that a meter delivered: a row holds every metering point of the community, and 0 kWh
// is a measured value. Gaps of the v1 rows: a value with an unknown method (QoV 0) counts as missing, and the
// doubled hour of the October change is one row (the importer adds the second value and keeps the first QoV), so
// that day has at most 96 quarter hours, not 100.

// dayQuality: count and merged QoV per value column, laid out as the row (consumer i: 3i..3i+2, producer i:
// 2i..2i+1). The merged QoV is the largest QoV of the arrived quarter hours, 0 when none arrived.
type dayQuality struct {
	consCount, consQoV, prodCount, prodQoV []uint8
}

func (q *dayQuality) addLine(line *model.RawSourceLine) {
	q.consCount, q.consQoV = addQoV(q.consCount, q.consQoV, line.QoVConsumers)
	q.prodCount, q.prodQoV = addQoV(q.prodCount, q.prodQoV, line.QoVProducers)
}

func addQoV(count, qov []uint8, row []int) ([]uint8, []uint8) {
	for i, v := range row {
		if v < 1 || v > 3 {
			continue
		}
		if len(count) <= i {
			count = append(count, make([]uint8, i+1-len(count))...)
			qov = append(qov, make([]uint8, i+1-len(qov))...)
		}
		count[i]++
		qov[i] = max(qov[i], uint8(v))
	}
	return count, qov
}

// appendSlot appends value with the quarter hours and the QoV of column i to c. The QoV follows v3's
// QualityRules.mergeQov (1 is neutral, otherwise the worst wins): over QoVs of 1..3 that is the largest, and 1
// when nothing arrived.
func appendSlot(c *model.DailyColumn, count, qov []uint8, i int, value float64) {
	n, q := 0, 1
	if i < len(count) && count[i] > 0 {
		n, q = int(count[i]), int(qov[i])
	}
	c.Value, c.QuarterHours, c.QoV = append(c.Value, value), append(c.QuarterHours, n), append(c.QoV, q)
}

// encode appends the four columns as uint32 length and bytes, little endian.
func (q *dayQuality) encode(buf []byte) []byte {
	for _, v := range [][]uint8{q.consCount, q.consQoV, q.prodCount, q.prodQoV} {
		buf = binary.LittleEndian.AppendUint32(buf, uint32(len(v)))
		buf = append(buf, v...)
	}
	return buf
}

// decode reads the columns of encode and returns the rest of b; ok is false if b is too short.
func (q *dayQuality) decode(b []byte) (rest []byte, ok bool) {
	for _, v := range []*[]uint8{&q.consCount, &q.consQoV, &q.prodCount, &q.prodQoV} {
		if len(b) < 4 {
			return b, false
		}
		n := int(binary.LittleEndian.Uint32(b))
		if b = b[4:]; len(b) < n {
			return b, false
		}
		*v, b = append([]uint8(nil), b[:n]...), b[n:]
	}
	return b, true
}
