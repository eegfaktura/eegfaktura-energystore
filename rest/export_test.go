package rest

import (
	"testing"

	"at.ourproject/energystore/model"
)

// SetDailyEncode replaces the encoder of the /daily meter entries until the test ends.
func SetDailyEncode(t testing.TB, f func(*model.DailyMeterValues) ([]byte, error)) {
	old := dailyEncode
	dailyEncode = f
	t.Cleanup(func() { dailyEncode = old })
}
