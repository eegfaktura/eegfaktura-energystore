package rest_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"at.ourproject/energystore/internal/testsupport"
	"at.ourproject/energystore/internal/testsupport/apitest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/xuri/excelize/v2"
)

const noData = "AT0030000000000000000000000000099"

func excelBody(ec string, meters ...string) string {
	start, end := ms(day), ms(day.Add(23*time.Hour+45*time.Minute))
	var cps []string
	for _, m := range meters {
		cps = append(cps, fmt.Sprintf(`{"meteringPoint":"%s","direction":"CONSUMPTION","name":"N","activeSince":%d,"inactiveSince":%d}`, m, start, end))
	}
	return fmt.Sprintf(`{"start":%d,"end":%d,"communityId":"%s","cps":[%s]}`, start, end, ec, strings.Join(cps, ","))
}

// A requested metering point without any stored data (no entry in cpmeta/0) made the Excel
// download panic in the header row (nil meta). It is left out, as the summary sheet already did;
// it is listed first so that a column shift would show.
func TestExcelReportSkipsMeterWithoutData(t *testing.T) {
	seed(t)
	rec := apitest.Do(apitest.Router(), apitest.Request{Method: "POST", Path: "/eeg/" + ecId + "/excel/report/download",
		Header: appHeader(), Body: excelBody(ecId, noData, meter)})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	f, err := excelize.OpenReader(rec.Body)
	require.NoError(t, err)
	rows, err := f.GetRows("Energiedaten")
	require.NoError(t, err)
	require.Greater(t, len(rows), 2)
	assert.Equal(t, []string{"MeteringpointID", meter, meter, meter}, rows[1])
	// the first quarter-hour of the seeded day sits under the seeded meter's columns (no shift)
	var first []string
	for _, r := range rows {
		if len(r) > 0 && r[0] == "01.06.2026 00:00:00" {
			first = r
			break
		}
	}
	assert.Equal(t, []string{"01.06.2026 00:00:00", "0.0100000", "0.0050000", "0.0025000"}, first)
}

// A community without any imported data: the same 404 no_entries as a period without rows.
func TestExcelReportWithoutAnyData(t *testing.T) {
	testsupport.UseTempPersistence(t)
	rec := apitest.Do(apitest.Router(), apitest.Request{Method: "POST", Path: "/eeg/RC100009/excel/report/download",
		Header: appHeader(), Body: excelBody("RC100009", meter)})
	require.Equal(t, 404, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"error":{"code":1000,"error":"no_entries","message":"no Rows found"}}`, rec.Body.String())
}

// Gaps that cannot be right are refused with 400 and a JSON error before the report is built (platform#310).
func TestExcelReportRejectsInvalidGaps(t *testing.T) {
	seed(t)
	start, end := ms(day), ms(day.Add(23*time.Hour+45*time.Minute))
	for name, gaps := range map[string]string{
		"from after to": fmt.Sprintf(`[{"from":%d,"to":%d}]`, end, start),
		"101 gaps":      "[" + strings.TrimSuffix(strings.Repeat(`{"from":1,"to":2},`, 101), ",") + "]",
	} {
		body := fmt.Sprintf(`{"start":%d,"end":%d,"communityId":"%s","cps":[{"meteringPoint":"%s","direction":"CONSUMPTION","name":"N","activeSince":%d,"inactiveSince":%d,"gaps":%s}]}`,
			start, end, ecId, meter, start, end, gaps)
		rec := apitest.Do(apitest.Router(), apitest.Request{Method: "POST", Path: "/eeg/" + ecId + "/excel/report/download", Header: appHeader(), Body: body})
		assert.Equal(t, 400, rec.Code, "%s: %s", name, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"error"`, name)
	}
}

// 101 metering points with 100 gaps each exceed the 10,000 gaps of one request; the report request has
// no body limit of its own (platform#310).
func TestExcelReportRejectsTooManyGapsInTotal(t *testing.T) {
	seed(t)
	start, end := ms(day), ms(day.Add(23*time.Hour+45*time.Minute))
	gaps := "[" + strings.TrimSuffix(strings.Repeat(`{"from":1,"to":2},`, 100), ",") + "]"
	cp := fmt.Sprintf(`{"meteringPoint":"%s","direction":"CONSUMPTION","name":"N","activeSince":%d,"inactiveSince":%d,"gaps":%s}`, meter, start, end, gaps)
	body := fmt.Sprintf(`{"start":%d,"end":%d,"communityId":"%s","cps":[%s]}`, start, end, ecId, strings.TrimSuffix(strings.Repeat(cp+",", 101), ","))
	rec := apitest.Do(apitest.Router(), apitest.Request{Method: "POST", Path: "/eeg/" + ecId + "/excel/report/download", Header: appHeader(), Body: body})
	assert.Equal(t, 400, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "too many gaps in the request")
}
