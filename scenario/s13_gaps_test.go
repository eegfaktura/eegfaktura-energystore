package scenario_test

import (
	"context"
	"testing"

	"at.ourproject/energystore/excel"
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/xuri/excelize/v2"
)

// gapDays is June 2 and 3 of the test period; June 4 has data again.
func gapExport(t *testing.T, gaps []model.DateGap) ([][]string, excel.ParticipantCp, *excelize.File) {
	t.Helper()
	community(t)
	// data on June 1 and June 4 only: June 2 and 3 are L0 (no value delivered)
	importMQTT(t, consumerMsg(june1, 96, "L1"), consumerMsg(june1.AddDate(0, 0, 3), 96, "L1"))
	end := june1.AddDate(0, 0, 3)
	cps := &excel.ExportParticipantEnergy{Start: june1.UnixMilli(), End: end.UnixMilli(), CommunityId: ecId,
		Cps: []excel.ParticipantCp{{MeteringPoint: consumer, Direction: model.CONSUMER_DIRECTION,
			ActiveSince: june1.UnixMilli(), InactiveSince: june1.AddDate(1, 0, 0).UnixMilli(), Gaps: gaps}}}
	b, err := excel.ExportEnergyToExcel(context.Background(), tenant, ecId, june1, end, cps)
	require.NoError(t, err)
	f, err := excelize.OpenReader(b)
	require.NoError(t, err)
	rows, err := f.GetRows("Energiedaten")
	require.NoError(t, err)
	return rows[10:], cps.Cps[0], f
}

// S13 (platform#310) — without gaps the two undelivered days are L0 (baseline of the next tests).
func TestS13_NoGapsKeepsL0(t *testing.T) {
	rows, cp, _ := gapExport(t, nil)
	require.Len(t, rows, 4*96)
	assert.Equal(t, 2*96, cp.QoVCount[0])
	assert.False(t, cp.QoV)
}

// S13 — a gap over the two days: no L0 there, DataOk, empty cells, the values outside stay.
func TestS13_GapDaysAreLikeInactive(t *testing.T) {
	gaps := []model.DateGap{{From: june1.AddDate(0, 0, 1).UnixMilli(), To: june1.AddDate(0, 0, 2).UnixMilli()}}
	rows, cp, _ := gapExport(t, gaps)
	require.Len(t, rows, 4*96)
	assert.Equal(t, 0, cp.QoVCount[0])
	assert.True(t, cp.QoV, "DataOk")
	for i := 96; i < 3*96; i++ {
		for c := 1; c <= 3; c++ {
			assert.Empty(t, cell(rows[i], c), "gap row %d col %d", i, c)
		}
	}
	for _, i := range []int{0, 95, 3 * 96, 4*96 - 1} {
		testsupportDelta(t, cons(i%96), num(t, rows[i][1]))
	}
	testsupportDelta(t, sum(values(cons, 96))*2, cp.Report.Consumed)
}

// S13 — the boundary days are inclusive: a gap of only the first day / only the last day.
func TestS13_GapBoundariesInclusive(t *testing.T) {
	first := []model.DateGap{{From: june1.AddDate(0, 0, 1).UnixMilli(), To: june1.AddDate(0, 0, 1).UnixMilli()}}
	_, cp, _ := gapExport(t, first)
	assert.Equal(t, 96, cp.QoVCount[0], "only June 3 is left")
	last := []model.DateGap{{From: june1.AddDate(0, 0, 2).UnixMilli(), To: june1.AddDate(0, 0, 2).UnixMilli()}}
	_, cp, _ = gapExport(t, last)
	assert.Equal(t, 96, cp.QoVCount[0], "only June 2 is left")
}

// S13 — the pre-billing check: no missing values and no findings for the gap days.
func TestS13_BillingCheckGap(t *testing.T) {
	community(t)
	importMQTT(t, consumerMsg(june1, 96, "L1"), consumerMsg(june1.AddDate(0, 0, 3), 96, "L1"))
	ask := func(gaps []model.DateGap) *model.BillingCheckMeter {
		res, err := store.QueryBillingCheck(tenant, ecId, &model.BillingCheckRequest{Start: june1.UnixMilli(), End: june1.AddDate(0, 0, 3).UnixMilli(),
			Cps: []model.BillingCheckCp{{MeteringPoint: consumer, Direction: model.CONSUMER_DIRECTION, ActiveSince: june1.UnixMilli(), Gaps: gaps}}})
		require.NoError(t, err)
		return &res.Meters[0]
	}
	m := ask(nil)
	assert.Equal(t, 2*96, m.MissingCount)
	assert.Len(t, m.MissingDays, 2)

	m = ask([]model.DateGap{{From: june1.AddDate(0, 0, 1).UnixMilli(), To: june1.AddDate(0, 0, 2).UnixMilli()}})
	assert.Equal(t, 0, m.MissingCount)
	assert.Empty(t, m.MissingDays)

	m = ask([]model.DateGap{{From: june1.AddDate(0, 0, 1).UnixMilli(), To: june1.AddDate(0, 0, 1).UnixMilli()}})
	assert.Equal(t, 96, m.MissingCount, "the last gap day is inclusive, June 3 stays missing")
	assert.Equal(t, []string{"2026-06-03"}, m.MissingDays)
}

func cell(row []string, c int) string {
	if c < len(row) {
		return row[c]
	}
	return ""
}

func testsupportDelta(t *testing.T, want, got float64) {
	t.Helper()
	assert.InDelta(t, want, got, 1e-6)
}
