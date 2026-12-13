package contract_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBillingCheckGapValueDaysContract pins the response key gapValueDays of the billing check
// (platform#310): eegfaktura-web tells an older energystore by its ABSENCE, so the key must stay,
// be a list of "YYYY-MM-DD" days, and be an empty list (not null, not missing) without values in a gap.
func TestBillingCheckGapValueDaysContract(t *testing.T) {
	seedCommunity(t)
	start, end := ms(day), ms(day.Add(23*time.Hour+45*time.Minute))
	check := func(gaps string) map[string]interface{} {
		body := fmt.Sprintf(`{"start":%d,"end":%d,"cps":[{"meteringPoint":"%s","direction":"CONSUMPTION","activeSince":%d,"gaps":%s}]}`,
			start, end, consumer, start, gaps)
		var res map[string]interface{}
		require.NoError(t, json.Unmarshal(post(t, "/eeg/v2/"+ecId+"/billing-check", body), &res))
		return at(res, "meters", 0).(map[string]interface{})
	}

	m := check(`[]`)
	require.Contains(t, m, "gapValueDays", "web reads the absence of the key as an older energystore")
	assert.Equal(t, []interface{}{}, m["gapValueDays"], "a list, never null, without values in a gap")

	m = check(fmt.Sprintf(`[{"from":%d,"to":%d}]`, start, start))
	assert.Equal(t, []interface{}{"2026-06-01"}, m["gapValueDays"], "the local day, YYYY-MM-DD, of the value in the gap")
}
