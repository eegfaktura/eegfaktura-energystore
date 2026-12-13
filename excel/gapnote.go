package excel

import (
	"strings"
	"time"

	"github.com/xuri/excelize/v2"
)

// meteringPointCell ist die Zelle mit der Zaehlpunkt-ID; in der L3-Farbe, wenn der Zaehlpunkt Werte in einer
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
