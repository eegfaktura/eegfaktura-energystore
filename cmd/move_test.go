package cmd

import (
	"testing"

	"at.ourproject/energystore/internal/testsupport"
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store/ebow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	moveRow   = "CP/2023/01/01/00/00/00"
	moveBegin = "01.01.2023 00:00:00"
	moveEnd   = "01.01.2023 00:15:00"
)

// seedMove stores a meta record with the given metering points and one row, and points the command at it.
func seedMove(t *testing.T, name string, producers []float64, cps ...*model.CounterPointMeta) {
	t.Helper()
	oldTenant, oldEcId, oldMeter, oldDir := tenant, ecId, meter, dir
	t.Cleanup(func() { tenant, ecId, meter, dir = oldTenant, oldEcId, oldMeter, oldDir })
	dir = testsupport.UseTempPersistence(t)
	tenant, ecId, meter = "TE100200", "TE100200", name

	db, err := ebow.OpenStorage(tenant, ecId)
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, db.SetMeta(testsupport.CpMeta(cps...)))
	require.NoError(t, db.SetLines([]*model.RawSourceLine{
		testsupport.RawLineQoV(moveRow, []float64{1, 2, 3}, producers, []int{1, 2, 3}, make([]int, len(producers))),
	}))
}

func readMove(t *testing.T) (*model.RawSourceMeta, model.RawSourceLine) {
	t.Helper()
	db, err := ebow.OpenStorage(tenant, ecId)
	require.NoError(t, err)
	defer db.Close()
	m, err := db.GetMeta("cpmeta/0")
	require.NoError(t, err)
	line := model.RawSourceLine{Id: moveRow}
	require.NoError(t, db.GetLine(&line))
	return m, line
}

// Tracking energystore 261205-mm4: a producer move copied no rows but still flipped cpmeta/0.
func TestMoveRefusesProducerAndChangesNothing(t *testing.T) {
	seedMove(t, "AT0010000000000000000000000000002", []float64{4, 5},
		testsupport.Consumer("AT0010000000000000000000000000001", 0, moveBegin, moveEnd),
		testsupport.Producer("AT0010000000000000000000000000002", 0, moveBegin, moveEnd))
	metaBefore, lineBefore := readMove(t)

	err := handleMove(moveCmd, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a consumer")
	metaAfter, lineAfter := readMove(t)
	assert.Equal(t, metaBefore, metaAfter, "meta unchanged")
	assert.Equal(t, lineBefore, lineAfter, "rows unchanged")
}

func TestMoveConsumerStillWorks(t *testing.T) {
	seedMove(t, "AT0010000000000000000000000000001", nil,
		testsupport.Consumer("AT0010000000000000000000000000001", 0, moveBegin, moveEnd))

	require.NoError(t, handleMove(moveCmd, nil))

	m, line := readMove(t)
	require.Len(t, m.CounterPoints, 1)
	assert.Equal(t, model.PRODUCER_DIRECTION, m.CounterPoints[0].Dir)
	assert.Equal(t, []float64{1, 2}, line.Producers, "consumer values moved to the producers")
	assert.Empty(t, line.Consumers)
	// tracking energystore 261205-mm6: the QoV values were cut with the already shortened Consumers length
	assert.Equal(t, []int{1, 2}, line.QoVProducers, "consumer QoV moved to the producers")
	assert.Empty(t, line.QoVConsumers, "no consumer QoV left behind")
}
