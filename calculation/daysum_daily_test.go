package calculation

import (
	"fmt"
	"math/rand"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"at.ourproject/energystore/internal/testsupport"
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store/ebow"
	"at.ourproject/energystore/utils"
)

// The compact day sums of /daily (dailyReducer, review #128 item 8).

// randomDaySum is a day sum of nc consumers and np producers with random values and quality.
func randomDaySum(r *rand.Rand, id string, nc, np int) *daySum {
	floats := func(n int) []float64 {
		v := make([]float64, n)
		for i := range v {
			v[i] = utils.RoundToFixed(r.Float64()*20, 6)
		}
		return v
	}
	quality := func(n int, top int) []uint8 {
		v := make([]uint8, n)
		for i := range v {
			v[i] = uint8(r.Intn(top + 1))
		}
		return v
	}
	d := &daySum{firstId: id, lastId: id, cons: floats(nc), shar: floats(nc), alloc: floats(nc), prod: floats(np),
		dist: floats(np), quality: dayQuality{quality(3*nc, 96), quality(3*nc, 3), quality(2*np, 96), quality(2*np, 3)}}
	d.hours[5].Consumed = 1.5
	if id != "" {
		d.first, _ = utils.ConvertRowIdToTime(daySumRowPrefix, id)
	}
	return d
}

// decode reads from a stored entry exactly what reduce takes from the full sum, also for a SourceIdx past the end
// (a metering point added later) and a point named twice; a truncated entry is refused.
func TestDailyReducerDecodeAsReduce(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	reducer := &dailyReducer{cons: []int{3, 0, 9, 3}, prod: []int{1, 4}}
	for _, only := range []*dailyReducer{{cons: []int{1}}, {prod: []int{0}}} { // no producers or no consumers requested
		raw := randomDaySum(r, "CP/2025/05/02/00/00/00", 5, 2).encode()
		full, err := decodeDaySum(raw)
		require.NoError(t, err)
		got, err := only.decode(raw)
		require.NoError(t, err)
		assert.Equal(t, only.reduce(full), got)
		assert.Len(t, got.cons, len(only.cons), "none requested is none, not all")
		assert.Len(t, got.prod, len(only.prod), "none requested is none, not all")
	}
	for _, d := range []*daySum{randomDaySum(r, "CP/2025/05/02/00/00/00", 5, 2), randomDaySum(r, "", 0, 0)} {
		raw := d.encode()
		got, err := reducer.decode(raw)
		require.NoError(t, err)
		full, err := decodeDaySum(raw)
		require.NoError(t, err)
		want := reducer.reduce(full)
		assert.Equal(t, want, got)
		assert.Zero(t, got.hours[5].Consumed, "no hours")
		assert.Len(t, got.cons, 4)
		assert.Len(t, got.quality.prodQoV, 4)
		for n := 0; n < len(raw); n += 97 {
			_, err := reducer.decode(raw[:n])
			assert.ErrorIs(t, err, errDaySumFormat, "truncated at %d", n)
		}
	}
	d := randomDaySum(r, "CP/2025/05/02/00/00/00", 5, 2)
	got := reducer.reduce(d)
	assert.Equal(t, []float64{d.cons[3], d.cons[0], 0, d.cons[3]}, got.cons, "index 9 past the end reads 0")
	assert.Equal(t, d.quality.prodCount[2:4], got.quality.prodCount[0:2])
}

// The day sums /daily keeps follow the request: for one metering point over a year far less than for all 2,500
// (2,000 consumers, 500 producers). Measured as the live heap after loading; before item 8 both were about 26 MB.
func TestDailyMemoryFollowsTheRequest(t *testing.T) {
	db := testsupport.TempStore(t, dashTenant, dashEcId)
	var cps []*model.CounterPointMeta
	var ids []string
	for i := 0; i < 2500; i++ {
		dir, idx := model.CONSUMER_DIRECTION, i
		if i >= 2000 {
			dir, idx = model.PRODUCER_DIRECTION, i-2000
		}
		id := fmt.Sprintf("AT%031d", i)
		cps = append(cps, &model.CounterPointMeta{ID: id, Name: id, SourceIdx: idx, Dir: dir,
			PeriodStart: "01.01.2026 00:00:00", PeriodEnd: "31.12.2026 23:45:00"})
		ids = append(ids, id)
	}
	require.NoError(t, db.SetMeta(&model.RawSourceMeta{Id: "cpmeta/0", CounterPoints: cps, NumberOfMetering: len(cps)}))
	r := rand.New(rand.NewSource(1))
	for day := dayOf(2026, 1, 1); day.Year() == 2026; day = day.AddDate(0, 0, 1) {
		id, _ := utils.ConvertUnixTimeToRowId("CP/", day)
		require.NoError(t, db.PutDaySum(ebow.DaySumKey(day), randomDaySum(r, id, 2000, 500).encode()))
	}
	setDaySums(t, true)
	held := func(meters []string) int64 {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		d, err := LoadDaily(dashTenant, dashEcId, dayOf(2026, 1, 1), dayOf(2026, 12, 31), meters)
		require.NoError(t, err)
		require.Len(t, d.sums, 365)
		runtime.GC()
		runtime.ReadMemStats(&after)
		runtime.KeepAlive(d)
		return int64(after.HeapAlloc) - int64(before.HeapAlloc)
	}
	one, all := held(ids[:1]), held(ids)
	t.Logf("live heap of the loaded day sums: 1 metering point %d KB, 2,500 %d KB", one>>10, all>>10)
	assert.Greater(t, all, int64(15<<20), "2,500 metering points: about 26 MB")
	assert.Less(t, one, int64(4<<20), "one metering point: about 1.5 MB")
}
