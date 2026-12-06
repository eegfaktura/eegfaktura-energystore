package store

import (
	"fmt"
	"testing"
	"time"

	"at.ourproject/energystore/model"
	"at.ourproject/energystore/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The quality of a sum is the worst quality of the values that arrived (L1 < L2 < L3), over every value column
// of every consumer (3 columns) and producer (2), in every aggregating path (known-errors #30, ES-15; the rule of
// the ebUtilities "Regelung für das Qualitätsmanagement der Smart-Meter-Kommunikation", valid from 07.10.2024).
// Missing values do not count: the stored metadata cannot tell a missing value of a participating metering
// point from a point that does not participate (see CHANGELOG).

func TestMergeQoV(t *testing.T) {
	tests := []struct{ current, next, want int }{
		{0, 0, 0}, {0, 1, 1}, {0, 2, 2}, {0, 3, 3}, // from "no value" every L wins
		{1, 1, 1}, {1, 2, 2}, {1, 3, 3}, {1, 0, 1}, // 1 < 2 < 3, no value does not count
		{2, 1, 2}, {2, 3, 3}, {3, 2, 3}, {2, 2, 2}, {3, 0, 3}, {3, 1, 3},
		{1, 4, 1}, {1, -1, 1}, // another method is no value
	}
	for _, tt := range tests {
		assert.Equalf(t, tt.want, mergeQoV(tt.current, tt.next), "mergeQoV(%d, %d)", tt.current, tt.next)
	}
	assert.Equal(t, 3, mergeQoVs(0, []int{1, 3, 2}))
	assert.Equal(t, 1, mergeQoVs(0, []int{0, 1}))
	assert.Equal(t, 0, mergeQoVs(0, nil))
}

// qrow is the quality of one quarter hour: consumer A (idx 0), consumer B (idx 1, the last one), producer P.
type qrow struct {
	a, b  [3]int
	p     [2]int
	short int // > 0: the consumer QoV array has only this many entries
}

func l1() qrow { return qrow{a: [3]int{1, 1, 1}, b: [3]int{1, 1, 1}, p: [2]int{1, 1}} }

func qLines(rows []qrow) []*model.RawSourceLine {
	var out []*model.RawSourceLine
	for i, r := range rows {
		l := &model.RawSourceLine{
			Id:           fmt.Sprintf("CP/2026/06/01/00/%02d/00", i*15),
			Consumers:    []float64{1, 0.5, 0.5, 1, 0.5, 0.5},
			Producers:    []float64{2, 1},
			QoVConsumers: []int{r.a[0], r.a[1], r.a[2], r.b[0], r.b[1], r.b[2]},
			QoVProducers: []int{r.p[0], r.p[1]},
		}
		if r.short > 0 {
			l.QoVConsumers = l.QoVConsumers[:r.short]
		}
		out = append(out, l)
	}
	return out
}

func qContext() *EngineContext {
	start, _ := utils.ConvertRowIdToTime("CP", "CP/2026/06/01/00/00/00")
	return &EngineContext{start: start, end: start.Add(time.Hour), countCons: 2, countProd: 1,
		metaMap: map[string]*model.CounterPointMeta{
			"A": {Name: "A", SourceIdx: 0, Dir: model.CONSUMER_DIRECTION},
			"B": {Name: "B", SourceIdx: 1, Dir: model.CONSUMER_DIRECTION},
			"P": {Name: "P", SourceIdx: 0, Dir: model.PRODUCER_DIRECTION}},
		periodsConsumer: map[int]periodRange{}, periodsProducer: map[int]periodRange{}}
}

func TestQoVOfSums(t *testing.T) {
	with := func(f func(r []qrow)) []qrow { r := []qrow{l1(), l1(), l1(), l1()}; f(r); return r }
	zero := [3]int{}
	tests := []struct {
		name       string
		rows       []qrow
		cons, prod int   // every sum of the hour
		q15        []int // the consumer quality of each quarter hour (load curve without cache)
	}{
		{"all L1", with(func(r []qrow) {}), 1, 1, []int{1, 1, 1, 1}},
		{"L2 in G.01 of A", with(func(r []qrow) { r[1].a[0] = 2 }), 2, 1, []int{1, 2, 1, 1}},
		{"L2 then L3 in G.01 of A", with(func(r []qrow) { r[1].a[0] = 2; r[3].a[0] = 3 }), 3, 1, []int{1, 2, 1, 3}},
		{"L3 only in G.02 of A", with(func(r []qrow) { r[1].a[1] = 3 }), 3, 1, []int{1, 3, 1, 1}},
		{"L3 only in G.03 of A", with(func(r []qrow) { r[2].a[2] = 3 }), 3, 1, []int{1, 1, 3, 1}},
		{"L3 only at the last consumer", with(func(r []qrow) { r[1].b[0] = 3 }), 3, 1, []int{1, 3, 1, 1}},
		{"L3 only in the last column of the last consumer", with(func(r []qrow) { r[1].b[2] = 3 }), 3, 1, []int{1, 3, 1, 1}},
		{"L3 only in G.01 of the producer", with(func(r []qrow) { r[1].p[0] = 3 }), 1, 3, []int{1, 1, 1, 1}},
		{"L2 only in the surplus of the producer", with(func(r []qrow) { r[1].p[1] = 2 }), 1, 2, []int{1, 1, 1, 1}},
		{"short QoV array does not reset", with(func(r []qrow) { r[1].short = 3 }), 1, 1, []int{1, 1, 1, 1}},
		{"L3 before a short QoV array stays", with(func(r []qrow) { r[0].a[0] = 3; r[1].short = 3 }), 3, 1, []int{3, 1, 1, 1}},
		{"L3 in a short QoV array counts", with(func(r []qrow) { r[1].a[0] = 3; r[1].short = 3 }), 3, 1, []int{1, 3, 1, 1}},
		// participation: a slot without a value (QoV 0, or not yet in the row array) does not make the sum worse
		{"B has no value in any row (not participating)", with(func(r []qrow) {
			for i := range r {
				r[i].b = zero
			}
		}), 1, 1, []int{1, 1, 1, 1}},
		{"B added later: rows before have no slot of B", with(func(r []qrow) { r[0].short, r[1].short = 3, 3 }), 1, 1, []int{1, 1, 1, 1}},
		{"A has no value in one quarter hour", with(func(r []qrow) { r[1].a = zero }), 1, 1, []int{1, 1, 1, 1}},
		{"no value at all", with(func(r []qrow) {
			for i := range r {
				r[i] = qrow{}
			}
		}), 0, 0, []int{0, 0, 0, 0}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lines := qLines(tt.rows)
			ctx := qContext()
			ts := func(l *model.RawSourceLine) time.Time { x, _ := utils.ConvertRowIdToTime("CP", l.Id); return x }

			sum := &EnergySummary{Result: &ReportData{}} // summary from the rows
			var h HourValues                             // summary, intra-day and load curve from the day sums
			for _, l := range lines {
				require.NoError(t, sum.addToResult(ctx, ts(l), copyLine(l)))
				h.AddLine(copyLine(l))
			}
			var hs HourValues
			hs.add(&h)
			assert.Equal(t, [2]int{tt.cons, tt.prod}, [2]int{sum.Result.QoVConsumer, sum.Result.QoVProducer}, "summary rows")
			assert.Equal(t, [2]int{tt.cons, tt.prod}, [2]int{hs.QoVConsumer, hs.QoVProducer}, "summary day sums")
			hl := hs.line()
			assert.Equal(t, [2]int{tt.cons, tt.prod}, [2]int{hl.QoVConsumers[0], hl.QoVProducers[0]}, "hour values as a row")

			idf, _ := NewIntraDayFunction()
			id := idf.(*IntraDay)
			require.NoError(t, id.HandleStart(ctx))
			for _, l := range lines {
				require.NoError(t, id.HandleLine(ctx, copyLine(l)))
			}
			require.NoError(t, id.HandleEnd(ctx))
			assert.Equal(t, [2]int{tt.cons, tt.prod}, [2]int{id.Result[0].QoVConsumer, id.Result[0].QoVProducer}, "intra-day")

			lcf, _ := NewLoadCurveFunction(AddDate(0, 0, 1), monthDayNameFunc(), nil)
			lc := lcf.(*LoadCurve)
			require.NoError(t, lc.HandleStart(ctx))
			for _, l := range lines {
				require.NoError(t, lc.HandleLine(ctx, copyLine(l)))
			}
			require.NoError(t, lc.HandleEnd(ctx))
			require.Len(t, lc.Result, 1)
			for _, v := range lc.Result {
				assert.Equal(t, [2]int{tt.cons, tt.prod}, [2]int{v.QoVConsumer, v.QoVProducer}, "load curve, day segment")
			}

			lqf, _ := NewLoadCurveFunction(nil, dayRawNameFunc(), nil)
			lq := lqf.(*LoadCurve)
			require.NoError(t, lq.HandleStart(ctx))
			for _, l := range lines {
				require.NoError(t, lq.HandleLine(ctx, copyLine(l)))
			}
			var q15 []int
			for _, e := range lq.GetResult() {
				q15 = append(q15, e.(*ReportNamedData).QoVConsumer)
			}
			assert.Equal(t, tt.q15, q15, "load curve, quarter hours")
		})
	}
}

// copyLine is a copy of l, as every function gets its own row from the iterator.
func copyLine(l *model.RawSourceLine) *model.RawSourceLine {
	c := *l
	c.QoVConsumers = append([]int(nil), l.QoVConsumers...)
	c.QoVProducers = append([]int(nil), l.QoVProducers...)
	return &c
}

// The aggregate (GET /raw?f=agg(1h)) reports the quality per value column of the slot.
func TestAggregateQoVPerColumn(t *testing.T) {
	tests := []struct {
		name    string
		rows    []qrow
		a, b, p []int
	}{
		{"all L1", []qrow{l1(), l1(), l1(), l1()}, []int{1, 1, 1}, []int{1, 1, 1}, []int{1, 1}},
		{"L3 only in G.02 of A, L2 only at P", func() []qrow {
			r := []qrow{l1(), l1(), l1(), l1()}
			r[1].a[1], r[2].p[0] = 3, 2
			return r
		}(), []int{1, 3, 1}, []int{1, 1, 1}, []int{2, 1}},
		// A gap in one quarter hour no longer marks the bucket (it was 0 before): the bucket gets the worst quality of
		// the values that arrived. A gap counts as L3 only with the participation windows (tracking energystore #30).
		{"A without a value in one quarter hour", func() []qrow {
			r := []qrow{l1(), l1(), l1(), l1()}
			r[1].a = [3]int{}
			return r
		}(), []int{1, 1, 1}, []int{1, 1, 1}, []int{1, 1}},
		{"B without a value", func() []qrow {
			r := []qrow{l1(), l1(), l1(), l1()}
			for i := range r {
				r[i].b = [3]int{}
			}
			return r
		}(), []int{1, 1, 1}, []int{0, 0, 0}, []int{1, 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := qContext()
			agf, err := NewAggregateFunction([]string{"1h"}, []TargetMP{{"A"}, {"B"}, {"P"}})
			require.NoError(t, err)
			require.NoError(t, agf.HandleInit(ctx))
			for _, l := range qLines(tt.rows) {
				require.NoError(t, agf.HandleLine(ctx, l))
			}
			require.NoError(t, agf.HandleFinish(ctx))
			res := agf.GetResult()
			assert.Equal(t, tt.a, res["A"].Data[0].Qov)
			assert.Equal(t, tt.b, res["B"].Data[0].Qov)
			assert.Equal(t, tt.p, res["P"].Data[0].Qov)
		})
	}
}
