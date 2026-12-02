package ebow

import (
	"encoding/binary"
	"testing"

	"github.com/dgraph-io/badger/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setBucketSequence moves the bucket id sequence of db to next. 62000 is past MaxBuckets, as in old prod stores
// whose opens lost their leases (energystore 261202-mm1).
func setBucketSequence(t *testing.T, db *DB, next uint64) {
	require.NoError(t, db.bucketId.Release())
	v := make([]byte, 8)
	binary.BigEndian.PutUint64(v, next)
	require.NoError(t, db.db.Update(func(txn *badger.Txn) error { return txn.Set(bucketIdSequence, v) }))
	var err error
	db.bucketId, err = db.db.GetSequence(bucketIdSequence, 1e3)
	require.NoError(t, err)
}

func bucketIdOf(t *testing.T, db *DB, name string) uint16 {
	b, ok := db.bucket(name)
	require.True(t, ok, name)
	return binary.BigEndian.Uint16(b.id[:])
}

// The prod layout: buckets at the starts of leases far apart. With the sequence used up, a new bucket takes the
// lowest free id, in the gap below the high bucket; the old buckets keep their records, and the new bucket keeps
// its id after a reopen.
func TestCreateBucketAfterExhaustedSequence(t *testing.T) {
	db := OpenTestDB(t)
	defer db.Close() // after a failed require; the Close below makes it a no-op
	db.Put("rawdata", Arrow{Id: "1", Length: 7})
	setBucketSequence(t, db.db, 5000)
	db.Put("metadata", Arrow{Id: "m", Length: 9})
	require.Equal(t, uint16(8*256+5000), bucketIdOf(t, db.db, "metadata"))
	setBucketSequence(t, db.db, 62000)

	db.Put("daysum", Arrow{Id: "d", Length: 3})
	assert.Equal(t, uint16(8*256+1), bucketIdOf(t, db.db, "daysum"))
	db.Close()

	again := db.OpenAgain()
	defer again.Close()
	assert.Equal(t, uint16(8*256+1), bucketIdOf(t, again.db, "daysum"))
	var raw, meta, day Arrow
	again.Get("rawdata", "1", &raw)
	again.Get("metadata", "m", &meta)
	again.Get("daysum", "d", &day)
	assert.Equal(t, []int{7, 9, 3}, []int{raw.Length, meta.Length, day.Length})
}

// An id that prefixes keys (data of a bucket whose meta record was never written) is skipped.
func TestCreateBucketSkipsIdWithData(t *testing.T) {
	db := OpenTestDB(t)
	defer db.Close()
	db.Put("rawdata", Arrow{Id: "1"})
	setBucketSequence(t, db.db, 62000)
	orphan := []byte{0x08, 0x01, 'x'}
	require.NoError(t, db.db.db.Update(func(txn *badger.Txn) error { return txn.Set(orphan, []byte("v")) }))

	db.Put("daysum", Arrow{Id: "d"})
	assert.Equal(t, uint16(8*256+2), bucketIdOf(t, db.db, "daysum"))
}
