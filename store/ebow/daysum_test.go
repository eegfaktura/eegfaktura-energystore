package ebow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"at.ourproject/energystore/model"
)

func daySumStore(t *testing.T) *BowStorage {
	t.Helper()
	db, err := OpenStorageTest("TE100289", "RC100289", t.TempDir())
	require.NoError(t, err)
	t.Cleanup(db.CloseTestDriver)
	for _, k := range []string{"DAY/2025/03/29", "DAY/2025/03/30", "DAY/2025/03/31", "DAY/2025/04/01"} {
		require.NoError(t, db.PutDaySum(k, []byte(k)))
	}
	return db
}

// daySumsIn returns the day sums EachDaySum reads from first to last, by key.
func daySumsIn(t *testing.T, db *BowStorage, first, last string) map[string][]byte {
	t.Helper()
	sums := map[string][]byte{}
	require.NoError(t, db.EachDaySum(first, last, func(key string, v []byte) error {
		sums[key] = append([]byte(nil), v...)
		return nil
	}))
	return sums
}

func daySumKeys(t *testing.T, db *BowStorage) []string {
	t.Helper()
	var keys []string
	for k := range daySumsIn(t, db, "DAY/0000", "DAY/9999") {
		keys = append(keys, k)
	}
	return keys
}

func TestDaySumKey(t *testing.T) {
	assert.Equal(t, "DAY/2025/03/09", DaySumKey(time.Date(2025, 3, 9, 23, 45, 0, 0, time.Local)))
	assert.Equal(t, "CP/2025/03/09/", DayRowPrefix("CP", time.Date(2025, 3, 9, 23, 45, 0, 0, time.Local)))
}

// EachDaySum reads the keys from first to last, both included, and nothing of the rows.
func TestEachDaySumRange(t *testing.T) {
	db := daySumStore(t)
	require.NoError(t, db.SetLines([]*model.RawSourceLine{{Id: "CP/2025/05/01/00/00/00"}}))

	sums := daySumsIn(t, db, "DAY/2025/03/30", "DAY/2025/03/31")
	assert.Equal(t, map[string][]byte{"DAY/2025/03/30": []byte("DAY/2025/03/30"), "DAY/2025/03/31": []byte("DAY/2025/03/31")}, sums)

	v, err := db.GetDaySum("DAY/2025/04/01")
	require.NoError(t, err)
	assert.Equal(t, []byte("DAY/2025/04/01"), v)
	_, err = db.GetDaySum("DAY/2025/04/02")
	assert.ErrorIs(t, err, ErrNotFound)
}

// Writing rows drops the sums of exactly their days, before the rows are written: SetLines and SetLine.
func TestWritingRowsDiscardsDaySums(t *testing.T) {
	db := daySumStore(t)
	require.NoError(t, db.SetLines([]*model.RawSourceLine{
		{Id: "CP/2025/03/30/00/00/00"}, {Id: "CP/2025/03/30/00/15/00"}, {Id: "CP/2025/04/01/23/45/00"},
	}))
	assert.ElementsMatch(t, []string{"DAY/2025/03/29", "DAY/2025/03/31"}, daySumKeys(t, db))

	require.NoError(t, db.SetLine(&model.RawSourceLine{Id: "CP/2025/03/31/12/00/00"}))
	assert.ElementsMatch(t, []string{"DAY/2025/03/29"}, daySumKeys(t, db))
}

// Without any stored sum the store has no day-sum bucket, and writing rows does not create one.
func TestDiscardWithoutDaySums(t *testing.T) {
	db, err := OpenStorageTest("TE100289", "RC100289", t.TempDir())
	require.NoError(t, err)
	defer db.CloseTestDriver()
	require.NoError(t, db.SetLines([]*model.RawSourceLine{{Id: "CP/2025/03/30/00/00/00"}}))
	assert.NotContains(t, db.db.Buckets(), daySumBucket)
}

func TestDeleteAndDropDaySums(t *testing.T) {
	db := daySumStore(t)
	require.NoError(t, db.DeleteDaySum("DAY/2025/03/30"))
	assert.ElementsMatch(t, []string{"DAY/2025/03/29", "DAY/2025/03/31", "DAY/2025/04/01"}, daySumKeys(t, db))

	require.NoError(t, db.SetLines([]*model.RawSourceLine{{Id: "CP/2025/05/01/00/00/00"}}))
	require.NoError(t, db.DropDaySums())
	assert.Empty(t, daySumKeys(t, db))
	l := &model.RawSourceLine{Id: "CP/2025/05/01/00/00/00"}
	assert.NoError(t, db.GetLine(l), "the rows stay")
}

// TryLockWrites fails while LockWrites is held (import, upload, delete) and does not wait.
func TestTryLockWrites(t *testing.T) {
	db := daySumStore(t)
	unlock := db.LockWrites()
	_, ok := db.TryLockWrites()
	assert.False(t, ok)
	unlock()

	unlockTry, ok := db.TryLockWrites()
	require.True(t, ok)
	_, ok = db.TryLockWrites()
	assert.False(t, ok, "held by the report")
	unlockTry()
}

// TakeDiscardedDays returns the days of the CP rows written through the handle, once, in ascending order.
func TestTakeDiscardedDays(t *testing.T) {
	db := daySumStore(t)
	assert.Empty(t, db.TakeDiscardedDays())
	require.NoError(t, db.SetLines([]*model.RawSourceLine{
		{Id: "CP/2025/03/31/00/00/00"}, {Id: "CP/2025/03/30/02/00/00"}, {Id: "CP/2025/03/31/00/15/00"}, {Id: "XX/2025/04/01/00/00/00"}}))
	require.NoError(t, db.SetLine(&model.RawSourceLine{Id: "CP/2025/10/26/02/00/00"}))

	day := func(m time.Month, d int) time.Time { return time.Date(2025, m, d, 0, 0, 0, 0, time.Local) }
	assert.Equal(t, []time.Time{day(3, 30), day(3, 31), day(10, 26)}, db.TakeDiscardedDays())
	assert.Empty(t, db.TakeDiscardedDays(), "taken")
}
