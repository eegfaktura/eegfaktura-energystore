package rest_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"at.ourproject/energystore/internal/testsupport/apitest"
	"github.com/stretchr/testify/assert"
)

// POST billing-check (#73) refuses a request that fails BillingCheckRequest.Validate with 400,
// before the store is read.
func TestBillingCheckRejectsInvalidRequest(t *testing.T) {
	seed(t)
	h := apitest.Router()
	start, end := ms(day), ms(day.Add(23*time.Hour))
	for name, body := range map[string]string{
		"end before start":       fmt.Sprintf(`{"start":%d,"end":%d,"cps":[]}`, end, start),
		"no start":               fmt.Sprintf(`{"end":%d,"cps":[]}`, end),
		"period over 367 days":   fmt.Sprintf(`{"start":%d,"end":%d,"cps":[]}`, start, ms(day.AddDate(1, 0, 3))),
		"metering point missing": fmt.Sprintf(`{"start":%d,"end":%d,"cps":[{"direction":"CONSUMPTION"}]}`, start, end),
	} {
		rec := apitest.Do(h, apitest.Request{Method: "POST", Path: "/eeg/v2/" + ecId + "/billing-check", Header: appHeader(), Body: body})
		assert.Equal(t, 400, rec.Code, "%s: %s", name, rec.Body.String())
	}
}

// An ecId the store refuses (rowdata.go ecIdPattern) is refused (400 or 500 depending on where, as
// for the other routes in TestInvalidEcIdCreatesNoDirectory), and no directory is created.
func TestBillingCheckRefusesInvalidEcId(t *testing.T) {
	seed(t)
	before := dirs(t)
	body := fmt.Sprintf(`{"start":%d,"end":%d,"cps":[]}`, ms(day), ms(day.Add(23*time.Hour)))
	rec := apitest.Do(apitest.Router(), apitest.Request{Method: "POST", Path: "/eeg/v2/-ab/billing-check", Header: appHeader(), Body: body})
	assert.Contains(t, []int{400, 500}, rec.Code, rec.Body.String())
	assert.Equal(t, before, dirs(t))
}

// Gaps of a check request that cannot be right are refused with 400 (platform#310): from after to, or
// more than 100 for one metering point.
func TestBillingCheckRejectsInvalidGaps(t *testing.T) {
	seed(t)
	h := apitest.Router()
	start, end := ms(day), ms(day.Add(23*time.Hour))
	for name, gaps := range map[string]string{
		"from after to": fmt.Sprintf(`[{"from":%d,"to":%d}]`, end, start),
		"101 gaps":      "[" + strings.TrimSuffix(strings.Repeat(`{"from":1,"to":2},`, 101), ",") + "]",
	} {
		body := fmt.Sprintf(`{"start":%d,"end":%d,"cps":[{"meteringPoint":"%s","direction":"CONSUMPTION","activeSince":%d,"gaps":%s}]}`, start, end, meter, start, gaps)
		rec := apitest.Do(h, apitest.Request{Method: "POST", Path: "/eeg/v2/" + ecId + "/billing-check", Header: appHeader(), Body: body})
		assert.Equal(t, 400, rec.Code, "%s: %s", name, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"error"`, name)
	}
}

// 101 metering points with 100 gaps each exceed the 10,000 gaps of one request (platform#310).
func TestBillingCheckRejectsTooManyGapsInTotal(t *testing.T) {
	seed(t)
	start, end := ms(day), ms(day.Add(23*time.Hour))
	gaps := "[" + strings.TrimSuffix(strings.Repeat(`{"from":1,"to":2},`, 100), ",") + "]"
	cp := fmt.Sprintf(`{"meteringPoint":"%s","direction":"CONSUMPTION","activeSince":%d,"gaps":%s}`, meter, start, gaps)
	body := fmt.Sprintf(`{"start":%d,"end":%d,"cps":[%s]}`, start, end, strings.TrimSuffix(strings.Repeat(cp+",", 101), ","))
	rec := apitest.Do(apitest.Router(), apitest.Request{Method: "POST", Path: "/eeg/v2/" + ecId + "/billing-check", Header: appHeader(), Body: body})
	assert.Equal(t, 400, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "too many gaps in the request")
}
