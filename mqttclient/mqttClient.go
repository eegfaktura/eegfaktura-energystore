package mqttclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"at.ourproject/energystore/internal/logging"
	"at.ourproject/energystore/internal/logging/glog"
	"at.ourproject/energystore/model"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/spf13/viper"
)

type TopicType string

func (t TopicType) Tenant() string {
	elems := strings.Split(string(t), "/")
	if len(elems) > 3 {
		return strings.ToUpper(elems[2])
	}
	return ""
}

type MQTTStreamer struct {
	client   mqtt.Client
	outbound chan energyHistory
	mutex    sync.Mutex

	// subscribed is true while the import subscription is active (tracking energystore 261205-mm5).
	subscribed atomic.Bool

	// the subscription to restore after a reconnect (a broker without our persistent session has none);
	// subCancel stops the running subscribe loop, so only one runs at a time
	subMu     sync.Mutex
	subCtx    context.Context
	subTopic  string
	subCB     mqtt.MessageHandler
	subCancel context.CancelFunc
}

const (
	subscribeRetryMin = time.Second
	subscribeRetryMax = time.Minute
)

func NewMqttStreamer() (*MQTTStreamer, error) {
	opts := clientOptions()
	m := &MQTTStreamer{}
	m.hookConnection(opts)
	m.client = mqtt.NewClient(opts)

	return m, nil
}

// hookConnection ties the subscription to the connection: not active after a loss, subscribed again on connect.
func (m *MQTTStreamer) hookConnection(opts *mqtt.ClientOptions) {
	connectionLost, connected := opts.OnConnectionLost, opts.OnConnect
	opts.OnConnectionLost = func(c mqtt.Client, err error) {
		m.subscribed.Store(false)
		connectionLost(c, err)
	}
	opts.OnConnect = func(c mqtt.Client) {
		connected(c)
		m.resubscribe()
	}
}

func clientOptions() *mqtt.ClientOptions {
	opts := mqtt.NewClientOptions()

	brokerHost := viper.GetString("mqtt.host")
	brokerId := viper.GetString("mqtt.id")

	glog.Infof("Use MQTT broker with address %s and Id %s", brokerHost, brokerId)

	opts.AddBroker(brokerHost)
	opts.SetClientID(brokerId)
	opts.SetProtocolVersion(4)
	// Manual ack (#19): the dispatcher (executeBatch) acks a message after it has been processed. With auto-ack, Paho
	// acked as soon as the handler had handed the message to the dispatcher, and a crash before the store
	// lost it. Unacked QoS 1 messages are redelivered by the broker when this persistent session
	// (fixed client id, clean session false) reconnects.
	opts.SetAutoAckDisabled(true)
	opts.SetCleanSession(false)

	opts.SetOrderMatters(false)            // Allow out of order messages (use this option unless in order delivery is essential)
	opts.ConnectTimeout = 30 * time.Second // Minimal delays on connect
	opts.WriteTimeout = 30 * time.Second   // Minimal delays on writes
	opts.KeepAlive = 60                    // Keepalive every 10 seconds so we quickly detect network outages
	opts.PingTimeout = 30 * time.Second    // local broker so response should be quick

	// Automate connection management (will keep trying to connect and will reconnect if network drops)
	opts.ConnectRetry = true
	opts.AutoReconnect = true

	// Log events
	opts.OnConnectionLost = func(_ mqtt.Client, err error) {
		glog.Infof("connection lost: %v", err)
	}
	opts.OnConnect = func(mqtt.Client) {
		glog.Info("connection established")
	}
	opts.OnReconnecting = func(mqtt.Client, *mqtt.ClientOptions) {
		glog.Info("attempting to reconnect")
	}

	return opts
}

func (m *MQTTStreamer) Connect() error {
	client := m.client
	if token := client.Connect(); token.Wait() && token.Error() != nil {
		return token.Error()
	}

	return nil
}

type MqttRoutes struct {
	topic    string
	callback mqtt.MessageHandler
}

func (m *MQTTStreamer) AddRoutes(routes ...MqttRoutes) {
	client := m.client
	for _, r := range routes {
		client.AddRoute(r.topic, r.callback)
	}
}

// Subscribed reports whether the subscription of SubscribeTopic is active.
func (m *MQTTStreamer) Subscribed() bool {
	return m.subscribed.Load()
}

// SubscribeTopic subscribes in the background and retries a failed or refused subscription (doubling pause, at most
// subscribeRetryMax) until it succeeds or ctx ends. After a reconnect it subscribes again (OnConnect).
func (m *MQTTStreamer) SubscribeTopic(ctx context.Context, topic string, callback mqtt.MessageHandler) {
	m.subMu.Lock()
	m.subCtx, m.subTopic, m.subCB = ctx, topic, callback
	m.subMu.Unlock()
	m.resubscribe()
}

// resubscribe starts the subscribe loop for the topic of SubscribeTopic, replacing a running one.
func (m *MQTTStreamer) resubscribe() {
	m.subMu.Lock()
	defer m.subMu.Unlock()
	if m.subCtx == nil {
		return
	}
	if m.subCancel != nil {
		m.subCancel()
	}
	ctx, cancel := context.WithCancel(m.subCtx)
	m.subCancel = cancel
	go m.subscribeUntilDone(ctx, m.subTopic, m.subCB, time.After)
}

// subscribeError is the error of a subscription: the token's, or the broker's refusal (SUBACK 0x80), which paho
// reports only in the result.
func subscribeError(s mqtt.Token, topic string) error {
	s.Wait()
	if err := s.Error(); err != nil {
		return err
	}
	if r, ok := s.(interface{ Result() map[string]byte }); ok && r.Result()[topic] == 0x80 {
		return errors.New("subscription refused by the broker (SUBACK 0x80)")
	}
	return nil
}

func (m *MQTTStreamer) subscribeUntilDone(ctx context.Context, topic string, callback mqtt.MessageHandler, after func(time.Duration) <-chan time.Time) {
	brokerQos := viper.GetInt("mqtt.qos")
	pause := subscribeRetryMin
	for {
		err := subscribeError(m.client.Subscribe(topic, byte(brokerQos), callback), topic)
		if err == nil {
			m.subscribed.Store(true)
			return
		}
		m.subscribed.Store(false)
		logging.Event(ctx, slog.LevelError, "mqtt.subscribe.inactive", "import subscription inactive",
			slog.String("topic", topic), slog.String("retry_in", pause.String()), slog.String("error.message", err.Error()))
		select {
		case <-ctx.Done():
			return
		case <-after(pause):
		}
		pause = min(pause*2, subscribeRetryMax)
	}
}

func (m *MQTTStreamer) SendMessage(tenant string, msg *model.MqttEnergyMessage) {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	historyData := energyHistory{Meter: msg.Meter, EcId: msg.EcId, ConversationId: msg.ConversationId, MessageCode: msg.MessageCode, Energy: make([]energyDate, 0)}
	for _, e := range msg.Energy {
		historyData.Energy = append(historyData.Energy, energyDate{Start: e.Start, End: e.End})
	}

	payload, err := json.Marshal(historyData)
	if err != nil {
		glog.Error("Marshaling Message")
		return
	}
	token := m.client.Publish(fmt.Sprintf("eda/response/%s/protocol/cr_msg_history", tenant), 1, false, payload)
	go func() {
		<-token.Done()
		if token.Error() != nil {
			glog.Errorf("MQTT ERROR PUBLISHING: %v", token.Error())
		}
	}()
	token.Wait()
}

type energyHistory struct {
	Meter          model.EnergyMeter `json:"meter"`
	Energy         []energyDate      `json:"energy"`
	EcId           string            `json:"ecId"`
	ConversationId string            `json:"conversationId"`
	MessageCode    string            `json:"messageCode"`
}

type energyDate struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}
