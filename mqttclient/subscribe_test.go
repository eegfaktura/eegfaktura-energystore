package mqttclient

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"at.ourproject/energystore/internal/testsupport/logcapture"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/stretchr/testify/assert"
)

// subToken stands for paho's SubscribeToken: an error, or the SUBACK return code per topic (0x80 = refused).
type subToken struct {
	mqtt.Token
	err    error
	result map[string]byte
}

func (s subToken) Wait() bool              { return true }
func (s subToken) Error() error            { return s.err }
func (s subToken) Result() map[string]byte { return s.result }

// failingClient fails the first `failures` subscriptions; with refuse the broker answers 0x80 instead of an error.
type failingClient struct {
	mqtt.Client
	failures int32
	refuse   bool
	calls    atomic.Int32
}

func (c *failingClient) Subscribe(topic string, _ byte, _ mqtt.MessageHandler) mqtt.Token {
	if c.calls.Add(1) <= c.failures {
		if c.refuse {
			return subToken{result: map[string]byte{topic: 0x80}}
		}
		return subToken{err: errors.New("broker unreachable")}
	}
	return subToken{result: map[string]byte{topic: 1}}
}

func immediately(pauses *[]time.Duration) func(time.Duration) <-chan time.Time {
	return func(d time.Duration) <-chan time.Time {
		*pauses = append(*pauses, d)
		c := make(chan time.Time, 1)
		c <- time.Time{}
		return c
	}
}

// Tracking energystore 261205-mm5: a failed subscription is retried with a growing pause until it succeeded.
func TestSubscribeRetriesUntilSuccess(t *testing.T) {
	client := &failingClient{failures: 3}
	m := &MQTTStreamer{client: client}
	var pauses []time.Duration

	m.subscribeUntilDone(context.Background(), "eda/#", nil, immediately(&pauses))

	assert.Equal(t, int32(4), client.calls.Load())
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}, pauses)
}

// paho reports a refused SUBSCRIBE (SUBACK 0x80) only in the token's result, not as an error.
func TestSubscribeRetriesRefusedSubscription(t *testing.T) {
	client := &failingClient{failures: 2, refuse: true}
	m := &MQTTStreamer{client: client}
	var pauses []time.Duration

	m.subscribeUntilDone(context.Background(), "eda/#", nil, immediately(&pauses))

	assert.Equal(t, int32(3), client.calls.Load())
	assert.Len(t, pauses, 2)
}

func TestSubscribePauseIsBounded(t *testing.T) {
	client := &failingClient{failures: 10}
	m := &MQTTStreamer{client: client}
	var pauses []time.Duration

	m.subscribeUntilDone(context.Background(), "eda/#", nil, immediately(&pauses))

	assert.Equal(t, subscribeRetryMax, pauses[len(pauses)-1])
	assert.Equal(t, int32(11), client.calls.Load())
}

func TestSubscribeStopsWithContext(t *testing.T) {
	client := &failingClient{failures: 1 << 30}
	m := &MQTTStreamer{client: client}
	ctx, cancel := context.WithCancel(context.Background())

	m.subscribeUntilDone(ctx, "eda/#", nil, func(time.Duration) <-chan time.Time {
		cancel()
		return make(chan time.Time) // never fires
	})

	assert.Equal(t, int32(1), client.calls.Load())
}

// A loop replaced by resubscribe while its subscribe was in flight neither logs nor retries: its failure says
// nothing about the new subscription.
func TestReplacedLoopDoesNotLog(t *testing.T) {
	out := logcapture.Capture(t)
	ctx, cancel := context.WithCancel(context.Background())
	client := &cancellingClient{cancel: cancel}
	m := &MQTTStreamer{client: client}
	var pauses []time.Duration

	m.subscribeUntilDone(ctx, "eda/#", nil, immediately(&pauses))

	assert.Equal(t, int32(1), client.calls.Load())
	assert.Empty(t, pauses)
	assert.NotContains(t, out.String(), "import subscription inactive")
}

// cancellingClient fails every subscription and cancels the loop's context during the call (resubscribe meanwhile).
type cancellingClient struct {
	mqtt.Client
	cancel context.CancelFunc
	calls  atomic.Int32
}

func (c *cancellingClient) Subscribe(string, byte, mqtt.MessageHandler) mqtt.Token {
	c.calls.Add(1)
	c.cancel()
	return subToken{err: errors.New("not currently connected")}
}

// While the subscription is inactive the service logs an ERROR with a stable message (readiness stays up).
func TestSubscribeInactiveIsLoggedAsError(t *testing.T) {
	out := logcapture.Capture(t)
	m := &MQTTStreamer{client: &failingClient{failures: 1}}
	var pauses []time.Duration

	m.subscribeUntilDone(context.Background(), "eda/#", nil, immediately(&pauses))

	line := out.String()
	assert.Contains(t, line, "import subscription inactive")
	assert.Contains(t, line, `"event.action":"mqtt.subscribe.inactive"`)
	assert.Contains(t, line, "broker unreachable")
}

// A broker restart without our persistent session leaves no subscription: the next connect subscribes again.
func TestResubscribeAfterReconnect(t *testing.T) {
	client := &failingClient{}
	m := &MQTTStreamer{client: client}
	opts := clientOptions()
	m.hookConnection(opts)

	m.SubscribeTopic(t.Context(), "eda/#", nil)
	assert.Eventually(t, func() bool { return client.calls.Load() == 1 }, time.Second, time.Millisecond)

	opts.OnConnectionLost(nil, errors.New("broker restarted"))
	opts.OnConnect(nil)
	assert.Eventually(t, func() bool { return client.calls.Load() == 2 }, time.Second, time.Millisecond)
}

// A connect before SubscribeTopic has nothing to restore.
func TestConnectWithoutSubscriptionDoesNothing(t *testing.T) {
	client := &failingClient{}
	m := &MQTTStreamer{client: client}
	opts := clientOptions()
	m.hookConnection(opts)

	opts.OnConnect(nil)

	assert.Equal(t, int32(0), client.calls.Load())
}
