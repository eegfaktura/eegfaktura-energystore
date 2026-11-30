package scenario_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"at.ourproject/energystore/model"
	"at.ourproject/energystore/mqttclient"
	"at.ourproject/energystore/store"
	"at.ourproject/energystore/store/ebow"
)

// S15 — precomputed day sums (concept "Tagessummen im energystore (v1)", criterion 10): at the end of an
// import session the days it imported get their sums, byte for byte the lazy ones, and a raw-data delete or
// an Excel upload of such a day while the precompute runs leaves no stale sum.

// writerCtx runs write when Err is asked the at-th time. PrecomputeDaySums asks once before each day, without
// holding the write lock, so the writer runs between two days of the precompute.
type writerCtx struct {
	context.Context
	calls, at int
	write     func()
}

func (c *writerCtx) Err() error {
	if c.calls++; c.calls == c.at {
		c.write()
	}
	return nil
}

// importSession imports 1 and 2 June for the consumer and the producer in one batch and ends the session as
// the dispatcher does when it is idle: precompute, then close.
func importSession(t *testing.T, ctx context.Context) {
	t.Helper()
	imp := mqttclient.NewTenantEnergyImporter(tenant, &mqttclient.MQTTStreamer{})
	errs := imp.ImportBatch(context.Background(), []*model.MqttEnergyMessage{consumerMsg(june1, 192, "L1"), producerMsg(june1, 192, "L1")})
	require.Equal(t, []error{nil, nil}, errs)
	imp.PrecomputeDaySums(ctx)
	imp.Close()
}

func storedDaySums(t *testing.T) map[string][]byte {
	t.Helper()
	db, err := ebow.OpenStorage(tenant, ecId)
	require.NoError(t, err)
	defer db.Close()
	sums, err := db.GetDaySums("DAY/0000", "DAY/9999")
	require.NoError(t, err)
	return sums
}

// asLazy: the stored sums are the ones the report computes from the rows (dropped, then stored again by the
// report), and the report equals the one from the rows.
func asLazy(t *testing.T, want map[string][]byte) {
	t.Helper()
	db, err := ebow.OpenStorage(tenant, ecId)
	require.NoError(t, err)
	require.NoError(t, db.DropDaySums())
	db.Close()
	got := juneReport(t, true)
	assert.Equal(t, want, storedDaySums(t))
	assert.Equal(t, juneReport(t, false), got)
}

func TestS15_PrecomputeAsLazy(t *testing.T) {
	community(t)
	importSession(t, context.Background())
	sums := storedDaySums(t)
	assert.Len(t, sums, 2, "1 and 2 June")
	asLazy(t, sums)
}

// The delete runs before the precompute reaches 1 June: the sum is that of the rows after the delete.
func TestS15_PrecomputeWithRawDataDelete(t *testing.T) {
	community(t)
	importSession(t, &writerCtx{Context: context.Background(), at: 1, write: func() {
		_, _, err := store.DeleteRawDataForMeteringPoint(tenant, ecId, consumer, june1.Add(10*time.Hour), june1.Add(11*time.Hour), false)
		require.NoError(t, err)
	}})
	sums := storedDaySums(t)
	assert.Len(t, sums, 2)
	asLazy(t, sums)
}

// The upload runs after the precompute stored 1 June: the upload drops it, no stale sum stays.
func TestS15_PrecomputeWithExcelUpload(t *testing.T) {
	community(t)
	importSession(t, &writerCtx{Context: context.Background(), at: 2, write: func() {
		rows := dayRows(june1)
		for i := range rows {
			rows[i].g1 = fmt.Sprint(2 * cons(i))
		}
		require.NoError(t, uploadExcel(t, rows, "CONSUMPTION", true))
	}})
	sums := storedDaySums(t)
	assert.NotContains(t, sums, "DAY/2026/06/01", "dropped by the upload")
	assert.Contains(t, sums, "DAY/2026/06/02")
	got := juneReport(t, true)
	assert.Equal(t, juneReport(t, false), got)
}
