package store

import (
	"time"

	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store/ebow"
	"at.ourproject/energystore/utils"
)

// Hour values (concept "Tagessummen im energystore (v1)", stage 2, platform#289): the day sum of the calculation
// package also keeps the community values of each hour of its day. The dashboard queries (summary, load curve
// of day/week/month segments, intra-day, combined) read them instead of the rows with the values of every
// metering point. The sums are added in another order than from the rows, so the last digits of a float64
// value can differ.

// HourValues are the summed values of all consumers and producers in the rows of one wall-clock hour.
// QoVConsumer and QoVProducer are the worst quality (calcQoV from 0): every result of the dashboard queries
// starts at 0 and folds with calcQoV, which ignores 1, so the fold of an hour stands for all its values.
type HourValues struct {
	Consumed, Allocated, Distributed, Produced, Unused float64
	QoVConsumer, QoVProducer                           int
}

// AddLine adds a row as the dashboard queries add it: G.01, G.02 and G.03 of every consumer, production and
// surplus of every producer, and the quality of G.01 and of the production. A change here changes the stored
// day sums: bump daySumVersion (calculation/daysum.go).
func (h *HourValues) AddLine(line *model.RawSourceLine) {
	for i := 0; i+2 < len(line.Consumers); i += 3 {
		h.Consumed += line.Consumers[i]
		h.Allocated += line.Consumers[i+1]
		h.Distributed += line.Consumers[i+2]
		if i < len(line.QoVConsumers) {
			h.QoVConsumer = calcQoV(h.QoVConsumer, line.QoVConsumers[i])
		}
	}
	for i := 0; i+1 < len(line.Producers); i += 2 {
		h.Produced += line.Producers[i]
		h.Unused += line.Producers[i+1]
		if i < len(line.QoVProducers) {
			h.QoVProducer = calcQoV(h.QoVProducer, line.QoVProducers[i])
		}
	}
}

func (h *HourValues) add(o *HourValues) {
	h.Consumed += o.Consumed
	h.Allocated += o.Allocated
	h.Distributed += o.Distributed
	h.Produced += o.Produced
	h.Unused += o.Unused
	h.QoVConsumer = calcQoV(h.QoVConsumer, o.QoVConsumer)
	h.QoVProducer = calcQoV(h.QoVProducer, o.QoVProducer)
}

// line is h as one row of one consumer and one producer, for the addToResult functions of the consumers.
func (h *HourValues) line() *model.RawSourceLine {
	return &model.RawSourceLine{
		Consumers: []float64{h.Consumed, h.Allocated, h.Distributed}, Producers: []float64{h.Produced, h.Unused},
		QoVConsumers: []int{h.QoVConsumer, 0, 0}, QoVProducers: []int{h.QoVProducer, 0}}
}

// DayHours is one day of a period: the ids of its first and last row ("" without rows) and its hours, by the
// hour of the row id (local wall clock). The spring day has no rows in hour 2; the autumn day has the double
// hour in hour 2, as the import sums it into the same rows.
type DayHours struct {
	Day             time.Time
	FirstId, LastId string
	Hours           *[24]HourValues
}

// HoursConsumer is an EnergyConsumer whose result can also come from the hour values of the days.
type HoursConsumer interface {
	EnergyReportConsumer
	TakesHours() bool
	HandleHours(ctx *EngineContext, days []DayHours) error
}

// QueryHours runs c over the days of a period like Engine.Query runs a consumer over their rows: from the first
// to the last day with rows (the days between stand for the fill rows of the engine), with the context of the
// first row, ErrNoRows without any row.
func QueryHours(db ebow.IBowStorage, c HoursConsumer, end time.Time, days []DayHours) error {
	first, last := -1, -1
	for i, d := range days {
		if d.FirstId != "" {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		return ebow.ErrNoRows
	}
	_, lineStart, err := utils.ConvertRowIdToTimeString("CP", days[first].FirstId, time.Local)
	if err != nil {
		return err
	}
	ctx, err := createEngineContext(db, *lineStart, end)
	if err != nil {
		return err
	}
	return c.HandleHours(ctx, days[first:last+1])
}

func (id *EnergySummary) TakesHours() bool { return true }

// HandleHours: unlike from the rows, the quality counts the last consumer and producer of a row too.
func (id *EnergySummary) HandleHours(ctx *EngineContext, days []DayHours) error {
	var sum HourValues
	for _, d := range days {
		for h := range d.Hours {
			sum.add(&d.Hours[h])
		}
	}
	// the summary does not report the surplus (Unused)
	id.Result.Consumed, id.Result.Allocated, id.Result.Distributed = sum.Consumed, sum.Allocated, sum.Distributed
	id.Result.Produced, id.Result.QoVConsumer, id.Result.QoVProducer = sum.Produced, sum.QoVConsumer, sum.QoVProducer
	return nil
}

func (id *IntraDay) TakesHours() bool { return true }

func (id *IntraDay) HandleHours(ctx *EngineContext, days []DayHours) error {
	for _, d := range days {
		for h := range d.Hours {
			id.addToHour(h, d.Hours[h].line())
		}
	}
	return nil
}

// TakesHours: segments of days, weeks or months; a single day and periods over 12 months show quarter hours.
func (lc *LoadCurve) TakesHours() bool { return lc.cacheTsFn != nil }

// HandleHours builds the segments as the Cache does from the rows: the first one starts at the day, Monday or
// first of the month of the first row, every segment up to the one of the last row is reported (0 without
// rows). Like LoadCurve.HandleEnd, the last segment is left out if its only row is its first quarter hour: this
// reproduces the pre-existing error 261130-mm6 on purpose, so both paths agree.
func (lc *LoadCurve) HandleHours(ctx *EngineContext, days []DayHours) error {
	first := CacheTime{ctx.start}.Init(lc.initTsFn)
	segment := first
	var sum HourValues
	for _, d := range days {
		for next := segment.AddTs(lc.cacheTsFn); !d.Day.Before(next.Time); next = segment.AddTs(lc.cacheTsFn) {
			if err := lc.addToResult(ctx, segment.Time, sum.line()); err != nil {
				return err
			}
			sum, segment = HourValues{}, next
		}
		for h := range d.Hours {
			sum.add(&d.Hours[h])
		}
	}
	lastRow, err := utils.ConvertRowIdToTime("CP", days[len(days)-1].LastId)
	if err != nil {
		return err
	}
	if !segment.Equal(first.Time) && lastRow.Equal(segment.Time) {
		return nil
	}
	return lc.addToResult(ctx, segment.Time, sum.line())
}

// TakesHours: all or nothing; without any part (no or only unknown report names) the rows path answers, as
// nothing is to be computed.
func (cc *CombinedConsumers) TakesHours() bool {
	if len(cc.Consumers) == 0 {
		return false
	}
	for _, c := range cc.Consumers {
		if hc, ok := c.(HoursConsumer); !ok || !hc.TakesHours() {
			return false
		}
	}
	return true
}

func (cc *CombinedConsumers) HandleHours(ctx *EngineContext, days []DayHours) error {
	for _, c := range cc.Consumers {
		if err := c.(HoursConsumer).HandleHours(ctx, days); err != nil {
			return err
		}
	}
	return nil
}
