package calculation

import (
	"context"
	"time"

	"github.com/spf13/viper"

	"at.ourproject/energystore/internal/logging/glog"
	"at.ourproject/energystore/store/ebow"
)

// Precompute after the import (concept "Tagessummen im energystore (v1)", "Vorrechnen nach dem Import"): when
// the MQTT import of a community ends its session idle, it computes the day sums its writes dropped, so the
// first report after a delivery does not carry that time. Setting:
//   - daysums.precompute (default true): with false, or with daysums.enabled false, nothing is precomputed.
const daySumsPrecomputeKey = "daysums.precompute"

func init() {
	viper.SetDefault(daySumsPrecomputeKey, true)
}

// PrecomputeDaySums computes and stores the sums of days that have none, like the lazy path of the report,
// but waits for the write lock (LockWrites) of each day: nobody waits for it, and an import, Excel upload or
// raw-data delete of the same day either drops the stored sum after it or is finished before it reads the
// rows. It returns the number of days handled. It stops before the next day when ctx ends (ctx.Err), and
// after the first error; the remaining days stay without a sum. It asks ctx.Err exactly once before each day,
// without holding the lock: the tests stopCtx (daysum_precompute_test.go) and writerCtx (scenario S15) rely on it.
func PrecomputeDaySums(ctx context.Context, db *ebow.BowStorage, days []time.Time) (int, error) {
	if !daySumsEnabled() || !viper.GetBool(daySumsPrecomputeKey) {
		return 0, nil
	}
	for n, day := range days {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		if err := precomputeDaySum(db, day); err != nil {
			return n, err
		}
	}
	return len(days), nil
}

func precomputeDaySum(db *ebow.BowStorage, day time.Time) error {
	defer db.LockWrites()()
	_, err := storeDaySum(db, AllocDynamicV2, day, false)
	return err
}

// storeDaySum returns the stored sum of day or computes and stores it; the caller holds the write lock
// (lazyDaySum: TryLockWrites, precomputeDaySum: LockWrites).
func storeDaySum(db *ebow.BowStorage, allocFunc AllocationHandlerV2, day time.Time, storeEmpty bool) (*daySum, error) {
	key := ebow.DaySumKey(day)
	if raw, err := db.GetDaySum(key); err == nil {
		if d, err := decodeDaySum(raw); err == nil {
			return d, nil
		}
	}
	d, err := computeDaySum(db, allocFunc, day)
	if err != nil {
		return nil, err
	}
	if d.firstId == "" && !storeEmpty {
		return d, nil
	}
	if err := db.PutDaySum(key, d.encode()); err != nil {
		glog.Warningf("day sum %s not stored tenant=%s ecId=%s: %v", key, db.GetTenant(), db.GetEcId(), err)
	}
	return d, nil
}
