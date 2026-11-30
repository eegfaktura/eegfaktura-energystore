package calculation

// Synthetic store for the day-sum prototype: one year 2025 of quarter-hour rows as the MQTT import writes
// them (local wall-clock ids, autumn double hour summed into the same row, spring hour missing), meta
// cpmeta/0 as PrepareMetaInfoMap builds it, written through SetMeta and SetLines of ebow. No real data.

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"time"

	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store/ebow"
	"at.ourproject/energystore/utils"
)

const (
	protoTenant = "TE999001"
	protoEcId   = "AT00999900000TC999001000000000001"
	protoYear   = 2025
)

// Special cases of the concept, all in 2025.
var (
	protoEmptyDays   = []string{"CP/2025/06/01/", "CP/2025/06/15/"} // days without any row (month start, mid-month)
	protoUntilIdx    = 7                                            // consumer that leaves the community
	protoUntilDay    = time.Date(2025, 8, 20, 0, 0, 0, 0, time.Local)
	protoJoinIdx     = 9 // consumer that joins in April
	protoJoinDay     = time.Date(2025, 4, 10, 0, 0, 0, 0, time.Local)
	protoMissingRows = 60 // single quarter hours missing across the year
)

func consumerName(i int) string { return fmt.Sprintf("SYNTHCONS%05d", i) }
func producerName(i int) string { return fmt.Sprintf("SYNTHPROD%05d", i) }

// inactive: the consumer has no data on that day (left after the until day, or not joined yet).
func inactive(i int, day time.Time) bool {
	return (i == protoUntilIdx && day.After(protoUntilDay)) || (i == protoJoinIdx && day.Before(protoJoinDay))
}

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

// buildProtoStore writes the synthetic year. It returns the number of rows written.
func buildProtoStore(nCons, nProd int) (int, error) {
	db, err := ebow.OpenStorage(protoTenant, protoEcId)
	if err != nil {
		return 0, err
	}
	defer db.Close()

	meta := &model.RawSourceMeta{Id: "cpmeta/0", NumberOfMetering: -1}
	for i := 0; i < nCons+nProd; i++ {
		m := &model.CounterPointMeta{ID: fmt.Sprintf("%.3d", i), PeriodStart: "01.01.2025 00:00:00", PeriodEnd: "31.12.2025 23:45:00"}
		if i < nCons {
			m.Name, m.SourceIdx, m.Dir = consumerName(i), i, model.CONSUMER_DIRECTION
		} else {
			m.Name, m.SourceIdx, m.Dir = producerName(i-nCons), i-nCons, model.PRODUCER_DIRECTION
		}
		switch m.Name {
		case consumerName(protoUntilIdx):
			m.PeriodEnd = utils.DateToString(protoUntilDay.Add(23*time.Hour + 45*time.Minute))
		case consumerName(protoJoinIdx):
			m.PeriodStart = utils.DateToString(protoJoinDay)
		}
		meta.CounterPoints = append(meta.CounterPoints, m)
	}
	if err := db.SetMeta(meta); err != nil {
		return 0, err
	}

	rnd := rand.New(rand.NewSource(2025))
	base := make([]float64, nCons) // kWh per quarter hour
	for i := range base {
		base[i] = 0.02 + rnd.Float64()*0.13
	}
	capacity := make([]float64, nProd) // kWh per quarter hour at full sun
	for i := range capacity {
		capacity[i] = 0.5 + rnd.ExpFloat64()*3
	}
	missing := map[string]bool{}
	for len(missing) < protoMissingRows {
		t := time.Date(protoYear, 1, 1, 0, 0, 0, 0, time.Local).Add(time.Duration(rnd.Intn(365*96)) * 15 * time.Minute)
		missing[fmt.Sprintf("CP/%.4d/%.2d/%.2d/%.2d/%.2d/00", t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute())] = true
	}
	missing[fmt.Sprintf("CP/%.4d/%.2d/%.2d/00/00/00", protoUntilDay.Year(), protoUntilDay.Month(), protoUntilDay.Day())] = true

	rows := 0
	start := time.Date(protoYear, 1, 1, 0, 0, 0, 0, time.Local)
	for day := start; day.Year() == protoYear; day = day.AddDate(0, 0, 1) {
		cloud := 0.2 + 0.8*rnd.Float64()
		season := 0.55 + 0.45*math.Cos(2*math.Pi*float64(day.YearDay()-172)/365) // 1 in June, 0.1 in December
		byId := map[string]*model.RawSourceLine{}
		var ordered []*model.RawSourceLine
		for t := day; t.Before(day.AddDate(0, 0, 1)); t = t.Add(15 * time.Minute) { // absolute time: 92/96/100 quarter hours
			id := fmt.Sprintf("CP/%.4d/%.2d/%.2d/%.2d/%.2d/00", t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute())
			if missing[id] {
				continue
			}
			skip := false
			for _, e := range protoEmptyDays {
				skip = skip || id[:len(e)] == e
			}
			if skip {
				continue
			}
			line, seen := byId[id]
			if !seen {
				line = &model.RawSourceLine{Id: id, Consumers: make([]float64, 3*nCons), Producers: make([]float64, 2*nProd),
					QoVConsumers: make([]int, 3*nCons), QoVProducers: make([]int, max(nCons, 2*nProd))}
				byId[id] = line
				ordered = append(ordered, line)
			}
			h := float64(t.Hour()) + float64(t.Minute())/60
			load := 0.6 + 0.5*math.Exp(-math.Pow(h-7.5, 2)/2) + 0.8*math.Exp(-math.Pow(h-19, 2)/3)
			sun := math.Max(0, math.Sin(math.Pi*(h-5)/15)) * season * cloud
			cons := make([]float64, nCons)
			var sumC, sumP float64
			for i := range cons {
				if inactive(i, day) {
					continue
				}
				cons[i] = round6(base[i] * load * (0.5 + rnd.Float64()))
				sumC += cons[i]
			}
			prod := make([]float64, nProd)
			for i := range prod {
				prod[i] = round6(capacity[i] * sun * (0.9 + 0.2*rnd.Float64()))
				sumP += prod[i]
			}
			ratio := 0.0
			if sumC > 0 {
				ratio = math.Min(1, sumP/sumC)
			}
			for i, c := range cons {
				if inactive(i, day) {
					continue
				}
				share := round6(c * ratio)
				line.Consumers[3*i] += c // the autumn double hour is summed like importEnergyValuesV2 does
				line.Consumers[3*i+1] += share
				line.Consumers[3*i+2] += share
				line.QoVConsumers[3*i], line.QoVConsumers[3*i+1], line.QoVConsumers[3*i+2] = 1, 1, 1
			}
			back := 1.0
			if sumP > 0 {
				back = math.Min(1, sumC/sumP)
			}
			for i, p := range prod {
				line.Producers[2*i] += p
				line.Producers[2*i+1] += round6(p * back)
				line.QoVProducers[2*i], line.QoVProducers[2*i+1] = 1, 1
			}
		}
		if len(ordered) == 0 {
			continue
		}
		unlock := db.LockWrites()
		err := db.SetLines(ordered)
		unlock()
		if err != nil {
			return rows, err
		}
		rows += len(ordered)
	}
	return rows, nil
}

// dirSize sums the files of a Badger directory by kind.
func dirSize(dir string) (sst, vlog, other int64) {
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		switch filepath.Ext(p) {
		case ".sst":
			sst += info.Size()
		case ".vlog":
			vlog += info.Size()
		default:
			other += info.Size()
		}
		return nil
	})
	return
}
