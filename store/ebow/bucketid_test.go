package ebow

import (
	"encoding/binary"
	"testing"

	"github.com/dgraph-io/badger/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// exhaustBucketIds moves the bucket id sequence of db past MaxBuckets, as in old prod stores whose opens lost
// their leases (energystore 261202-mm1).
func exhaustBucketIds(t *testing.T, db *DB) {
	require.NoError(t, db.bucketId.Release())
	next := make([]byte, 8)
	binary.BigEndian.PutUint64(next, 62000)
	require.NoError(t, db.db.Update(func(txn *badger.Txn) error { return txn.Set(bucketIdSequence, next) }))
	var err error
	db.bucketId, err = db.db.GetSequence(bucketIdSequence, 1e3)
	require.NoError(t, err)
}

func bucketIdOf(t *testing.T, db *DB, name string) uint16 {
	b, ok := db.bucket(name)
	require.True(t, ok, name)
	return binary.BigEndian.Uint16(b.id[:])
}

// With the sequence used up, a new bucket takes the lowest free id; the old buckets and their records stay,
// and the new bucket keeps its id after a reopen.
func TestCreateBucketAfterExhaustedSequence(t *testing.T) {
	db := OpenTestDB(t)
	db.Put("rawdata", Arrow{Id: "1", Length: 7})
	db.Put("metadata", Arrow{Id: "m"})
	exhaustBucketIds(t, db.db)

	db.Put("daysum", Arrow{Id: "d", Length: 3})
	assert.Equal(t, uint16(8*256+2), bucketIdOf(t, db.db, "daysum"))
	var a Arrow
	db.Get("rawdata", "1", &a)
	assert.Equal(t, 7, a.Length)
	db.Close()

	again := db.OpenAgain()
	defer again.Close()
	assert.Equal(t, uint16(8*256+2), bucketIdOf(t, again.db, "daysum"))
	again.Get("daysum", "d", &a)
	assert.Equal(t, 3, a.Length)
}

// An id that prefixes keys (data of a bucket whose meta record was never written) is skipped.
func TestCreateBucketSkipsIdWithData(t *testing.T) {
	db := OpenTestDB(t)
	defer db.Close()
	db.Put("rawdata", Arrow{Id: "1"})
	exhaustBucketIds(t, db.db)
	orphan := []byte{0x08, 0x01, 'x'}
	require.NoError(t, db.db.db.Update(func(txn *badger.Txn) error { return txn.Set(orphan, []byte("v")) }))

	db.Put("daysum", Arrow{Id: "d"})
	assert.Equal(t, uint16(8*256+2), bucketIdOf(t, db.db, "daysum"))
}
