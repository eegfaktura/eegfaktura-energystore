package mqttclient

import (
	"context"
	"sync"
	"testing"
	"time"

	"at.ourproject/energystore/internal/testsupport"
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store/ebow"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Acceptance criterion 10 of the concept "Tagessummen im energystore (v1)": the dispatcher precomputes the
// day sums when a session ends idle, not when it closes an executor for the cap or on shutdown, and a panic
// there does not stop it.

// precomputeRecorder counts what the dispatcher did with precomputingExecutors.
type precomputeRecorder struct {
	mu          sync.Mutex
	precomputed []string // tenants, in order
	closed      int
}

func (r *precomputeRecorder) snapshot() ([]string, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.precomputed...), r.closed
}

// precomputingExecutor finishes every batch. Its precompute panics with panics set; with entered set it
// signals there and waits for the end of ctx.
type precomputingExecutor struct {
	tenant  string
	rec     *precomputeRecorder
	panics  bool
	entered chan struct{}
}

func (e *precomputingExecutor) ExecuteBatch(_ context.Context, msgs []mqtt.Message) []bool {
	return allTrue(len(msgs))
}

func (e *precomputingExecutor) Close() {
	e.rec.mu.Lock()
	defer e.rec.mu.Unlock()
	e.rec.closed++
}

func (e *precomputingExecutor) PrecomputeDaySums(ctx context.Context) {
	e.rec.mu.Lock()
	e.rec.precomputed = append(e.rec.precomputed, e.tenant)
	e.rec.mu.Unlock()
	if e.panics {
		panic("boom")
	}
	if e.entered != nil {
		close(e.entered)
		<-ctx.Done()
	}
}

func precomputeDispatcher(maxOpen int, newExecutor func(tenant string) Executor) *TopicDispatcher {
	return newTopicDispatcher(context.Background(), dispatcherConfig{parallel: 1, batchMax: 50, maxOpen: maxOpen,
		idleTimeout: time.Hour, newExecutor: newExecutor})
}

// awaitClosed waits until the janitor's close of every executor is done (markClosed).
func awaitClosed(t *testing.T, d *TopicDispatcher) {
	t.Helper()
	require.Eventually(t, func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.open == 0
	}, 30*time.Second, time.Millisecond)
}

// A session of the real importer that ends idle leaves a sum for every day it imported.
func TestIdleClosePrecomputesDaySums(t *testing.T) {
	testsupport.UseTempPersistence(t)
	client := testsupport.NewFakeClient()
	d := precomputeDispatcher(32, func(tenant string) Executor {
		return NewTenantEnergyImporter(tenant, &MQTTStreamer{client: client})
	})
	t.Cleanup(d.Close)

	twoDays := make([]float64, 192)
	for i := range twoDays {
		twoDays[i] = float64(i+1) / 100
	}
	msgs := []*testsupport.Message{
		testsupport.CrMsgMessage(ackTenant, ackCrMsg(ackEcId, ackMeter).Payload(t)),
		testsupport.CrMsgMessage(ackTenant, testsupport.CrMsg(ackEcId, "AT0030000000000000000000000000002").
			Direction(model.PRODUCER_DIRECTION).Energy(ackDay.AddDate(0, 0, 1), "L1",
			map[model.MeterCodeValue][]float64{model.CODE_GEN: twoDays}).Payload(t)),
	}
	for _, m := range msgs {
		d.Submit(m)
	}
	awaitAcks(t, msgs)
	closeIdleAfterLanes(t, d, ackTenant)
	awaitClosed(t, d)

	db, err := ebow.OpenStorage(ackTenant, ackEcId)
	require.NoError(t, err)
	defer db.Close()
	sums, err := db.GetDaySums("DAY/0000", "DAY/9999")
	require.NoError(t, err)
	assert.Len(t, sums, 3, "1 to 3 June")
	for _, day := range []time.Time{ackDay, ackDay.AddDate(0, 0, 1), ackDay.AddDate(0, 0, 2)} {
		assert.Contains(t, sums, ebow.DaySumKey(day))
	}
}

// The cap closes an executor without precomputing (another tenant waits), and so does the shutdown.
func TestCapCloseAndShutdownDoNotPrecompute(t *testing.T) {
	rec := &precomputeRecorder{}
	d := precomputeDispatcher(1, func(tenant string) Executor { return &precomputingExecutor{tenant: tenant, rec: rec} })
	t.Cleanup(d.Close) // after a failed wait; Close may run twice
	a, b := laneMsg("TE100001", 0), laneMsg("TE100002", 0)
	d.Submit(a)
	awaitAcks(t, []*testsupport.Message{a})
	d.Submit(b) // the store of TE100001 is closed for the cap
	awaitAcks(t, []*testsupport.Message{b})
	d.Close()

	precomputed, closed := rec.snapshot()
	assert.Empty(t, precomputed)
	assert.Equal(t, 2, closed)
}

// A panic in the precompute is logged; the executor is closed all the same and the dispatcher goes on.
func TestPrecomputePanicKeepsDispatcher(t *testing.T) {
	rec := &precomputeRecorder{}
	d := precomputeDispatcher(32, func(tenant string) Executor {
		return &precomputingExecutor{tenant: tenant, rec: rec, panics: true}
	})
	t.Cleanup(d.Close)
	first := laneMsg("TE100001", 0)
	d.Submit(first)
	awaitAcks(t, []*testsupport.Message{first})
	closeIdleAfterLanes(t, d, "TE100001")
	awaitClosed(t, d)

	precomputed, closed := rec.snapshot()
	assert.Equal(t, []string{"TE100001"}, precomputed)
	assert.Equal(t, 1, closed)

	next := laneMsg("TE100001", 1)
	d.Submit(next)
	awaitAcks(t, []*testsupport.Message{next})
}

// The shutdown stops a running precompute (its ctx ends) and still closes the executor.
func TestShutdownStopsPrecompute(t *testing.T) {
	rec := &precomputeRecorder{}
	entered := make(chan struct{})
	d := precomputeDispatcher(32, func(tenant string) Executor {
		return &precomputingExecutor{tenant: tenant, rec: rec, entered: entered}
	})
	t.Cleanup(d.Close) // after a failed wait; Close may run twice
	m := laneMsg("TE100001", 0)
	d.Submit(m)
	awaitAcks(t, []*testsupport.Message{m})
	closeIdleAfterLanes(t, d, "TE100001")
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		t.Fatal("no precompute")
	}

	d.Close() // returns only after the close of the executor (wg)
	_, closed := rec.snapshot()
	assert.Equal(t, 1, closed)
}
