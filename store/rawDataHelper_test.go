package store

import (
	"testing"

	"at.ourproject/energystore/model"
	"github.com/stretchr/testify/assert"
)

func TestNewMeterMeta(t *testing.T) {
	info := &model.CounterPointMetaInfo{ConsumerCount: 2, ProducerCount: 1, MaxConsumerIdx: 1, MaxProducerIdx: 0}

	c := NewMeterMeta(info, 3, "AT001", model.CONSUMER_DIRECTION)
	assert.Equal(t, &model.CounterPointMeta{ID: "003", Name: "AT001", Dir: model.CONSUMER_DIRECTION, SourceIdx: 2}, c)
	p := NewMeterMeta(info, 12, "AT002", model.PRODUCER_DIRECTION)
	assert.Equal(t, &model.CounterPointMeta{ID: "012", Name: "AT002", Dir: model.PRODUCER_DIRECTION, SourceIdx: 1}, p)
	assert.Equal(t, model.CounterPointMetaInfo{ConsumerCount: 3, ProducerCount: 2, MaxConsumerIdx: 2, MaxProducerIdx: 1}, *info)

	before := *info
	assert.Nil(t, NewMeterMeta(info, 4, "AT003", model.MeterDirection("")))
	assert.Equal(t, before, *info, "an unknown direction counts nothing")
}
