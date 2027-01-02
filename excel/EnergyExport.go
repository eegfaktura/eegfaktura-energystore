package excel

import (
	"bytes"
	"context"
	"errors"
	"time"

	"at.ourproject/energystore/internal/logging/glog"
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store"
	"at.ourproject/energystore/store/ebow"
	"at.ourproject/energystore/utils"
	"github.com/xuri/excelize/v2"
)

type ExportCPs struct {
	Start       int64            `json:"start"`
	End         int64            `json:"end"`
	CommunityId string           `json:"communityId"`
	Cps         []InvestigatorCP `json:"cps"`
}

type InvestigatorCP struct {
	MeteringPoint string `json:"meteringPoint"`
	Direction     string `json:"direction"`
	Name          string `json:"name"`
}

type ExportParticipantEnergy struct {
	Start       int64           `json:"start"`
	End         int64           `json:"end"`
	CommunityId string          `json:"communityId"`
	Cps         []ParticipantCp `json:"cps"`
	// SummaryOnly leaves out the sheet "Energiedaten" (platform#303); missing means the full workbook as before.
	SummaryOnly bool `json:"summaryOnly"`
}

type ParticipantCp struct {
	MeteringPoint string                  `json:"meteringPoint"`
	Direction     model.MeterDirection    `json:"direction"`
	ActiveSince   int64                   `json:"activeSince"`
	InactiveSince int64                   `json:"inactiveSince"`
	Name          string                  `json:"name"`
	Report        model.EnergyDescription `json:"report"`
	QoV           bool                    `json:"qov"`
	QoVSum        [3]bool                 `json:"qoVSum,omitempty"`
	// Je Qualitaetsstufe (0=L0, 1=L2, 2=L3): Anzahl betroffener Viertelstunden
	// und die Tage, an denen sie auftraten (chronologisch, ohne Dubletten).
	QoVCount [3]int      `json:"qoVCount,omitempty"`
	QoVDays  [3][]string `json:"qoVDays,omitempty"`
	// Gaps: days inside the active period without supply, treated like inactive (platform#310); optional.
	Gaps []model.DateGap `json:"gaps,omitempty"`
	// gapDays are Gaps as day numbers, computed once in createRunnerContext.
	gapDays utils.GapDays
	// GapValueDays: days (dd.mm.yyyy, chronological, no duplicates) inside a gap on which the metering point
	// has a value; filled by the summary sheet while it counts them (platform#310).
	GapValueDays []string `json:"-"`
}

type SummaryMeterResult struct {
	MeteringPoint string
	Name          string
	BeginDate     string
	EndDate       string
	ActivePeriod  string
	DataOk        bool
	DataL0        bool
	DataL2        bool
	DataL3        bool
	CountL0       int
	CountL2       int
	CountL3       int
	Days          [3][]string
	GapValueDays  []string
	Total         float64
	Coverage      float64
	Share         float64
}

type SummaryResult struct {
	Consumer []SummaryMeterResult
	Producer []SummaryMeterResult
}

func returnFloatValue(array []float64, idx int) float64 {
	if idx < len(array) {
		return array[idx]
	}
	return 0
}

type periodRange struct {
	start time.Time
	end   time.Time
}

type Sheet interface {
	initSheet(ctx *RunnerContext) error
	handleLine(ctx *RunnerContext, line *model.RawSourceLine) error
	closeSheet(ctx *RunnerContext) error
}

type RunnerContext struct {
	start       time.Time
	end         time.Time
	communityId string
	cps         []*ParticipantCp
	producers   []*ParticipantCp
	consumers   []*ParticipantCp
	orderedCps  []*ParticipantCp
	metaMap     map[string]*model.CounterPointMeta
	//meta            []*model.CounterPointMeta
	info            *model.CounterPointMetaInfo
	countCons       int
	countProd       int
	periodsConsumer map[int]periodRange
	periodsProducer map[int]periodRange
	checkBegin      func(lineDate, mDate time.Time) bool
}

func createRunnerContext(db ebow.IBowStorage, start, end time.Time, cps *ExportParticipantEnergy) (*RunnerContext, error) {
	metaMap, info, err := store.GetMetaInfo(db)
	if err != nil {
		return nil, err
	}

	metaRangeConsumer := map[int]periodRange{}
	metaRangeProducer := map[int]periodRange{}
	for _, v := range metaMap {
		ts, _ := utils.ParseTime(v.PeriodStart, 0)
		te, _ := utils.ParseTime(v.PeriodEnd, 0)
		if v.Dir == model.CONSUMER_DIRECTION {
			metaRangeConsumer[v.SourceIdx] = periodRange{start: ts, end: te}
		} else {
			metaRangeProducer[v.SourceIdx] = periodRange{start: ts, end: te}
		}
	}

	var _cps []*ParticipantCp
	var producers []*ParticipantCp
	var consumers []*ParticipantCp
	for i, _ := range cps.Cps {
		cps.Cps[i].gapDays = utils.NewGapDays(cps.Cps[i].Gaps)
		_cps = append(_cps, &cps.Cps[i])
		// A metering point without stored data has no meta entry: no columns for it (the energy
		// sheet dereferenced the missing meta and panicked); the summary sheet skips it as well.
		if _, ok := metaMap[cps.Cps[i].MeteringPoint]; !ok {
			continue
		}
		cps.Cps[i].QoV = true
		if cps.Cps[i].Direction == model.PRODUCER_DIRECTION {
			producers = append(producers, &cps.Cps[i])
		} else {
			consumers = append(consumers, &cps.Cps[i])
		}
	}

	return &RunnerContext{
		start:       start,
		end:         end,
		cps:         _cps,
		orderedCps:  append(consumers, producers...),
		communityId: cps.CommunityId,
		consumers:   consumers,
		producers:   producers,
		metaMap:     metaMap,
		//meta:            meta,
		info:            info,
		countProd:       len(producers),
		countCons:       len(consumers),
		periodsConsumer: metaRangeConsumer,
		periodsProducer: metaRangeProducer,
		checkBegin: func(lineDate, mDate time.Time) bool {
			if lineDate.Before(mDate) {
				return true
			}
			return false
		},
	}, nil
}

func (c *RunnerContext) getPeriodRange(m *model.CounterPointMeta) periodRange {
	if m.Dir == model.CONSUMER_DIRECTION {
		return c.periodsConsumer[m.SourceIdx]
	}
	return c.periodsProducer[m.SourceIdx]
}

type EnergyRunner struct {
	sheets []Sheet
}

func NewEnergyRunner(sheets []Sheet) *EnergyRunner {
	return &EnergyRunner{sheets: sheets}
}

func (er *EnergyRunner) initSheets(ctx *RunnerContext) error {
	for _, s := range er.sheets {
		if err := s.initSheet(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (er *EnergyRunner) handleLine(ctx *RunnerContext, line *model.RawSourceLine) error {
	for _, s := range er.sheets {
		if err := s.handleLine(ctx, line); err != nil {
			return err
		}
	}
	return nil
}

func (er *EnergyRunner) closeSheets(ctx *RunnerContext) error {
	for _, s := range er.sheets {
		if err := s.closeSheet(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (er *EnergyRunner) run(db ebow.IBowStorage, f *excelize.File, start, end time.Time, cps *ExportParticipantEnergy) (*bytes.Buffer, error) {
	rCxt, err := createRunnerContext(db, start, end, cps)
	if err != nil {
		return nil, err
	}
	if err = er.initSheets(rCxt); err != nil {
		return nil, err
	}

	iterCP := db.GetLineRange("CP", utils.DayKey(start), utils.DayKey(end))
	defer iterCP.Close()

	var _lineG1 model.RawSourceLine
	g1Ok := iterCP.Next(&_lineG1)

	if !g1Ok {
		if err := iterCP.Err(); err != nil {
			return nil, err
		}
		return nil, model.ErrNoEntries(errors.New("no Rows found"))
	}

	sm := time.Now()
	var pt *time.Time = nil
	for g1Ok {
		_, t, err := utils.ConvertRowIdToTimeString("CP", _lineG1.Id, time.UTC)
		// a row id that is no time is skipped, like the reports (store.Engine.Query) do for rows after the first
		if err != nil {
			g1Ok = iterCP.Next(&_lineG1)
			continue
		}
		if rowOk := utils.CheckTime(pt, t); !rowOk {
			diff := ((t.Unix() - pt.Unix()) / (60 * 15)) - 1
			if diff > 0 {
				for i := int64(0); i < diff; i += 1 {
					nTime := pt.Add(time.Minute * time.Duration(15*(int(i)+1)))
					if !utils.WallTimeExists(nTime) { // the hour skipped when summer time starts is no gap (#22)
						continue
					}
					newId, _ := utils.ConvertUnixTimeToRowId("CP/", nTime)
					fillLine := model.MakeRawSourceLine(newId,
						rCxt.countCons*3, rCxt.countProd*2).Copy(rCxt.countCons * 3)
					if err = er.handleLine(rCxt, &fillLine); err != nil {
						return nil, err
					}
				}
			}
		}
		ct := time.Unix(t.Unix(), 0).UTC()
		pt = &ct

		if err = er.handleLine(rCxt, &_lineG1); err != nil {
			return nil, err
		}
		g1Ok = iterCP.Next(&_lineG1)
	}
	// #31: a row that cannot be read ends the loop like the end of the data; no truncated export.
	if err = iterCP.Err(); err != nil {
		return nil, err
	}

	if err = er.closeSheets(rCxt); err != nil {
		return nil, err
	}

	glog.V(5).Infof("Export Energy Data took %v (%s)", time.Since(sm).Seconds(), cps.CommunityId)

	return f.WriteToBuffer()
}

func ExportEnergyToExcel(ctx context.Context, tenant, ecid string, start, end time.Time, cps *ExportParticipantEnergy) (*bytes.Buffer, error) {
	db, err := ebow.OpenStorageForRead(tenant, ecid)
	if err != nil {
		return nil, err
	}
	defer func() { db.Close() }()

	f := excelize.NewFile().SetZipWriter(newZipWriter)
	defer func() {
		if err := f.Close(); err != nil {
			glog.ErrorContextf(ctx, "err: %v", err) // the tenant is in tenant.id
		}
	}()

	// Das Uebersichtsblatt muss das ERSTE sein: es uebernimmt das Standardblatt "Sheet1"
	// (SummarySheet.initSheet). Steht es nicht vorn, legt es ein eigenes Blatt an und "Sheet1"
	// bliebe in der Datei stehen.
	sheets := []Sheet{&SummarySheet{name: "Summary", excel: f}}
	if !cps.SummaryOnly {
		sheets = append(sheets, &EnergySheet{name: "Energiedaten", excel: f})
	}
	return NewEnergyRunner(sheets).run(db, f, start, end, cps)
}

func addLine(ctx *RunnerContext, line *model.RawSourceLine, stylesQoV []int) []interface{} {
	lineDate, _ := utils.ConvertRowIdToTime("CP", line.Id)
	consumerMatrix, producerMatrix := utils.ConvertLineToMatrix(line)
	// A value in a supply gap has the L3 colour whatever its quality, also the slots without a value (platform#310).
	setGapCell := func(row, col int, matrix *model.Matrix, qov int) excelize.Cell {
		if qov < 1 || qov > 3 {
			return excelize.Cell{Value: "", StyleID: stylesQoV[4]}
		}
		return excelize.Cell{Value: utils.RoundToFixed(matrix.GetElm(row, col), 6), StyleID: stylesQoV[4]}
	}
	setCellValue1 := func(row, col int, matrix *model.Matrix, qov int) excelize.Cell {
		_qov := qov
		if _qov == 1 {
			return excelize.Cell{Value: utils.RoundToFixed(matrix.GetElm(row, col), 6), StyleID: stylesQoV[0]}
		} else if _qov == 2 {
			return excelize.Cell{Value: utils.RoundToFixed(matrix.GetElm(row, col), 6), StyleID: stylesQoV[1]}
		} else if _qov == 3 {
			return excelize.Cell{Value: utils.RoundToFixed(matrix.GetElm(row, col), 6), StyleID: stylesQoV[2]}
		} else {
			// L0: kein Messwert geliefert -- grau markiert, damit es sich von
			// "Zaehlpunkt nicht aktiv" (echt leer) unterscheidet.
			return excelize.Cell{Value: "", StyleID: stylesQoV[3]}
		}
	}

	participantCells := func(p *ParticipantCp, m *model.CounterPointMeta) []interface{} {
		if p.Direction == model.CONSUMER_DIRECTION {
			inactive, gapValue := utils.GapSlot(lineDate, p.gapDays, utils.GapValue(line.Consumers, line.QoVConsumers, m.SourceIdx, 3))
			if inactive || utils.IsLineDateOutOfRange(lineDate, [2]int64{p.ActiveSince, p.InactiveSince}) {
				return []interface{}{
					excelize.Cell{Value: ""},
					excelize.Cell{Value: ""},
					excelize.Cell{Value: ""},
				}
			}
			if gapValue {
				return []interface{}{
					setGapCell(m.SourceIdx, 0, consumerMatrix, utils.GetInt(line.QoVConsumers, (m.SourceIdx*3)+0)),
					setGapCell(m.SourceIdx, 1, consumerMatrix, utils.GetInt(line.QoVConsumers, (m.SourceIdx*3)+1)),
					setGapCell(m.SourceIdx, 2, consumerMatrix, utils.GetInt(line.QoVConsumers, (m.SourceIdx*3)+2)),
				}
			}
			return []interface{}{
				setCellValue1(m.SourceIdx, 0, consumerMatrix, utils.GetInt(line.QoVConsumers, (m.SourceIdx*3)+0)),
				setCellValue1(m.SourceIdx, 1, consumerMatrix, utils.GetInt(line.QoVConsumers, (m.SourceIdx*3)+1)),
				setCellValue1(m.SourceIdx, 2, consumerMatrix, utils.GetInt(line.QoVConsumers, (m.SourceIdx*3)+2)),
			}
		} else {
			inactive, gapValue := utils.GapSlot(lineDate, p.gapDays, utils.GapValue(line.Producers, line.QoVProducers, m.SourceIdx, 2))
			if inactive || utils.IsLineDateOutOfRange(lineDate, [2]int64{p.ActiveSince, p.InactiveSince}) {
				return []interface{}{
					excelize.Cell{Value: ""},
					excelize.Cell{Value: ""},
				}
			}
			if gapValue {
				return []interface{}{
					setGapCell(m.SourceIdx, 0, producerMatrix, utils.GetInt(line.QoVProducers, (m.SourceIdx*2)+0)),
					setGapCell(m.SourceIdx, 1, producerMatrix, utils.GetInt(line.QoVProducers, (m.SourceIdx*2)+1)),
				}
			}
			return []interface{}{
				setCellValue1(m.SourceIdx, 0, producerMatrix, utils.GetInt(line.QoVProducers, (m.SourceIdx*2)+0)),
				setCellValue1(m.SourceIdx, 1, producerMatrix, utils.GetInt(line.QoVProducers, (m.SourceIdx*2)+1)),
			}
		}
	}

	lines := []interface{}{}
	for i := 0; i < len(ctx.orderedCps); i++ {
		p := ctx.orderedCps[i]
		lines = append(lines, participantCells(ctx.orderedCps[i], ctx.metaMap[p.MeteringPoint])...)
	}
	return lines
}

func addHeaderV2(ctx *RunnerContext, cellCon, cellProd int,
	value func(meta *model.CounterPointMeta, p *ParticipantCp, cellOffset int) interface{},
	style func(meta *model.CounterPointMeta, p *ParticipantCp, cellOffset int) int) []interface{} {
	cCnt := 0
	pCnt := 0
	lineData := make([]interface{}, (ctx.countCons*cellCon)+(ctx.countProd*cellProd))
	for _, cp := range ctx.orderedCps {
		m := ctx.metaMap[cp.MeteringPoint]
		if m.Dir == model.CONSUMER_DIRECTION {
			baseIdx := cCnt * cellCon
			cCnt += 1
			for i := 0; i < cellCon; i++ {
				if len(lineData) > (baseIdx + i) {
					lineData[baseIdx+i] = excelize.Cell{Value: value(m, cp, i), StyleID: style(m, cp, i)}
				}
			}
		} else if m.Dir == model.PRODUCER_DIRECTION {
			baseIdx := (ctx.countCons * cellCon) + (pCnt * cellProd)
			pCnt += 1
			for i := 0; i < cellProd; i++ {
				if len(lineData) > (baseIdx + i) {
					lineData[baseIdx+i] = excelize.Cell{Value: value(m, cp, i), StyleID: style(m, cp, i)}
				}
			}
		}
	}
	return lineData
}
