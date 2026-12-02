package ebow

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A bucket DB.Bucket cannot create carries only its error and no db. Every write must return that error
// instead of reading b.db first (prod 2026-12-02: PutDaySum panicked in every report that stored a day sum).
func TestBucketWithoutDbReturnsItsError(t *testing.T) {
	db := OpenTestDB(t)
	db.Put("arrows", Arrow{Id: "1"})
	db.Close()

	ro := db.OpenAgain(SetReadOnly(true))
	defer ro.Close()
	b := ro.DB().Bucket("not-there")

	assert.ErrorIs(t, b.PutBytes("k", []byte("v")), ErrNotFound)
	assert.ErrorIs(t, b.Put(Arrow{Id: "2"}), ErrNotFound)
	assert.ErrorIs(t, b.PutBatch([]interface{}{Arrow{Id: "3"}}), ErrNotFound)
	assert.ErrorIs(t, b.Delete("k"), ErrNotFound)
}
