package model

// DailyReport is the request and the answer of POST /eeg/v2/{ecid}/daily (calculation/daily.go): the local days
// From..To (both included, "2006-01-02") of the metering points in Meters. The answer is the request with the
// Days of every meter filled, as /report answers with its request.
type DailyReport struct {
	From   string        `json:"from"`
	To     string        `json:"to"`
	Meters []*DailyMeter `json:"meters"`
}

// DailyMeter is one metering point with the day window From/Until (epoch ms, local days, both included; 0: the
// whole range) as in a /report request. A metering point may be named more than once with different windows.
type DailyMeter struct {
	MeterId string     `json:"meterId"`
	From    int64      `json:"from"`
	Until   int64      `json:"until"`
	Days    []DailyDay `json:"days"`
}

// DailyDay holds the value columns of one day: consumption, allocation and utilization for a consumer,
// production and allocation for a producer, named as in the intermediate values of /report.
type DailyDay struct {
	Date        string     `json:"date"`
	Consumption *DailySlot `json:"consumption,omitempty"`
	Allocation  *DailySlot `json:"allocation,omitempty"`
	Utilization *DailySlot `json:"utilization,omitempty"`
	Production  *DailySlot `json:"production,omitempty"`
}

// DailySlot is the day value of one column (kWh, as /report YM gives it for the day), the number of quarter hours
// that arrived and their merged QoV (1 measured, 2 replaced, 3 estimated; 1 when none arrived).
type DailySlot struct {
	Value        float64 `json:"value"`
	QuarterHours int     `json:"quarterHours"`
	QoV          int     `json:"qov"`
}
