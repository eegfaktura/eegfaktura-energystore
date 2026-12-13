package scenario_test

import (
	"context"
	"testing"
	"time"

	"at.ourproject/energystore/excel"
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// S13 (platform#310) on the clock change days: a gap covers its local calendar days whole, whether the
// last day has 25 hours (2026-10-25) or 23 (2026-03-29).

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, vienna) }

func gapOf(from, to time.Time) []model.DateGap {
	return []model.DateGap{{From: from.UnixMilli(), To: to.UnixMilli()}}
}

// dstReport exports first..last with data on the first and the last day only.
func dstReport(t *testing.T, first, last time.Time, gaps []model.DateGap) excel.ParticipantCp {
	t.Helper()
	community(t)
	importMQTT(t, consumerMsg(first, 96, "L1"), consumerMsg(last, 96, "L1"))
	cps := &excel.ExportParticipantEnergy{Start: first.UnixMilli(), End: last.UnixMilli(), CommunityId: ecId,
		Cps: []excel.ParticipantCp{{MeteringPoint: consumer, Direction: model.CONSUMER_DIRECTION,
			ActiveSince: first.UnixMilli(), InactiveSince: first.AddDate(1, 0, 0).UnixMilli(), Gaps: gaps}}}
	_, err := excel.ExportEnergyToExcel(context.Background(), tenant, ecId, first, last, cps)
	require.NoError(t, err)
	return cps.Cps[0]
}

// dstCheck imports the first and the last day complete and four L3 quarter hours at start, and asks the
// check for first..last.
func dstCheck(t *testing.T, first, last, start time.Time, gaps []model.DateGap) *model.BillingCheckMeter {
	t.Helper()
	community(t)
	importMQTT(t, consumerMsg(first, 96, "L1"), consumerMsg(last, 96, "L1"), consumerMsg(start, 4, "L3"))
	res, err := store.QueryBillingCheck(tenant, ecId, &model.BillingCheckRequest{Start: first.UnixMilli(), End: last.UnixMilli(),
		Cps: []model.BillingCheckCp{{MeteringPoint: consumer, Direction: model.CONSUMER_DIRECTION, ActiveSince: first.UnixMilli(), Gaps: gaps}}})
	require.NoError(t, err)
	return &res.Meters[0]
}

// The 25-hour day: 23:00-23:45 of the last gap day are inside the gap (no L0 there).
func TestS13_GapEndingOnAutumnClockChange(t *testing.T) {
	first, last := day(2026, 10, 23), day(2026, 10, 26)
	cp := dstReport(t, first, last, gapOf(day(2026, 10, 24), day(2026, 10, 25)))
	assert.Equal(t, 0, cp.QoVCount[0], "no L0 inside the gap, also not at 23:00-23:45 of Oct 25")
	assert.True(t, cp.QoV)

	m := dstCheck(t, first, last, day(2026, 10, 25).Add(23*time.Hour), gapOf(day(2026, 10, 24), day(2026, 10, 25)))
	assert.Equal(t, 4, m.L3Count, "a value in the gap is never hidden: L3 at 23:00 of the last gap day counts")
	assert.Equal(t, []string{"2026-10-25"}, m.GapValueDays)
	assert.Equal(t, 0, m.MissingCount)
}

// The 23-hour day: the active day after the gap keeps its first quarter hours.
func TestS13_GapEndingOnSpringClockChange(t *testing.T) {
	first, last := day(2026, 3, 28), day(2026, 3, 31)
	gaps := gapOf(day(2026, 3, 29), day(2026, 3, 29))
	cp := dstReport(t, first, last, gaps)
	assert.Equal(t, 96, cp.QoVCount[0], "Mar 30 is active and has no data: all 96 quarter hours are L0")

	m := dstCheck(t, first, last, day(2026, 3, 30), gaps)
	assert.Equal(t, 4, m.L3Count, "L3 at 00:00-00:45 of the day after the gap is counted")
	assert.Equal(t, 92, m.MissingCount, "Mar 30 has data in its first 4 quarter hours only")
	assert.Equal(t, []string{"2026-03-30"}, m.L3Days)
}
