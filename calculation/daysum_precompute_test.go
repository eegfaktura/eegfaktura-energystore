package calculation

import (
	"context"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store/ebow"
)

// Acceptance criterion 10 of the concept, the part in this package: PrecomputeDaySums.

func allDaySums(t *testing.T, db *ebow.BowStorage) map[string][]byte {
	t.Helper()
	sums, err := db.GetDaySums("DAY/0000", "DAY/9999")
	require.NoError(t, err)
	return sums
}

// The precomputed sums are byte for byte the lazy ones, on every day with rows of yearRows (clock changes, a
// consumer joining, a day without its 00:00 row); days without rows are not stored.
func TestPrecomputeDaySumsMatchesLazy(t *testing.T) {
	db := rowStore(t, yearRows(), yearMeta()...)
	setDaySums(t, true)
	days := db.TakeDiscardedDays() // the days rowStore wrote
	require.Len(t, days, 334-3, "1 Jan to 30 Nov without the 3 days without rows")

	n, err := PrecomputeDaySums(context.Background(), db, days)
	require.NoError(t, err)
	assert.Equal(t, len(days), n)
	precomputed := allDaySums(t, db)
	require.Len(t, precomputed, len(days))

	require.NoError(t, db.DropDaySums())
	periodReport(t, db, 'Y', 2025, 0, yearRequest())
	lazy := allDaySums(t, db)
	for key, sum := range precomputed {
		assert.Equal(t, lazy[key], sum, key)
	}
}

// A day that has a sum keeps it (another report or session stored it meanwhile).
func TestPrecomputeDaySumsKeepsStoredSum(t *testing.T) {
	db := rowStore(t, yearRows(), yearMeta()...)
	setDaySums(t, true)
	stored := (&daySum{firstId: "CP/2025/05/02/00/00/00", cons: []float64{1}}).encode()
	require.NoError(t, db.PutDaySum("DAY/2025/05/02", stored))

	_, err := PrecomputeDaySums(context.Background(), db, []time.Time{time.Date(2025, 5, 2, 0, 0, 0, 0, time.Local)})
	require.NoError(t, err)
	got, err := db.GetDaySum("DAY/2025/05/02")
	require.NoError(t, err)
	assert.Equal(t, stored, got)
}

// A writer (import, Excel upload, raw-data delete) that holds the lock when the precompute reaches the day:
// the precompute waits and stores the sum of what the writer wrote. A writer after it drops the sum. Forced
// order: the test holds LockWrites itself, as the writers do while they write.
func TestPrecomputeDaySumsWaitsForWriter(t *testing.T) {
	db := rowStore(t, yearRows(), yearMeta()...)
	setDaySums(t, true)
	may2 := time.Date(2025, 5, 2, 0, 0, 0, 0, time.Local)
	written := []*model.RawSourceLine{{Id: "CP/2025/05/02/00/00/00", Consumers: []float64{9, 9, 9}}}

	unlock := db.LockWrites()
	done := make(chan error, 1)
	go func() {
		_, err := PrecomputeDaySums(context.Background(), db, []time.Time{may2})
		done <- err
	}()
	require.NoError(t, db.SetLines(written))
	select {
	case <-done:
		t.Fatal("the precompute ran while the writer held the lock")
	default:
	}
	unlock()
	require.NoError(t, <-done)

	precomputed, err := db.GetDaySum("DAY/2025/05/02")
	require.NoError(t, err)
	fresh, err := computeDaySum(db, AllocDynamicV2, may2)
	require.NoError(t, err)
	assert.Equal(t, fresh.encode(), precomputed, "the sum of the rows the writer wrote")

	written[0].Consumers = []float64{8, 8, 8}
	require.NoError(t, db.SetLines(written))
	_, err = db.GetDaySum("DAY/2025/05/02")
	assert.ErrorIs(t, err, ebow.ErrNotFound, "a write after the precompute drops the sum")
}

// stopCtx ends when Err was asked n times (PrecomputeDaySums asks once before each day).
type stopCtx struct {
	context.Context
	n int
}

func (c *stopCtx) Err() error {
	if c.n--; c.n < 0 {
		return context.Canceled
	}
	return nil
}

// When ctx ends the precompute stops before the next day; the remaining days stay without a sum.
func TestPrecomputeDaySumsStopsWithCtx(t *testing.T) {
	db := rowStore(t, yearRows(), yearMeta()...)
	setDaySums(t, true)
	days := db.TakeDiscardedDays()

	n, err := PrecomputeDaySums(&stopCtx{Context: context.Background(), n: 2}, db, days)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 2, n)
	assert.Len(t, allDaySums(t, db), 2)
}

// With daysums.precompute or daysums.enabled off nothing is precomputed.
func TestPrecomputeDaySumsSwitchOff(t *testing.T) {
	db := rowStore(t, yearRows(), yearMeta()...)
	days := db.TakeDiscardedDays()

	setDaySums(t, true)
	viper.Set(daySumsPrecomputeKey, false)
	t.Cleanup(func() { viper.Set(daySumsPrecomputeKey, nil) })
	n, err := PrecomputeDaySums(context.Background(), db, days)
	require.NoError(t, err)
	assert.Zero(t, n)

	viper.Set(daySumsPrecomputeKey, true)
	setDaySums(t, false)
	n, err = PrecomputeDaySums(context.Background(), db, days)
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Empty(t, allDaySums(t, db))
}
