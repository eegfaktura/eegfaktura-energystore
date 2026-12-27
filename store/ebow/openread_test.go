package ebow

import (
	"path/filepath"
	"testing"

	"at.ourproject/energystore/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A read of a store that does not exist gets an empty store and leaves nothing behind: no
// directory and no pool entry (#36).
func TestOpenStorageForReadOfMissingStore(t *testing.T) {
	base := vlogGCTestBase(t)
	st, err := OpenStorageForRead("TE100001", "RC999999")
	require.NoError(t, err)
	_, err = st.GetMeta(model.MetaRecordId)
	assert.ErrorIs(t, err, ErrNotFound)
	st.Close()
	st.Close() // a second Close does nothing

	assert.NoDirExists(t, filepath.Join(base, "te100001"))
	_, pooled := connectionPool.lookup("TE100001", "RC999999")
	assert.False(t, pooled)
}

// A store that exists is read through the pool, with its data.
func TestOpenStorageForReadOfExistingStore(t *testing.T) {
	vlogGCTestBase(t)
	st, err := OpenStorage("TE100001", "RC100001")
	require.NoError(t, err)
	require.NoError(t, st.SetMeta(&model.RawSourceMeta{Id: model.MetaRecordId, NumberOfMetering: 3}))
	st.Close()

	st, err = OpenStorageForRead("te100001", "RC100001")
	require.NoError(t, err)
	defer st.Close()
	meta, err := st.GetMeta(model.MetaRecordId)
	require.NoError(t, err)
	assert.Equal(t, 3, meta.NumberOfMetering)
}

func TestOpenStorageForReadRejectsInvalidIds(t *testing.T) {
	for _, c := range []struct{ tenant, ecId string }{{"TE100200", "../../etc"}, {"..", "RC100001"}, {"TE1002000", "RC100001"}} {
		st, err := OpenStorageForRead(c.tenant, c.ecId)
		assert.Error(t, err, "tenant=%q ecId=%q", c.tenant, c.ecId)
		assert.Nil(t, st)
	}
}
