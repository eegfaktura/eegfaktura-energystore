package excel

import (
	"fmt"
	"math"
	"strings"
	"time"

	"at.ourproject/energystore/model"
	"at.ourproject/energystore/utils"
	"github.com/xuri/excelize/v2"
)

type SummarySheet struct {
	name  string
	excel *excelize.File
	//report           *model.EnergyReport
	qovConsumerSlice []bool
	qovProducerSlice []bool
}

func (ss *SummarySheet) initSheet(ctx *RunnerContext) error {

	ss.qovConsumerSlice = model.CreateInitializedBoolSlice(ctx.info.ConsumerCount, true)
	ss.qovProducerSlice = model.CreateInitializedBoolSlice(ctx.info.ProducerCount, true)

	// Das Standardblatt "Sheet1" uebernehmen statt es am Ende zu loeschen:
	// DeleteSheet ruft SetActiveSheet, das jedes Blatt einliest -- auch die
	// schon geschriebenen Stream-Blaetter unter 16 MB, die excelize dafuer
	// komplett zurueck ins DOM parst und beim Speichern erneut kodiert. Bei
	// kleinen und mittleren Gemeinschaften war das rund die Haelfte der Zeit.
	var err error
	if idx, _ := ss.excel.GetSheetIndex("Sheet1"); idx != -1 {
		err = ss.excel.SetSheetName("Sheet1", ss.name)
	} else {
		_, err = ss.excel.NewSheet(ss.name)
	}
	return err
}

func (ss *SummarySheet) handleLine(ctx *RunnerContext, line *model.RawSourceLine) error {
	lineDate, _ := utils.ConvertRowIdToTime("CP", line.Id)
	consumerMatrix, producerMatrix := utils.ConvertLineToMatrix(line)

	for _, p := range ctx.cps {
		_ = ss.handleParticipantReport(ctx, p, consumerMatrix, producerMatrix, lineDate, line)
	}

	return nil
}

func (ss *SummarySheet) handleParticipantReport(ctx *RunnerContext, participant *ParticipantCp,
	consumerMatrix, producerMatrix *model.Matrix, lineDate time.Time, line *model.RawSourceLine) error {
	QoVConsumers, QoVProducers := line.QoVConsumers, line.QoVProducers

	if utils.IsLineDateOutOfRange(lineDate, [2]int64{participant.ActiveSince, participant.InactiveSince}) {
		return nil
	}

	meta, ok := ctx.metaMap[participant.MeteringPoint]
	// check metering point in metaMap as well
	if !ok {
		return nil
	}

	// A gap without a value counts like outside the active period; a value in a gap is never hidden: it
	// counts like any active quarter hour and its day is noted for the metering point cell (platform#310).
	var hasValue bool
	if participant.Direction == model.CONSUMER_DIRECTION {
		hasValue, _ = utils.SlotQuality(line.Consumers, QoVConsumers, meta.SourceIdx, 3)
	} else {
		hasValue, _ = utils.SlotQuality(line.Producers, QoVProducers, meta.SourceIdx, 2)
	}
	inactive, gapValue := utils.GapSlot(lineDate, participant.Gaps, hasValue)
	if inactive {
		return nil
	}
	if gapValue {
		day := lineDate.Format("02.01.2006")
		if n := len(participant.GapValueDays); n == 0 || participant.GapValueDays[n-1] != day {
			participant.GapValueDays = append(participant.GapValueDays, day)
		}
	}

	var qovs []int
	if participant.Direction == model.CONSUMER_DIRECTION {
		participant.Report.Consumed += consumerMatrix.GetElm(meta.SourceIdx, 0)
		participant.Report.Shared += consumerMatrix.GetElm(meta.SourceIdx, 1)
		participant.Report.Allocated += consumerMatrix.GetElm(meta.SourceIdx, 2)
		if (meta.SourceIdx*3)+2 < len(QoVConsumers) {
			qovs = QoVConsumers[meta.SourceIdx*3 : (meta.SourceIdx*3)+3]
		}
	} else {
		participant.Report.Produced += producerMatrix.GetElm(meta.SourceIdx, 0)
		participant.Report.Distributed += producerMatrix.GetElm(meta.SourceIdx, 1)
		if (meta.SourceIdx*2)+1 < len(QoVProducers) {
			qovs = QoVProducers[meta.SourceIdx*2 : (meta.SourceIdx*2)+2]
		}
	}
	if qovs == nil {
		return nil
	}

	allOk := true
	for _, q := range qovs {
		allOk = allOk && qovOk(q)
	}
	beforeBegin := ctx.checkBegin(lineDate, time.UnixMilli(participant.ActiveSince))
	participant.QoV = participant.QoV && (beforeBegin || allOk)
	if beforeBegin {
		return nil
	}

	// Je Stufe zaehlen, wie viele Viertelstunden betroffen sind, und an welchen
	// Tagen. Eine Viertelstunde zaehlt einmal, auch wenn mehrere Werte desselben
	// Zaehlpunkts betroffen sind.
	for slot, level := range [3]int{0, 2, 3} {
		hit := false
		for _, q := range qovs {
			if q == level {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		participant.QoVSum[slot] = true
		participant.QoVCount[slot] += 1
		// Die Zeilen kommen chronologisch: es genuegt, den zuletzt notierten Tag
		// zu vergleichen, um eine sortierte Liste ohne Dubletten zu bekommen.
		day := lineDate.Format("02.01.2006")
		days := participant.QoVDays[slot]
		if len(days) == 0 || days[len(days)-1] != day {
			participant.QoVDays[slot] = append(days, day)
		}
	}
	return nil
}

func (ss *SummarySheet) closeSheet(ctx *RunnerContext) error {
	counterpoints, err := ss.summaryMeteringPoints(ctx)
	if err != nil {
		return err
	}

	f := ss.excel
	styleId, err := f.NewStyle(&excelize.Style{Font: &excelize.Font{Size: 10.0}})
	styleIdBold, err := f.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Size: 10.0, Bold: true},
		Alignment: &excelize.Alignment{Vertical: "top", WrapText: true},
	})
	styleIdRowSummary, err := f.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Size: 10.0},
		Alignment: &excelize.Alignment{Vertical: "top", WrapText: true},
	})
	styleIdHeader, err := f.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Bold: true},
		Alignment: &excelize.Alignment{Vertical: "top", WrapText: true},
	})

	styleIdQoVGood, err := f.NewStyle(&excelize.Style{
		//Font:      &excelize.Font{Bold: true},
		//Alignment: &excelize.Alignment{Vertical: "top", WrapText: true},
		Font: &excelize.Font{Size: 10.0},
		Fill: excelize.Fill{Type: "pattern", Color: []string{"00a933"}, Pattern: 1},
	})

	styleIdQoVBad, err := f.NewStyle(&excelize.Style{
		//Font:      &excelize.Font{Bold: true},
		//Alignment: &excelize.Alignment{Vertical: "top", WrapText: true},
		Font: &excelize.Font{Size: 10.0},
		Fill: excelize.Fill{Type: "pattern", Color: []string{"ff4000"}, Pattern: 1},
	})

	styleIdQov := map[bool]int{true: styleIdQoVGood, false: styleIdQoVBad}

	// Die Zaehler L0/L2/L3 tragen DIESELBEN Farben wie die Zellen im Blatt
	// "Energiedaten". Damit ist die Uebersicht zugleich die Legende: grau = kein
	// Messwert (L0), gelb = Ersatzwert (L2), rot = fehlerhaft (L3).
	markStyle := func(color string) int {
		id, _ := f.NewStyle(&excelize.Style{
			Font: &excelize.Font{Size: 10.0},
			Fill: excelize.Fill{Type: "pattern", Color: []string{color}, Pattern: 1},
		})
		return id
	}
	markL0, markL2, markL3 := markStyle(qovColorL0), markStyle(qovColorL2), markStyle(qovColorL3)
	markGap := markStyle(gapValueColor)

	sw, err := f.NewStreamWriter(ss.name)
	if err != nil {
		return err
	}

	beginDate := time.Date(ctx.start.Year(), ctx.start.Month(), ctx.start.Day(), 0, 0, 0, 0, time.Local)
	endDate := time.Date(ctx.end.Year(), ctx.end.Month(), ctx.end.Day(), 23, 45, 0, 0, time.Local)

	_ = sw.SetColWidth(1, 1, 37.5)
	_ = sw.SetColWidth(2, 2, float64(33))
	_ = sw.SetColWidth(3, 4, float64(20))
	_ = sw.SetColWidth(5, 5, 20.78)
	_ = sw.SetColWidth(6, 6, float64(10))
	_ = sw.SetColWidth(7, 9, 6)
	_ = sw.SetColWidth(10, 14, float64(20))

	rowOpts := excelize.RowOpts{StyleID: styleIdRowSummary}
	err = sw.SetRow("A2",
		[]interface{}{excelize.Cell{Value: "Gemeinschafts-ID", StyleID: styleIdBold}, excelize.Cell{Value: ctx.communityId}}, rowOpts)
	err = sw.SetRow("A3",
		[]interface{}{excelize.Cell{Value: "Zeitraum von", StyleID: styleIdBold}, excelize.Cell{Value: utils.DateToString(beginDate)}}, rowOpts)
	err = sw.SetRow("A4",
		[]interface{}{excelize.Cell{Value: "Zeitraum bis", StyleID: styleIdBold}, excelize.Cell{Value: utils.DateToString(endDate)}}, rowOpts)
	err = sw.SetRow("A5",
		[]interface{}{excelize.Cell{Value: "Gesamtverbrauch lt. Messung (bei Teilnahme gem. Erzeugung) [KWH]", StyleID: styleIdBold},
			excelize.Cell{Value: sumMeterResult(counterpoints.Consumer, func(e *SummaryMeterResult) float64 { return e.Total })}},
		excelize.RowOpts{StyleID: styleIdRowSummary, Height: 27.6})
	err = sw.SetRow("A6",
		[]interface{}{excelize.Cell{Value: "Anteil gemeinschaftliche Erzeugung [KWH]", StyleID: styleIdBold},
			excelize.Cell{Value: sumMeterResult(counterpoints.Consumer, func(e *SummaryMeterResult) float64 { return e.Coverage })}},
		rowOpts)
	err = sw.SetRow("A7",
		[]interface{}{excelize.Cell{Value: "Eigendeckung gemeinschaftliche Erzeugung [KWH]", StyleID: styleIdBold},
			excelize.Cell{Value: sumMeterResult(counterpoints.Consumer, func(e *SummaryMeterResult) float64 { return e.Share })}},
		excelize.RowOpts{StyleID: styleIdRowSummary, Height: 0.34 * 72})
	err = sw.SetRow("A8",
		[]interface{}{excelize.Cell{Value: "Gesamt/Überschusserzeugung, Gemeinschaftsüberschuss [KWH]", StyleID: styleIdBold},
			excelize.Cell{Value: sumMeterResult(counterpoints.Producer, func(e *SummaryMeterResult) float64 { return e.Share })}},
		excelize.RowOpts{StyleID: styleIdRowSummary, Height: 0.34 * 72})
	err = sw.SetRow("A9",
		[]interface{}{excelize.Cell{Value: "Gesamte gemeinschaftliche Erzeugung [KWH]", StyleID: styleIdBold},
			excelize.Cell{Value: sumMeterResult(counterpoints.Producer, func(e *SummaryMeterResult) float64 { return e.Total })}},
		rowOpts)
	if err != nil {
		return err
	}
	// Quantity balance as a formula, so the reader sees how it is built: generation (B9) - surplus (B8) - self
	// coverage (B7). The value is stored as well (mail previews and tools that do not recalculate show it). Close to 0
	// with complete data (with multiple participation G.01T/P.01T are already this community's share).
	balance := sumMeterResult(counterpoints.Producer, func(e *SummaryMeterResult) float64 { return e.Total }) -
		sumMeterResult(counterpoints.Producer, func(e *SummaryMeterResult) float64 { return e.Share }) -
		sumMeterResult(counterpoints.Consumer, func(e *SummaryMeterResult) float64 { return e.Share })
	err = sw.SetRow("A10",
		[]interface{}{excelize.Cell{Value: "Mengenbilanz: Erzeugung - Überschuss - Eigendeckung (sollte nahe 0 sein) [KWH]", StyleID: styleIdBold},
			excelize.Cell{Formula: "ROUND(B9-B8-B7,3)", Value: math.Round(balance*1000) / 1000}},
		excelize.RowOpts{StyleID: styleIdRowSummary, Height: 0.34 * 72})
	if err != nil {
		return err
	}

	line := 12
	err = sw.SetRow(fmt.Sprintf("A%d", line),
		[]interface{}{excelize.Cell{Value: "Verbrauchszählpunkt"},
			excelize.Cell{Value: "Name"},
			excelize.Cell{Value: "Beginn der Daten"},
			excelize.Cell{Value: "Ende der Daten"},
			excelize.Cell{Value: "Aktiviert"},
			excelize.Cell{Value: "Daten vollständig? Ja/Nein"},
			excelize.Cell{Value: "L0"},
			excelize.Cell{Value: "L2"},
			excelize.Cell{Value: "L3"},
			excelize.Cell{Value: "Gesamtverbrauch lt. Messung (bei Teilnahme gem. Erzeugung) [KWH]"},
			excelize.Cell{Value: "Anteil gemeinschaftliche Erzeugung [KWH]"},
			excelize.Cell{Value: "Eigendeckung gemeinschaftliche Erzeugung [KWH]"},
		}, excelize.RowOpts{StyleID: styleIdHeader, Height: 1.15 * 72})

	// Die Tage je Stufe haengen als Kommentar an der Zahl.
	notes := []excelize.Comment{}
	var addRuns func(row, col int, runs []excelize.RichTextRun)
	addNote := func(row, col int, level string, count int, days []string) {
		addRuns(row, col, qovDayNote(level, count, days))
	}
	addRuns = func(row, col int, runs []excelize.RichTextRun) {
		if runs == nil {
			return
		}
		axis, err := excelize.CoordinatesToCellName(col, row)
		if err != nil {
			return
		}
		w, h := noteBox(runs)
		notes = append(notes, excelize.Comment{
			Cell: axis, Author: "eegfaktura", Width: w, Height: h, Paragraph: runs,
		})
	}

	for _, c := range counterpoints.Consumer {
		line = line + 1
		err = sw.SetRow(fmt.Sprintf("A%d", line),
			[]interface{}{meteringPointCell(c, markGap),
				excelize.Cell{Value: c.Name},
				excelize.Cell{Value: c.BeginDate},
				excelize.Cell{Value: c.EndDate},
				excelize.Cell{Value: c.ActivePeriod},
				excelize.Cell{Value: c.DataOk, StyleID: styleIdQov[c.DataOk]},
				countCell(c.CountL0, markL0),
				countCell(c.CountL2, markL2),
				countCell(c.CountL3, markL3),
				excelize.Cell{Value: utils.RoundToFixed(c.Total, 6)},
				excelize.Cell{Value: utils.RoundToFixed(c.Coverage, 6)},
				excelize.Cell{Value: utils.RoundToFixed(c.Share, 6)},
			}, excelize.RowOpts{StyleID: styleId})
		addNote(line, 7, "L0 (kein Messwert)", c.CountL0, c.Days[0])
		addNote(line, 8, "L2 (Ersatzwert)", c.CountL2, c.Days[1])
		addNote(line, 9, "L3 (fehlerhaft)", c.CountL3, c.Days[2])
		addRuns(line, 1, gapValueNote(c.GapValueDays))
	}

	line = line + 3
	err = sw.SetRow(fmt.Sprintf("A%d", line),
		[]interface{}{excelize.Cell{Value: "Einspeisezählpunkt"},
			excelize.Cell{Value: "Name"},
			excelize.Cell{Value: "Beginn der Daten"},
			excelize.Cell{Value: "Ende der Daten"},
			excelize.Cell{Value: "Aktiviert"},
			excelize.Cell{Value: "Daten vollständig? Ja/Nein"},
			excelize.Cell{Value: "L0"},
			excelize.Cell{Value: "L2"},
			excelize.Cell{Value: "L3"},
			excelize.Cell{Value: "Gesamt/Überschusserzeugung, Gemeinschaftsüberschuss [KWH]"},
			excelize.Cell{Value: "Gesamte gemeinschaftliche Erzeugung [KWH]"},
			excelize.Cell{Value: "Eigendeckung gemeinschaftliche Erzeugung [KWH]"},
		}, excelize.RowOpts{StyleID: styleIdHeader, Height: 1.15 * 72})

	for _, c := range counterpoints.Producer {
		line = line + 1
		err = sw.SetRow(fmt.Sprintf("A%d", line),
			[]interface{}{meteringPointCell(c, markGap),
				excelize.Cell{Value: c.Name},
				excelize.Cell{Value: c.BeginDate},
				excelize.Cell{Value: c.EndDate},
				excelize.Cell{Value: c.ActivePeriod},
				excelize.Cell{Value: c.DataOk, StyleID: styleIdQov[c.DataOk]},
				countCell(c.CountL0, markL0),
				countCell(c.CountL2, markL2),
				countCell(c.CountL3, markL3),
				excelize.Cell{Value: utils.RoundToFixed(c.Share, 6)},
				excelize.Cell{Value: utils.RoundToFixed(c.Total, 6)},
				excelize.Cell{Value: utils.RoundToFixed(c.Coverage, 6)},
			}, excelize.RowOpts{StyleID: styleId})
		addNote(line, 7, "L0 (kein Messwert)", c.CountL0, c.Days[0])
		addNote(line, 8, "L2 (Ersatzwert)", c.CountL2, c.Days[1])
		addNote(line, 9, "L3 (fehlerhaft)", c.CountL3, c.Days[2])
		addRuns(line, 1, gapValueNote(c.GapValueDays))
	}
	// Kommentare VOR dem Flush setzen: erst dabei schreibt der StreamWriter das
	// Blatt endgueltig, samt der Verknuepfung <legacyDrawing> auf die Kommentare.
	// Danach gesetzte Kommentare landen zwar in der Datei, aber ohne diese
	// Verknuepfung -- Excel zeigt sie dann nicht an.
	for _, n := range notes {
		if err = f.AddComment(ss.name, n); err != nil {
			return err
		}
	}
	return sw.Flush()
}

// qovDayNote beschreibt, an welchen Tagen eine Qualitaetsstufe aufgetreten ist.
// Die Tage stehen als Kommentar an der Zahl, damit die Uebersicht schmal bleibt.
// Erste Zeile fett wie bei einer von Hand angelegten Notiz, darunter die Tage.
func qovDayNote(level string, count int, days []string) []excelize.RichTextRun {
	if count == 0 || len(days) == 0 {
		return nil
	}
	plural := func(n int, one, many string) string {
		if n == 1 {
			return one
		}
		return many
	}
	head := fmt.Sprintf("%s: %d %s an %d %s\n",
		level, count, plural(count, "Viertelstunde", "Viertelstunden"),
		len(days), plural(len(days), "Tag", "Tagen"))
	return []excelize.RichTextRun{
		{Text: head, Font: &excelize.Font{Bold: true, Size: 9, Family: "Calibri"}},
		{Text: strings.Join(days, ", "), Font: &excelize.Font{Size: 9, Family: "Calibri"}},
	}
}

// meteringPointCell ist die Zelle mit der Zaehlpunkt-ID; orange, wenn der Zaehlpunkt Werte in einer
// Versorgungsluecke hat (platform#310), die Tage stehen in der Notiz.
func meteringPointCell(c SummaryMeterResult, markGap int) excelize.Cell {
	if len(c.GapValueDays) == 0 {
		return excelize.Cell{Value: c.MeteringPoint}
	}
	return excelize.Cell{Value: c.MeteringPoint, StyleID: markGap}
}

// gapValueNote nennt die Tage (dd.mm.yyyy, chronologisch) mit Werten in einer Versorgungsluecke, zu
// Bereichen zusammengefasst.
func gapValueNote(days []string) []excelize.RichTextRun {
	if len(days) == 0 {
		return nil
	}
	return []excelize.RichTextRun{
		{Text: "Werte in Versorgungslücke: " + dayRanges(days) + " – klären",
			Font: &excelize.Font{Size: 9, Family: "Calibri"}},
	}
}

// dayRanges fasst aufeinanderfolgende Tage (dd.mm.yyyy) zu Bereichen zusammen: "12.10.–31.10.2026,
// 03.11.2026"; ueber einen Jahreswechsel mit Jahr an beiden Enden.
func dayRanges(days []string) string {
	const layout = "02.01.2006"
	parts := []string{}
	for i := 0; i < len(days); {
		j := i
		for j+1 < len(days) {
			cur, err1 := time.ParseInLocation(layout, days[j], time.Local)
			next, err2 := time.ParseInLocation(layout, days[j+1], time.Local)
			if err1 != nil || err2 != nil || cur.AddDate(0, 0, 1).Format(layout) != next.Format(layout) {
				break
			}
			j++
		}
		switch {
		case j == i:
			parts = append(parts, days[i])
		case days[i][6:] == days[j][6:]:
			parts = append(parts, days[i][:6]+"–"+days[j])
		default:
			parts = append(parts, days[i]+"–"+days[j])
		}
		i = j + 1
	}
	return strings.Join(parts, ", ")
}

// noteBox schaetzt die Kastengroesse aus dem Text. Ohne eigene Angabe nimmt
// excelize 140x60 Pixel -- zu klein, sobald mehrere Tage aufgelistet sind, und
// Excel schneidet den Rest einfach ab, statt den Kasten wachsen zu lassen.
func noteBox(runs []excelize.RichTextRun) (uint, uint) {
	const (
		width        = 340 // Pixel
		charsPerLine = 48  // grob bei dieser Breite und der 9-pt-Schrift der Notizen
		lineHeight   = 15
	)
	lines := 0
	for _, run := range runs {
		for _, l := range strings.Split(strings.TrimSuffix(run.Text, "\n"), "\n") {
			lines += (len([]rune(l)) + charsPerLine - 1) / charsPerLine
			if l == "" {
				lines++
			}
		}
	}
	height := 24 + lines*lineHeight
	if height < 68 {
		height = 68
	}
	return width, uint(height)
}

// countCell zeigt die Anzahl betroffener Viertelstunden auf der Farbe der Stufe.
// Null bleibt leer und ungefaerbt, damit nur echte Treffer ins Auge fallen.
func countCell(n, style int) excelize.Cell {
	if n == 0 {
		return excelize.Cell{Value: ""}
	}
	return excelize.Cell{Value: n, StyleID: style}
}

func (ss *SummarySheet) summaryMeteringPoints(ctx *RunnerContext) (*SummaryResult, error) {
	summary := &SummaryResult{Consumer: []SummaryMeterResult{}, Producer: []SummaryMeterResult{}}
	for _, cp := range ctx.cps {
		m, ok := ctx.metaMap[cp.MeteringPoint]
		if !ok {
			continue
		}
		if cp.Direction == "CONSUMPTION" {
			summary.Consumer = append(summary.Consumer, SummaryMeterResult{
				MeteringPoint: cp.MeteringPoint,
				Name:          cp.Name,
				BeginDate:     m.PeriodStart,
				EndDate:       m.PeriodEnd,
				ActivePeriod: fmt.Sprintf("%s - %s",
					time.UnixMilli(cp.ActiveSince).Format("02-01-2006"),
					time.UnixMilli(cp.InactiveSince).Format("02-01-2006")),
				DataOk:       cp.QoV, //utils.GetBool(ss.qovConsumerSlice, m.SourceIdx),
				DataL0:       cp.QoVSum[0],
				DataL2:       cp.QoVSum[1],
				DataL3:       cp.QoVSum[2],
				CountL0:      cp.QoVCount[0],
				CountL2:      cp.QoVCount[1],
				CountL3:      cp.QoVCount[2],
				Days:         cp.QoVDays,
				GapValueDays: cp.GapValueDays,
				Total:        cp.Report.Consumed,  //returnFloatValue(ss.report.Consumed, m.SourceIdx),
				Coverage:     cp.Report.Shared,    //returnFloatValue(ss.report.Shared, m.SourceIdx),
				Share:        cp.Report.Allocated, //returnFloatValue(ss.report.Allocated, m.SourceIdx),
			})
		} else {
			summary.Producer = append(summary.Producer, SummaryMeterResult{
				MeteringPoint: cp.MeteringPoint,
				Name:          cp.Name,
				BeginDate:     m.PeriodStart,
				EndDate:       m.PeriodEnd,
				ActivePeriod: fmt.Sprintf("%s - %s",
					time.UnixMilli(cp.ActiveSince).Format("02-01-2006"),
					time.UnixMilli(cp.InactiveSince).Format("02-01-2006")),
				DataOk:       cp.QoV, //utils.GetBool(ss.qovProducerSlice, m.SourceIdx),
				DataL0:       cp.QoVSum[0],
				DataL2:       cp.QoVSum[1],
				DataL3:       cp.QoVSum[2],
				CountL0:      cp.QoVCount[0],
				CountL2:      cp.QoVCount[1],
				CountL3:      cp.QoVCount[2],
				Days:         cp.QoVDays,
				GapValueDays: cp.GapValueDays,
				Total:        cp.Report.Produced,                         //returnFloatValue(ss.report.Produced, m.SourceIdx),
				Coverage:     cp.Report.Produced - cp.Report.Distributed, //returnFloatValue(ss.report.Produced, m.SourceIdx) - returnFloatValue(ss.report.Distributed, m.SourceIdx),
				Share:        cp.Report.Distributed,                      //returnFloatValue(ss.report.Distributed, m.SourceIdx),
			})
		}
	}

	return summary, nil
}

func sumMeterResult(s []SummaryMeterResult, elem func(e *SummaryMeterResult) float64) float64 {
	sum := 0.0
	for _, e := range s {
		sum = sum + elem(&e)
	}
	// Rounded like the per-meter cells: excelize writes at most 15 significant digits and cuts off the rest, so
	// float noise of the sum (21547.977598999998) would otherwise land in the cell as 21547.9775989999.
	return utils.RoundToFixed(sum, 6)
}
