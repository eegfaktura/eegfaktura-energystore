package store

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"at.ourproject/energystore/model"
	"at.ourproject/energystore/utils"
)

type Aggregate struct {
	ParentFunction
	Cache
	//cacheTsFn   time.Duration
	//cache     model.RawSourceLine
	//cacheTime time.Time
}

func NewAggregateFunction(args []string, cps []TargetMP) (IQueryFunction, error) {

	if len(args) != 1 {
		return nil, errors.New("only 1 argument for function 'Aggregate' allowed")
	}

	cacheTs, err := parseArgument(args[0])
	if err != nil {
		return nil, err
	}

	return &Aggregate{
		ParentFunction: ParentFunction{cps: cps},
		Cache:          Cache{cacheTsFn: cacheTs}}, nil
}

func parseArgument(arg string) (AddCacheTimeFunc, error) {
	arg = strings.TrimSpace(arg)
	d := arg[len(arg)-1]
	switch d {
	case 'h':
		duration, err := time.ParseDuration(arg)
		if err != nil {
			return nil, err
		}
		if duration < 15*time.Minute { // below a row's quarter hour CacheLine would step many times per row
			return nil, fmt.Errorf("aggregation step %q is below 15 minutes", arg)
		}
		return AddDuration(duration), nil
	case 'd':
		v, err := strconv.ParseInt(arg[:len(arg)-1], 10, 16)
		if err != nil {
			return nil, err
		}
		return AddDate(0, 0, int(v)), nil
	case 'w':
		v, err := strconv.ParseInt(arg[:len(arg)-1], 10, 16)
		if err != nil {
			return nil, err
		}
		return AddDate(0, 0, int(v)*7), nil
	case 'm':
		v, err := strconv.ParseInt(arg[:len(arg)-1], 10, 16)
		if err != nil {
			return nil, err
		}
		return AddDate(0, int(v), 0), nil
	default:
		return nil, fmt.Errorf("detect wrong duration. Got '%s'. Expected (h..Hour, d..Day)", string(d))
	}
}

func (agg *Aggregate) HandleInit(ctx *EngineContext) error {
	agg.Result = make(map[string]*RawDataResult)
	agg.cacheTime = CacheTime{ctx.start}
	agg.cache = model.RawSourceLine{
		Consumers:    make([]float64, ctx.countCons*3),
		Producers:    make([]float64, ctx.countProd*2),
		QoVConsumers: make([]int, ctx.countCons*3),
		QoVProducers: make([]int, ctx.countProd*2)}
	return nil
}

func (agg *Aggregate) HandleLine(ctx *EngineContext, line *model.RawSourceLine) error {

	ts, err := utils.ConvertRowIdToTime("CP", line.Id)
	if err != nil {
		return err
	}

	return agg.CacheLine(ctx, ts, line, agg.addToResult)
}

func (agg *Aggregate) HandleFinish(ctx *EngineContext) error {
	return agg.addToResult(ctx, agg.cacheTime.Time, &agg.cache)
}

// mergeQoV is the fold of every aggregate: the quality of a sum is the worst quality of the values that went
// into it (L1 < L2 < L3), after the ebUtilities "Regelung für das Qualitätsmanagement der Smart-Meter-Kommunikation
// und Methodiken zur Ersatzwertbildung" (valid from 07.10.2024): "Der schlechteste Status eines einzelnen
// Zählpunktes im Aggregat ergibt den Status des Aggregates." 0 means no value: current starts at 0, a next of 0
// (no value, other method) or outside 1..3 does not count, and a sum without any value stays 0.
// Not implemented: "Fehlen Messwerte zu einem der teilnehmenden Zählpunkte ... L3-Wert". cpmeta's period is the
// span of the data that arrived (updateMetaCP), so it cannot tell a missing value of a participating metering
// point from a point that does not participate (tracking energystore #30, ES-15).
func mergeQoV(current, next int) int {
	if next < 1 || next > 3 {
		return current
	}
	return max(current, next)
}

// mergeQoVs folds every value of qov into current, so a short array counts what it has and does not reset.
func mergeQoVs(current int, qov []int) int {
	for _, q := range qov {
		current = mergeQoV(current, q)
	}
	return current
}
