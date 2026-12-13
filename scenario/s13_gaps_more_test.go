package scenario_test

import (
	"context"
	"testing"
	"time"

	"at.ourproject/energystore/excel"
	"at.ourproject/energystore/internal/testsupport"
	"at.ourproject/energystore/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func dayGap(from, to time.Time) model.DateGap {
	return model.DateGap{From: from.UnixMilli(), To: to.UnixMilli()}
}

// S13 — several gaps, given unsorted and overlapping or touching: each day of the union is a gap day.
func TestS13_SeveralAndOverlappingGaps(t *testing.T) {
	d2, d3 := june1.AddDate(0, 0, 1), june1.AddDate(0, 0, 2)
	for name, gaps := range map[string][]model.DateGap{
		"unsorted, overlapping": {dayGap(d3, d3), dayGap(d2, d3), dayGap(d2, d2)},
		"touching":              {dayGap(d3, d3), dayGap(d2, d2)},
	} {
		rows, cp := gapExport(t, gaps)
		require.Len(t, rows, 4*96, name)
		assert.Equal(t, 0, cp.QoVCount[0], name)
		assert.True(t, cp.QoV, name)
		assert.InDelta(t, sum(values(cons, 96))*2, cp.Report.Consumed, 1e-6, name)
	}
}

// S13 — a gap that starts before and ends after the report period covers every day of it; one that only
// ends inside the period leaves the days after it as L0.
func TestS13_GapExtendingBeyondThePeriod(t *testing.T) {
	d2, d3 := june1.AddDate(0, 0, 1), june1.AddDate(0, 0, 2)
	_, cp := gapExport(t, []model.DateGap{dayGap(june1.AddDate(0, 0, -30), june1.AddDate(0, 0, 40))})
	assert.Equal(t, 0, cp.QoVCount[0], "the whole period is in the gap, the values on the first and last day stay")
	assert.InDelta(t, sum(values(cons, 96))*2, cp.Report.Consumed, 1e-6)
	assert.NotEmpty(t, cp.GapValueDays, "the two days with values are in the gap")

	_, cp = gapExport(t, []model.DateGap{dayGap(june1.AddDate(0, 0, -30), d2)})
	assert.Equal(t, 96, cp.QoVCount[0], "only June 3 is outside the gap and stays L0")
	_, cp = gapExport(t, []model.DateGap{dayGap(d3, june1.AddDate(0, 0, 40))})
	assert.Equal(t, 96, cp.QoVCount[0], "only June 2 is outside the gap and stays L0")
}

// S13 — a producer with values inside a gap: they count, and the day is noted; the empty gap day is no L0.
func TestS13_ProducerValuesInGap(t *testing.T) {
	community(t)
	d2, d4 := june1.AddDate(0, 0, 1), june1.AddDate(0, 0, 3)
	// data on June 1, 2 and 4; June 3 has no value at all
	importMQTT(t, producerMsg(june1, 192, "L1"), producerMsg(d4, 96, "L1"))
	cps := &excel.ExportParticipantEnergy{Start: june1.UnixMilli(), End: d4.UnixMilli(), CommunityId: ecId,
		Cps: []excel.ParticipantCp{{MeteringPoint: producer, Direction: model.PRODUCER_DIRECTION,
			ActiveSince: june1.UnixMilli(), InactiveSince: june1.AddDate(1, 0, 0).UnixMilli(),
			Gaps: []model.DateGap{dayGap(d2, june1.AddDate(0, 0, 2))}}}}
	_, err := excel.ExportEnergyToExcel(context.Background(), tenant, ecId, june1, d4, cps)
	require.NoError(t, err)

	cp := cps.Cps[0]
	assert.Equal(t, []string{"02.06.2026"}, cp.GapValueDays, "the day with values in the gap, not the empty one")
	assert.Equal(t, 0, cp.QoVCount[0], "the empty gap day is no L0")
	assert.True(t, cp.QoV, "DataOk")
	assert.InDelta(t, sum(values(prod, 96))*3, cp.Report.Produced, 1e-6, "the values in the gap are summed")
}

// partialGapExport exports June 1-2 for a consumer whose June 2 (a gap) has G.01 = cons L1 and the shares with
// the given methods: every slot of the block is written, so the quality array covers all three slots.
func partialGapExport(t *testing.T, share, cover string) excel.ParticipantCp {
	t.Helper()
	community(t)
	d2 := june1.AddDate(0, 0, 1)
	zeros := make([]float64, 96)
	msg := testsupport.CrMsg(ecId, consumer).Direction(model.CONSUMER_DIRECTION).
		Energy(d2, "L1", map[model.MeterCodeValue][]float64{model.CODE_CON: values(cons, 96)}).
		Energy(d2, share, map[model.MeterCodeValue][]float64{model.CODE_SHARE: zeros}).
		Energy(d2, cover, map[model.MeterCodeValue][]float64{model.CODE_COVER: zeros}).Message()
	importMQTT(t, consumerMsg(june1, 96, "L1"), msg)
	cps := &excel.ExportParticipantEnergy{Start: june1.UnixMilli(), End: d2.UnixMilli(), CommunityId: ecId,
		Cps: []excel.ParticipantCp{{MeteringPoint: consumer, Direction: model.CONSUMER_DIRECTION,
			ActiveSince: june1.UnixMilli(), InactiveSince: june1.AddDate(1, 0, 0).UnixMilli(),
			Gaps: []model.DateGap{dayGap(d2, d2)}}}}
	_, err := excel.ExportEnergyToExcel(context.Background(), tenant, ecId, june1, d2, cps)
	require.NoError(t, err)
	return cps.Cps[0]
}

// S13 — a quarter hour in a gap with one value and a missing one (L0): the value counts and is flagged, the
// missing one is no L0 and "Daten OK" stays true (finding 9, option b).
func TestS13_PartialQuarterHourInGapIsNoL0(t *testing.T) {
	cp := partialGapExport(t, "L0", "L1")
	assert.Equal(t, []string{"02.06.2026"}, cp.GapValueDays, "the value in the gap is flagged")
	assert.Equal(t, 0, cp.QoVCount[0], "the missing share is no L0 in the gap")
	assert.True(t, cp.QoV, "Daten OK")
	assert.InDelta(t, sum(values(cons, 96))*2, cp.Report.Consumed, 1e-6, "the present value counts")
}

// S13 — a 0 counts as no value in a gap, per value: a 0 with L3 next to a value is neither L3 nor a reason for
// "Daten OK" = FALSE (concept 4, as utils.GapValue).
func TestS13_ZeroInGapQuarterHourIsNoValue(t *testing.T) {
	cp := partialGapExport(t, "L3", "L1")
	assert.Equal(t, 0, cp.QoVCount[2], "the L3 of a zero is no L3")
	assert.True(t, cp.QoV, "Daten OK")
	assert.Equal(t, []string{"02.06.2026"}, cp.GapValueDays)
}
