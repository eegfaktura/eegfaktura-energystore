package utils

import (
	"at.ourproject/energystore/model"
	"fmt"
	"time"
)

// parseDateTime reads the "TT.MM.JJJJ HH:MM:SS" family used throughout the store.
//
// Two deviations have to be tolerated. Records written before DateToString was
// corrected carry a four-digit seconds field ("30.12.2023 15:00:0000") — that is
// what is on disk today, so refusing it would make every stored
// PeriodStart/PeriodEnd unreadable. EDA's offline exports on the other hand omit
// the seconds entirely ("31.07.2026 23:45").
func parseDateTime(value string) (time.Time, error) {
	var y, m, d, hh, mm, ss int
	if n, err := fmt.Sscanf(value, "%d.%d.%d %d:%d:%d", &d, &m, &y, &hh, &mm, &ss); err == nil && n == 6 {
		return time.Date(y, time.Month(m), d, hh, mm, ss, 0, time.Local), nil
	}
	if n, err := fmt.Sscanf(value, "%d.%d.%d %d:%d", &d, &m, &y, &hh, &mm); err == nil && n == 5 {
		return time.Date(y, time.Month(m), d, hh, mm, 0, 0, time.Local), nil
	}
	return time.Time{}, fmt.Errorf("unparsable date %q", value)
}

func ParseTime(strTime string, fallback int64) (time.Time, error) {
	parsed, err := parseDateTime(strTime)
	if err != nil {
		return time.UnixMilli(fallback), err
	}
	return parsed, nil
}

func ConvertRowIdToTime(prefix, rowId string) (time.Time, error) {
	var y, m, d, hh, mm, ss int
	if _, err := fmt.Sscanf(rowId, fmt.Sprintf("%s/%%d/%%d/%%d/%%d/%%d/%%d", prefix), &y, &m, &d, &hh, &mm, &ss); err != nil {
		return time.Now(), err
	}
	return time.Date(y, time.Month(m), d, hh, mm, ss, 0, time.Local), nil
}

func ConvertUnixTimeToRowId(prefix string, time time.Time) (string, error) {
	return fmt.Sprintf("%s%.4d/%.2d/%.2d/%.2d/%.2d/%.2d",
		prefix,
		time.Year(),
		int(time.Month()),
		time.Day(),
		time.Hour(),
		time.Minute(),
		time.Second()), nil
}

// DayKey is the day part "yyyy/mm/dd/" of a row id; it bounds a day range of GetLineRange.
func DayKey(t time.Time) string {
	return fmt.Sprintf("%.4d/%.2d/%.2d/", t.Year(), int(t.Month()), t.Day())
}

func ConvertRowIdToTimeString(prefix, rawId string, loc *time.Location) (string, *time.Time, error) {
	var y, m, d, hh, mm, ss int
	if _, err := fmt.Sscanf(rawId, fmt.Sprintf("%s/%%d/%%d/%%d/%%d/%%d/%%d", prefix), &y, &m, &d, &hh, &mm, &ss); err != nil {
		return "", nil, err
	}
	time := time.Date(y, time.Month(m), d, hh, mm, 0, 0, loc)
	return fmt.Sprintf("%.2d.%.2d.%.4d %.2d:%.2d:00", d, m, y, hh, mm), &time, nil
}

func CheckTime(previousTime, currentTime *time.Time) bool {

	if previousTime == nil || previousTime.Add(time.Minute*15) == *currentTime {
		return true
	}
	return false
}

// WallTimeExists reports whether the wall-clock time of w (a row id read in UTC) exists in time.Local.
// The hour skipped when summer time starts (02:00–02:45 in Europe/Vienna) does not: it is no gap and
// gets no fill row (known-errors #22).
func WallTimeExists(w time.Time) bool {
	l := time.Date(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), w.Second(), 0, time.Local)
	return l.Day() == w.Day() && l.Hour() == w.Hour() && l.Minute() == w.Minute()
}

// DateToString renders the canonical "TT.MM.JJJJ HH:MM:SS" form.
//
// The seconds used to be formatted with %.4d — the year's verb, copied one
// argument too far — which produced "30.12.2023 15:00:0000". That went
// unnoticed because the reader was lenient. Existing records keep the old
// shape; parseDateTime still accepts them.
func DateToString(date time.Time) string {
	return fmt.Sprintf("%.2d.%.2d.%.4d %.2d:%.2d:%.2d", date.Day(), date.Month(), date.Year(), date.Hour(), date.Minute(), date.Second())
}

func StringToTime(date string, defaultValue time.Time) time.Time {
	if parsed, err := parseDateTime(date); err == nil {
		return parsed
	}
	return defaultValue
}

func TruncateToDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
}

func PeriodToStartEndTime(year, segment int, periodCode string) (time.Time, time.Time, error) {

	switch periodCode {
	case "YM":
		if segment > 0 && segment < 13 {
			return time.Date(year, time.Month(segment), 1, 0, 0, 0, 0, time.UTC),
				time.Date(year, time.Month(segment+1), 0, 0, 0, 0, 0, time.UTC), nil
		}
	case "YQ":
		if segment > 0 && segment < 5 {
			return time.Date(year, time.Month((segment-1)*3+1), 1, 0, 0, 0, 0, time.UTC),
				time.Date(year, time.Month((segment)*3+1), 0, 0, 0, 0, 0, time.UTC), nil
		}
	case "YH":
		if segment > 0 && segment < 3 {
			return time.Date(year, time.Month((segment-1)*6+1), 1, 0, 0, 0, 0, time.UTC),
				time.Date(year, time.Month((segment)*6+1), 0, 0, 0, 0, 0, time.UTC), nil
		}
	case "Y":
		if segment == 0 {
			return time.Date(year, time.Month(1), 1, 0, 0, 0, 0, time.UTC),
				time.Date(year, time.Month(12), 31, 0, 0, 0, 0, time.UTC), nil
		}
	}
	return time.Now(), time.Now(), fmt.Errorf("Wrong Time-Period (year: %d, segment: %d, type: %s)", year, segment, periodCode)
}

// GapDays holds the gaps of one metering point as local calendar day numbers (yyyymmdd, From and To
// inclusive), computed once per request: the lookup runs for every quarter hour of the report.
type GapDays [][2]int

// NewGapDays converts gaps (From and To are both days, To inclusive) to day numbers.
func NewGapDays(gaps []model.DateGap) GapDays {
	if len(gaps) == 0 {
		return nil
	}
	days := make(GapDays, len(gaps))
	for i, g := range gaps {
		days[i] = [2]int{localDayNumber(time.UnixMilli(g.From)), localDayNumber(time.UnixMilli(g.To))}
	}
	return days
}

// Contains reports whether lineDate lies on a local calendar day of one of the gaps. Days are compared,
// not instants: a day of 23 or 25 hours is whole.
func (g GapDays) Contains(lineDate time.Time) bool {
	if len(g) == 0 {
		return false
	}
	day := localDayNumber(lineDate)
	for _, r := range g {
		if day >= r[0] && day <= r[1] {
			return true
		}
	}
	return false
}

// localDayNumber is the calendar day of t in time.Local as yyyymmdd.
func localDayNumber(t time.Time) int {
	y, m, d := t.In(time.Local).Date()
	return y*10000 + int(m)*100 + d
}

func IsLineDateOutOfRange(lineDate time.Time, rangeTime [2]int64) bool {
	activeSince, inactiveSince := rangeTime[0], rangeTime[1]+86340000
	return lineDate.Before(time.UnixMilli(activeSince)) || lineDate.After(time.UnixMilli(inactiveSince))
}
