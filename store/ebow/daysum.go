package ebow

import (
	"bytes"
	"sort"
	"strings"
	"time"

	"github.com/dgraph-io/badger/v4"

	"at.ourproject/energystore/model"
)

// Day sums (concept "Tagessummen im energystore (v1)", platform#289): the energy report keeps the summed values
// of one calendar day under DAY/jjjj/mm/tt in a bucket of their own. The calculation package computes and
// encodes them; this file only stores them and drops them whenever rows of their day are written.
const daySumBucket = "daysum"

// dayLayout is the day part jjjj/mm/tt of row ids (CP/jjjj/mm/tt/hh/mm/ss) and of day sum keys.
const (
	dayLayout       = "2006/01/02"
	daySumKeyLayout = "DAY/" + dayLayout
)

// DaySumKey is the key of the day sum of day (local date): DAY/jjjj/mm/tt.
func DaySumKey(day time.Time) string { return day.Format(daySumKeyLayout) }

// DayRowPrefix is the key prefix of the rows of day (local date): prefix/jjjj/mm/tt/.
func DayRowPrefix(prefix string, day time.Time) string {
	return prefix + "/" + day.Format(dayLayout) + "/"
}

// TryLockWrites takes the lock of LockWrites without waiting. ok is false while an import, an Excel upload
// or a delete holds it; the caller must then not store a day sum.
func (b *BowStorage) TryLockWrites() (unlock func(), ok bool) {
	l := turns.mutex(poolKey(b.tenant, b.ecId))
	if !l.TryLock() {
		return nil, false
	}
	return l.Unlock, true
}

// GetDaySums returns the stored day sums with keys from first to last (both included), by key. It holds the whole
// range in memory: a helper for tests and inspection; readers use EachDaySum.
func (b *BowStorage) GetDaySums(first, last string) (map[string][]byte, error) {
	sums := map[string][]byte{}
	err := b.EachDaySum(first, last, func(key string, v []byte) error {
		sums[key] = append([]byte(nil), v...)
		return nil
	})
	return sums, err
}

// EachDaySum calls fn with every stored day sum with a key from first to last (both included), in key order. v
// is valid only during the call: fn decodes it and does not keep it, so one entry at a time is in memory.
func (b *BowStorage) EachDaySum(first, last string, fn func(key string, v []byte) error) error {
	bucket, ok := b.db.bucket(daySumBucket)
	if !ok {
		return nil
	}
	from, until := bucket.internalKey([]byte(first)), bucket.internalKey([]byte(last))
	return b.db.db.View(func(txn *badger.Txn) error {
		opts := badger.DefaultIteratorOptions
		opts.Prefix = bucket.id[:]
		opts.PrefetchValues = false // read each value when fn takes it, not up to 100 ahead
		it := txn.NewIterator(opts)
		defer it.Close()
		for it.Seek(from); it.Valid() && bytes.Compare(it.Item().Key(), until) <= 0; it.Next() {
			key := string(it.Item().Key()[bucketIdSize:])
			if err := it.Item().Value(func(v []byte) error { return fn(key, v) }); err != nil {
				return err
			}
		}
		return nil
	})
}

// GetDaySum returns one stored day sum, ErrNotFound when there is none.
func (b *BowStorage) GetDaySum(key string) ([]byte, error) {
	bucket, ok := b.db.bucket(daySumBucket)
	if !ok {
		return nil, ErrNotFound
	}
	var v []byte
	err := b.db.db.View(func(txn *badger.Txn) error {
		item, err := txn.Get(bucket.internalKey([]byte(key)))
		if err == badger.ErrKeyNotFound {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		v, err = item.ValueCopy(nil)
		return err
	})
	return v, err
}

// PutDaySum stores one day sum. The caller holds the write lock (TryLockWrites or LockWrites), so no writer
// changes the rows of the day between reading them and storing their sum.
func (b *BowStorage) PutDaySum(key string, v []byte) error {
	return b.db.Bucket(daySumBucket).PutBytes(key, v)
}

// DeleteDaySum drops one day sum.
func (b *BowStorage) DeleteDaySum(key string) error {
	return b.deleteDaySums([]string{key})
}

// DropDaySums drops every day sum of the store (tool daysums-drop).
func (b *BowStorage) DropDaySums() error {
	bucket, ok := b.db.bucket(daySumBucket)
	if !ok {
		return nil
	}
	return b.db.db.DropPrefix(bucket.id[:])
}

// discardDaySums drops the day sums of every day the lines belong to. Every writer of rows calls it before
// it writes them: if the write fails half way, the sum is missing, never stale. The days of CP rows are also
// kept in the handle for TakeDiscardedDays.
func (b *BowStorage) discardDaySums(lines []*model.RawSourceLine) error {
	seen := map[string]bool{}
	var keys []string
	for _, l := range lines {
		// CP/jjjj/mm/tt/hh/mm/ss -> DAY/jjjj/mm/tt: the day part (dayLayout) of the id taken as text, unparsed
		if p := strings.SplitN(l.Id, "/", 5); len(p) == 5 {
			if k := "DAY/" + strings.Join(p[1:4], "/"); !seen[k] {
				seen[k] = true
				keys = append(keys, k)
				if p[0] == "CP" {
					if b.discarded == nil {
						b.discarded = map[string]bool{}
					}
					b.discarded[k] = true
				}
			}
		}
	}
	return b.deleteDaySums(keys)
}

// TakeDiscardedDays returns the days (local midnight, ascending) whose sums writes of CP rows through this
// handle dropped since it was opened or last asked, and forgets them. The MQTT import computes them again
// at the end of its session (calculation.PrecomputeDaySums). Not safe for concurrent use with writes
// through the same handle.
func (b *BowStorage) TakeDiscardedDays() []time.Time {
	days := make([]time.Time, 0, len(b.discarded))
	for k := range b.discarded {
		if day, err := time.ParseInLocation(daySumKeyLayout, k, time.Local); err == nil {
			days = append(days, day)
		}
	}
	b.discarded = nil
	sort.Slice(days, func(i, j int) bool { return days[i].Before(days[j]) })
	return days
}

func (b *BowStorage) deleteDaySums(keys []string) error {
	bucket, ok := b.db.bucket(daySumBucket)
	if !ok || len(keys) == 0 {
		return nil
	}
	return b.db.db.Update(func(txn *badger.Txn) error {
		for _, k := range keys {
			if err := txn.Delete(bucket.internalKey([]byte(k))); err != nil {
				return err
			}
		}
		return nil
	})
}
