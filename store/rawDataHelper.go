package store

import (
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store/ebow"
	"at.ourproject/energystore/store/function"
	"fmt"
)

func CalcMetaInfo(db *ebow.BowStorage) (*model.CounterPointMetaInfo, map[string]*model.CounterPointMeta, error) {
	meta, err := function.GetMetaMap(db)
	if err != nil {
		return nil, nil, err
	}
	return metaInfoOf(meta), meta, nil
}

// metaInfoOf counts the consumers and producers of meta and finds their highest SourceIdx.
func metaInfoOf(meta map[string]*model.CounterPointMeta) *model.CounterPointMetaInfo {
	info := &model.CounterPointMetaInfo{
		ConsumerCount: 0, ProducerCount: 0,
		MaxConsumerIdx: -1, MaxProducerIdx: -1,
	}

	for _, v := range meta {
		switch v.Dir {
		case model.CONSUMER_DIRECTION:
			info.ConsumerCount += 1
			info.MaxConsumerIdx = max(v.SourceIdx, info.MaxConsumerIdx)
		case model.PRODUCER_DIRECTION:
			info.ProducerCount += 1
			info.MaxProducerIdx = max(v.SourceIdx, info.MaxProducerIdx)
		}
	}
	return info
}

func PrepareMetaInfoMap(db *ebow.BowStorage, meterpoint string, direction model.MeterDirection) (map[string]*model.CounterPointMeta, *model.CounterPointMetaInfo, error) {
	modified := false
	info, meta, err := CalcMetaInfo(db)
	if err != nil {
		return nil, nil, err
	}

	modified = registerMeteringPoint(meta, info, meterpoint, direction)
	if modified {
		if err := db.SetMeta(rawMetaOf(meta)); err != nil {
			return nil, nil, err
		}
	}
	return meta, info, nil
}

// registerMeteringPoint adds an unknown metering point to meta with the next SourceIdx of its direction
// and updates info. It reports whether meta changed.
func registerMeteringPoint(meta map[string]*model.CounterPointMeta, info *model.CounterPointMetaInfo, meterpoint string, direction model.MeterDirection) bool {
	if _, ok := meta[meterpoint]; ok {
		return false
	}
	if m := NewMeterMeta(info, len(meta), meterpoint, direction); m != nil {
		meta[meterpoint] = m
	}
	return true
}

// NewMeterMeta builds the meta of a new metering point: the id is number as three digits, the SourceIdx the next
// one of its direction, which info counts in. For another direction it returns nil and leaves info alone.
func NewMeterMeta(info *model.CounterPointMetaInfo, number int, meterpoint string, direction model.MeterDirection) *model.CounterPointMeta {
	m := &model.CounterPointMeta{ID: fmt.Sprintf("%.3d", number), Name: meterpoint, Dir: direction}
	switch direction {
	case model.CONSUMER_DIRECTION:
		info.ConsumerCount += 1
		info.MaxConsumerIdx += 1
		m.SourceIdx = info.MaxConsumerIdx
	case model.PRODUCER_DIRECTION:
		info.ProducerCount += 1
		info.MaxProducerIdx += 1
		m.SourceIdx = info.MaxProducerIdx
	default:
		return nil
	}
	return m
}

// rawMetaOf builds the record cpmeta/0 from the metering points of meta.
func rawMetaOf(meta map[string]*model.CounterPointMeta) *model.RawSourceMeta {
	rawMeta := &model.RawSourceMeta{Id: model.MetaRecordId, CounterPoints: []*model.CounterPointMeta{}, NumberOfMetering: -1}
	for _, v := range meta {
		rawMeta.CounterPoints = append(rawMeta.CounterPoints, v)
	}
	return rawMeta
}

func GetMetaInfo(db ebow.IBowStorage) (map[string]*model.CounterPointMeta, *model.CounterPointMetaInfo, error) {
	meta, err := function.GetMetaMap(db)
	if err != nil {
		return nil, nil, err
	}

	return meta, metaInfoOf(meta), nil
}
