package mocks

import (
	"errors"
	"testing"

	"at.ourproject/energystore/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// What a test passes to Return is what the mock returns; without values it answers as it always did.
func TestMockBowStorageHonoursConfiguredReturns(t *testing.T) {
	boom := errors.New("boom")
	ms := &MockBowStorage{}
	ms.On("GetLine", &model.RawSourceLine{Id: "bad"}).Return(boom)
	ms.On("GetLine", mock.Anything)
	assert.ErrorIs(t, ms.GetLine(&model.RawSourceLine{Id: "bad"}), boom)
	assert.NoError(t, ms.GetLine(&model.RawSourceLine{Id: "good"}))

	rec := &model.RawSourceMeta{Id: "cpmeta/0"}
	ms.On("GetMeta", "plain").Return(rec)
	ms.On("GetMeta", "failing").Return(rec, boom)
	got, err := ms.GetMeta("plain")
	require.NoError(t, err)
	assert.Same(t, rec, got)
	_, err = ms.GetMeta("failing")
	assert.ErrorIs(t, err, boom)

	ms.On("ListBuckets").Return([]string{"rawdata"}, nil).Once()
	names, err := ms.ListBuckets()
	require.NoError(t, err)
	assert.Equal(t, []string{"rawdata"}, names)
	ms.On("ListBuckets").Return()
	names, err = ms.ListBuckets()
	require.NoError(t, err)
	assert.Empty(t, names)
}
