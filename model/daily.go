package model

// DailyReport is the request of POST /eeg/v2/{ecid}/daily (calculation/daily.go): the local days From..To (both
// included, "2006-01-02") of the metering points in Meters. The answer, DailyAnswer, is written meter by meter
// (rest/daily.go).
type DailyReport struct {
	From   string        `json:"from"`
	To     string        `json:"to"`
	Meters []*DailyMeter `json:"meters"`
}

// DailyMeter is one metering point with the day window From/Until (local days "2006-01-02", both included;
// missing or "": the range of the request). A metering point may be named more than once with different windows.
type DailyMeter struct {
	MeterId string `json:"meterId"`
	From    string `json:"from"`
	Until   string `json:"until"`
}

// DailyAnswer is the answer of POST /eeg/v2/{ecid}/daily: the range of the request and one DailyMeterValues per
// entry of its meters, in their order.
type DailyAnswer struct {
	From   string             `json:"from"`
	To     string             `json:"to"`
	Meters []DailyMeterValues `json:"meters"`
}

// DailyMeterValues are the days of one meter entry in a compact form: the window used (From/Until, local days, cut
// to a member's participation), the direction of the metering point, and per column one array per field, element
// k belonging to the local day FirstDate + k days. The days are those /report counts in the window, always
// consecutive. Without such days FirstDate is null and the arrays are empty; a metering point without energy (no
// meta record) has no direction (null) and no columns.
type DailyMeterValues struct {
	MeterId   string          `json:"meterId"`
	From      string          `json:"from"`
	Until     string          `json:"until"`
	Direction *MeterDirection `json:"direction"`
	FirstDate *string         `json:"firstDate"`
	Columns   DailyColumns    `json:"columns"`
}

// DailyColumns are the value columns of a meter, named as the intermediate values of /report: consumption,
// allocation and utilization for a consumer, production and allocation for a producer.
type DailyColumns struct {
	Consumption *DailyColumn `json:"consumption,omitempty"`
	Allocation  *DailyColumn `json:"allocation,omitempty"`
	Utilization *DailyColumn `json:"utilization,omitempty"`
	Production  *DailyColumn `json:"production,omitempty"`
}

// DailyColumn holds per day the value of one column (kWh, as /report YM gives it for the day), the number of
// quarter hours that arrived and their merged QoV (1 measured, 2 replaced, 3 estimated; 1 when none arrived).
type DailyColumn struct {
	Value        []float64 `json:"value"`
	QuarterHours []int     `json:"quarterHours"`
	QoV          []int     `json:"qov"`
}
