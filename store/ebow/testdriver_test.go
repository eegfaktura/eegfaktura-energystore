package ebow

import (
	"fmt"
	"path/filepath"
)

// OpenStorageTest opens tenant/ecId under basedir without the pool, the directory named as given (the pool
// lowercases the tenant). Tests of other packages open their stores through testsupport.TempStore.
func OpenStorageTest(tenant, ecId string, basedir string) (*BowStorage, error) {
	unlock := turns.lock(tenant)
	db, err := Open(filepath.Join(fmt.Sprintf("%s/%s", basedir, tenant), ecId))
	if err != nil {
		unlock()
		return nil, err
	}
	return &BowStorage{db, nil, tenant, ecId, unlock, nil}, nil
}

func (b *BowStorage) CloseTestDriver() {
	_ = b.db.Close()
	b.unlock()
}
