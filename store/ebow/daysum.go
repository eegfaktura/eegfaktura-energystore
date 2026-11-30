package ebow

import (
	"bytes"
	"fmt"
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

// DaySumKey is the key of the day sum of day (local date): DAY/jjjj/mm/tt.
func DaySumKey(day time.Time) string {
	return fmt.Sprintf("DAY/%.4d/%.2d/%.2d", day.Year(), day.Month(), day.Day())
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

// GetDaySums returns the stored day sums with keys from first to last (both included), by key.
func (b *BowStorage) GetDaySums(first, last string) (map[string][]byte, error) {
	sums := map[string][]byte{}
	bucket, ok := b.db.bucket(daySumBucket)
	if !ok {
		return sums, nil
	}
	from, until := bucket.internalKey([]byte(first)), bucket.internalKey([]byte(last))
	err := b.db.db.View(func(txn *badger.Txn) error {
		opts := badger.DefaultIteratorOptions
		opts.Prefix = bucket.id[:]
		it := txn.NewIterator(opts)
		defer it.Close()
		for it.Seek(from); it.Valid() && bytes.Compare(it.Item().Key(), until) <= 0; it.Next() {
			v, err := it.Item().ValueCopy(nil)
			if err != nil {
				return err
			}
			sums[string(it.Item().Key()[bucketIdSize:])] = v
		}
		return nil
	})
	return sums, err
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
		// CP/jjjj/mm/tt/hh/mm/ss -> DAY/jjjj/mm/tt
		if p := strings.SplitN(l.Id, "/", 5); len(p) == 5 {
			if k := "DAY/" + p[1] + "/" + p[2] + "/" + p[3]; !seen[k] {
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
		if day, err := time.ParseInLocation("DAY/2006/01/02", k, time.Local); err == nil {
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
