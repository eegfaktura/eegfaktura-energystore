package ebow

// Prototype day sums (branch proto/tagessummen-2026-11-30, concept "Tagessummen im energystore (v1)",
// approach B). Nothing in the service calls these functions; only the prototype test in calculation does.

import (
	"strings"
	"sync"

	"github.com/dgraph-io/badger/v4"

	"at.ourproject/energystore/model"
)

// DaySumBucket holds one entry per community and day under DAY/jjjj/mm/tt, next to rawdata and metadata.
const DaySumBucket = "daysum"

// TryLockWrites takes the write lock of LockWrites without waiting. ok is false when an import, Excel
// upload or delete holds it; the caller then must not store a day sum.
func (b *BowStorage) TryLockWrites() (unlock func(), ok bool) {
	name := poolKey(b.tenant, b.ecId)
	turns.mu.Lock()
	l, found := turns.m[name]
	if !found {
		l = &sync.Mutex{}
		turns.m[name] = l
	}
	turns.mu.Unlock()
	if !l.TryLock() {
		return nil, false
	}
	return l.Unlock, true
}

// GetDaySums returns the raw entries whose key starts with prefix (e.g. "DAY/2025/").
func (b *BowStorage) GetDaySums(prefix string) (map[string][]byte, error) {
	out := map[string][]byte{}
	bucket, ok := b.db.bucket(DaySumBucket)
	if !ok {
		return out, nil
	}
	p := bucket.internalKey([]byte(prefix))
	err := b.db.db.View(func(txn *badger.Txn) error {
		opts := badger.DefaultIteratorOptions
		opts.Prefix = p
		it := txn.NewIterator(opts)
		defer it.Close()
		for it.Seek(p); it.ValidForPrefix(p); it.Next() {
			v, err := it.Item().ValueCopy(nil)
			if err != nil {
				return err
			}
			out[string(it.Item().Key()[bucketIdSize:])] = v
		}
		return nil
	})
	return out, err
}

// GetDaySum returns one raw entry, ErrNotFound when it is missing.
func (b *BowStorage) GetDaySum(key string) ([]byte, error) {
	bucket, ok := b.db.bucket(DaySumBucket)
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

// PutDaySum stores one entry. The caller holds TryLockWrites.
func (b *BowStorage) PutDaySum(key string, v []byte) error {
	return b.db.Bucket(DaySumBucket).PutBytes(key, v)
}

// DropDaySums removes every day sum of the store (tool "Summen löschen"; the prototype uses it to
// measure the first fetch again).
func (b *BowStorage) DropDaySums() error {
	bucket, ok := b.db.bucket(DaySumBucket)
	if !ok {
		return nil
	}
	return b.db.db.DropPrefix(bucket.id[:])
}

// SetLinesDiscardDaySums is SetLines with the discard of approach B: first delete the day sums of every
// day the lines touch, then write the lines. The real change would do this inside SetLinesRaw.
func (b *BowStorage) SetLinesDiscardDaySums(lines []*model.RawSourceLine) error {
	if bucket, ok := b.db.bucket(DaySumBucket); ok {
		days := map[string]bool{}
		for _, l := range lines {
			// CP/jjjj/mm/tt/hh/mm/ss -> DAY/jjjj/mm/tt
			if parts := strings.SplitN(l.Id, "/", 5); len(parts) == 5 {
				days["DAY/"+parts[1]+"/"+parts[2]+"/"+parts[3]] = true
			}
		}
		err := b.db.db.Update(func(txn *badger.Txn) error {
			for k := range days {
				if err := txn.Delete(bucket.internalKey([]byte(k))); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return b.SetLines(lines)
}
