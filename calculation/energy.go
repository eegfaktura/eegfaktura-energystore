package calculation

import (
	"errors"
	"fmt"
	"strings"

	"at.ourproject/energystore/internal/logging/glog"
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store"
	"at.ourproject/energystore/store/ebow"
	"at.ourproject/energystore/utils"
)

//const StorageException = errors.New()

// EnergyReportV2 generate cumulated energy values over a time period.
// year - select year
// segment - period segment
// peroidCode - can have those values:
//   - Y:        cumulate one year
//   - YQ1-YQ4:  cumulate quarter years
//   - YH1-YH2:  cumulate half years
//   - YM1-YM12: cumulate months
func EnergyReportV2(tenant, ecid string, participants []model.ParticipantReport, year, segment int, periodCode string) (*model.ReportResponse, error) {

	db, err := ebow.OpenStorage(tenant, ecid)
	if err != nil {
		return nil, err
	}
	defer func() { db.Close() }()

	response := &model.ReportResponse{Id: fmt.Sprintf("%s/%.4d/%.2d", strings.ToUpper(periodCode), year, segment),
		ParticipantReports: participants}

	code := []byte(strings.ToUpper(periodCode))
	if len(code) < 2 {
		code = append(code, 'X')
	}

	switch code[1] {
	case 'M':
		err = CalculateMonthlyPeriodV2(db, response, AllocDynamicV2, year, segment)
		if err != nil && !errors.Is(err, ebow.ErrNotFound) {
			return nil, err
		}
		break
	case 'H':
		err = CalculateBiAnnualPeriodV2(db, response, AllocDynamicV2, year, segment)
		if err != nil && !errors.Is(err, ebow.ErrNotFound) {
			return nil, err
		}
		break
	case 'Q':
		err = CalculateQuarterlyPeriodV2(db, response, AllocDynamicV2, year, segment)
		if err != nil && !errors.Is(err, ebow.ErrNotFound) {
			return nil, err
		}
		break
	default:
		err = CalculateAnnualPeriodV2(db, response, AllocDynamicV2, year)
		if err != nil && !errors.Is(err, ebow.ErrNotFound) {
			return nil, err
		}
	}

	// "meta" is a list, never null (also without any CONSUMPTION/GENERATION entry).
	response.Meta = []*model.CounterPointMeta{}
	var meta *model.RawSourceMeta
	if meta, err = db.GetMeta(fmt.Sprintf("cpmeta/%d", 0)); err != nil {
		// No meta record: no energy data was ever imported for the community. That is an empty
		// report, not an error (web#191 mapped the 500 "Record doesn't exist" to one).
		if errors.Is(err, ebow.ErrNotFound) {
			return response, nil
		}
		return nil, err
	} else {
		for _, m := range meta.CounterPoints {
			glog.V(6).Infof("Meta: %s %s\n", m.ID, m.Dir)
			if m.Dir == "CONSUMPTION" || m.Dir == "GENERATION" {
				response.Meta = append(response.Meta, m)
			} else {
				glog.V(6).Infof("Omitted Meta: %s %s\n", m.ID, m.Dir)
			}
		}
	}
	return response, nil
}

func EnergySummary(tenant, ecid string, year, segment int, periodCode string) (interface{}, error) {
	c, _ := store.NewEnergySummary()

	start, end, err := utils.PeriodToStartEndTime(year, segment, periodCode)
	if err != nil {
		return nil, err
	}

	if hc, ok := fromHours(c, start, end); ok {
		err = queryHours(tenant, ecid, hc, start, end)
	} else {
		err = (&store.Engine{Consumer: c}).Query(tenant, ecid, start, end)
	}
	if err != nil && !errors.Is(err, ebow.ErrNoRows) {
		return nil, err
	}
	return (c.(*store.EnergySummary)).GetResult(), nil
}
