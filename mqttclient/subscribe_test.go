package mqttclient

import (
	"context"
	"errors"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/stretchr/testify/assert"
)

type subToken struct {
	mqtt.Token
	err error
}

func (s subToken) Wait() bool   { return true }
func (s subToken) Error() error { return s.err }

// failingClient fails the first `failures` subscriptions.
type failingClient struct {
	mqtt.Client
	failures int
	calls    int
}

func (c *failingClient) Subscribe(string, byte, mqtt.MessageHandler) mqtt.Token {
	c.calls++
	if c.calls <= c.failures {
		return subToken{err: errors.New("broker refused")}
	}
	return subToken{}
}

// Tracking energystore 261205-mm5: a failed subscription is retried with a growing pause, and Subscribed
// is false until it succeeded.
func TestSubscribeRetriesUntilSuccess(t *testing.T) {
	client := &failingClient{failures: 3}
	m := &MQTTStreamer{client: client}
	var pauses []time.Duration
	after := func(d time.Duration) <-chan time.Time {
		pauses = append(pauses, d)
		assert.False(t, m.Subscribed(), "not ready while the subscription fails")
		c := make(chan time.Time, 1)
		c <- time.Time{}
		return c
	}

	m.subscribeUntilDone(context.Background(), "eda/#", nil, after)

	assert.Equal(t, 4, client.calls)
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}, pauses)
	assert.True(t, m.Subscribed())
}

func TestSubscribePauseIsBounded(t *testing.T) {
	client := &failingClient{failures: 10}
	m := &MQTTStreamer{client: client}
	var last time.Duration
	after := func(d time.Duration) <-chan time.Time {
		last = d
		c := make(chan time.Time, 1)
		c <- time.Time{}
		return c
	}

	m.subscribeUntilDone(context.Background(), "eda/#", nil, after)

	assert.Equal(t, subscribeRetryMax, last)
	assert.True(t, m.Subscribed())
}

func TestSubscribeStopsWithContext(t *testing.T) {
	m := &MQTTStreamer{client: &failingClient{failures: 1 << 30}}
	ctx, cancel := context.WithCancel(context.Background())
	after := func(time.Duration) <-chan time.Time {
		cancel()
		return make(chan time.Time) // never fires
	}

	m.subscribeUntilDone(ctx, "eda/#", nil, after)

	assert.False(t, m.Subscribed())
}
