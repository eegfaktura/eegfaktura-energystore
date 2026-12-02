package ebow

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A bucket DB.Bucket cannot create carries only its error and no db. Every write must return that error
// instead of reading b.db first (prod 2026-12-02: PutDaySum panicked in every report that stored a day sum).
func TestBucketWithoutDbReturnsItsError(t *testing.T) {
	bucketErr := errors.New("bucket cannot be created")
	b := &Bucket{err: bucketErr}

	assert.Same(t, bucketErr, b.PutBytes("k", []byte("v")))
	assert.Same(t, bucketErr, b.Put(Arrow{Id: "2"}))
	assert.Same(t, bucketErr, b.PutBatch([]interface{}{Arrow{Id: "3"}}))
	assert.Same(t, bucketErr, b.Delete("k"))
}
