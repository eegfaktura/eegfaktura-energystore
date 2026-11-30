package scenario_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"at.ourproject/energystore/calculation"
	"at.ourproject/energystore/cmd"
	"at.ourproject/energystore/internal/testsupport"
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/mqttclient"
	"at.ourproject/energystore/store"
	"at.ourproject/energystore/store/ebow"
)

// S14 — day sums (concept "Tagessummen im energystore (v1)", criteria 3 and 5): after every writer of rows
// the next report equals the report from the rows, and it shows the written values (no stale day sum).

const lateConsumer = "AT0030000000000000000000000000002"

// juneReport is the June 2026 report of the test consumer, the producer and the late consumer, as JSON.
func juneReport(t *testing.T, daySums bool) string {
	t.Helper()
	viper.Set("daysums.enabled", daySums)
	viper.Set("daysums.checkRate", 0) // the random check could repair a stale sum and hide a missing discard
	defer func() {
		viper.Set("daysums.enabled", nil)
		viper.Set("daysums.checkRate", nil)
	}()
	from, until := june1.UnixMilli(), june1.AddDate(0, 0, 29).UnixMilli()
	meter := func(id, dir string) model.ParticipantReport {
		return model.ParticipantReport{ParticipantId: id, Meters: []*model.MeterReport{{MeterId: id, MeterDir: dir, From: from, Until: until}}}
	}
	report, err := calculation.EnergyReportV2(tenant, ecId, []model.ParticipantReport{
		meter(consumer, "CONSUMPTION"), meter(producer, "GENERATION"), meter(lateConsumer, "CONSUMPTION")}, 2026, 6, "YM")
	require.NoError(t, err)
	out, err := json.Marshal(report)
	require.NoError(t, err)
	return string(out)
}

func daySumCount(t *testing.T) int {
	t.Helper()
	db, err := ebow.OpenStorage(tenant, ecId)
	require.NoError(t, err)
	defer db.Close()
	sums, err := db.GetDaySums("DAY/0000", "DAY/9999")
	require.NoError(t, err)
	return len(sums)
}

// withDaySums imports 1 and 2 June for the consumer and the producer and fills the day sums of June.
// It returns the persistence path and the report before the writer.
func withDaySums(t *testing.T) (string, string) {
	t.Helper()
	dir := testsupport.UseTempPersistence(t)
	importMQTT(t, consumerMsg(june1, 192, "L1"), producerMsg(june1, 192, "L1"))
	before := juneReport(t, true)
	require.Equal(t, 2, daySumCount(t), "1 and 2 June; none after the last day with rows")
	return dir, before
}

// sameAsRows: the report with day sums equals the one from the rows, and the writer changed it.
func sameAsRows(t *testing.T, before string) {
	t.Helper()
	got := juneReport(t, true)
	assert.Equal(t, juneReport(t, false), got)
	assert.NotEqual(t, before, got, "the report shows what the writer wrote")
}

func TestS14_DaySumsAfterMQTTImport(t *testing.T) {
	_, before := withDaySums(t)
	importMQTT(t, testsupport.CrMsg(ecId, consumer).Direction(model.CONSUMER_DIRECTION).
		Energy(june1, "L2", map[model.MeterCodeValue][]float64{model.CODE_CON: {9.99}}).Message())
	require.Equal(t, 1, daySumCount(t), "the import dropped 1 June")
	sameAsRows(t, before)
}

func TestS14_DaySumsAfterMQTTBatch(t *testing.T) {
	_, before := withDaySums(t)
	june2 := june1.AddDate(0, 0, 1)
	imp := mqttclient.NewTenantEnergyImporter(tenant, &mqttclient.MQTTStreamer{})
	errs := imp.ImportBatch(context.Background(), []*model.MqttEnergyMessage{
		testsupport.CrMsg(ecId, consumer).Direction(model.CONSUMER_DIRECTION).
			Energy(june2, "L2", map[model.MeterCodeValue][]float64{model.CODE_CON: {8.5}}).Message(),
		testsupport.CrMsg(ecId, producer).Direction(model.PRODUCER_DIRECTION).
			Energy(june2, "L2", map[model.MeterCodeValue][]float64{model.CODE_GEN: {7.5}}).Message(),
	})
	imp.Close()
	require.Equal(t, []error{nil, nil}, errs)
	require.Equal(t, 1, daySumCount(t), "the batch dropped 2 June")
	sameAsRows(t, before)
}

func TestS14_DaySumsAfterExcelUpload(t *testing.T) {
	_, before := withDaySums(t)
	rows := dayRows(june1)
	for i := range rows {
		rows[i].g1 = fmt.Sprint(2 * cons(i))
	}
	require.NoError(t, uploadExcel(t, rows, "CONSUMPTION", true))
	sameAsRows(t, before)
}

func TestS14_DaySumsAfterRawDataDelete(t *testing.T) {
	_, before := withDaySums(t)
	_, _, err := store.DeleteRawDataForMeteringPoint(tenant, ecId, consumer, june1.Add(10*time.Hour), june1.Add(11*time.Hour), false)
	require.NoError(t, err)
	sameAsRows(t, before)
}

// runTool runs an estore command as the operator does, on the store of this test.
func runTool(t *testing.T, dir string, args ...string) {
	t.Helper()
	require.NoError(t, execTool(t, append(args, "--tenant", tenant, "--dir", dir, "--ecId", ecId)...))
}

// execTool runs an estore command. The flags are package variables of cmd and keep their values between runs;
// they are put back to their defaults when the test ends.
func execTool(t *testing.T, args ...string) error {
	t.Helper()
	t.Cleanup(func() {
		cmd.RootCmd.SetArgs(nil)
		reset := func(f *pflag.Flag) {
			_ = f.Value.Set(f.DefValue)
			f.Changed = false
		}
		cmd.RootCmd.PersistentFlags().VisitAll(reset)
		for _, c := range cmd.RootCmd.Commands() {
			c.Flags().VisitAll(reset)
		}
	})
	cmd.RootCmd.SetArgs(args)
	return cmd.RootCmd.Execute()
}

func TestS14_DaySumsAfterReset(t *testing.T) {
	dir, before := withDaySums(t)
	runTool(t, dir, "reset", "--meter", consumer, "--begin", "01.06.2026 10:00:00", "--end", "01.06.2026 11:00:00")
	sameAsRows(t, before)
}

func TestS14_DaySumsAfterMove(t *testing.T) {
	dir, before := withDaySums(t)
	runTool(t, dir, "move", "--meter", consumer)
	sameAsRows(t, before)
}

func TestS14_DaySumsDropTool(t *testing.T) {
	dir, before := withDaySums(t)
	runTool(t, dir, "daysums-drop")
	assert.Zero(t, daySumCount(t))
	assert.Equal(t, before, juneReport(t, true))
}

// --all drops the sums of every community under --dir (rollback before an older version); a directory without
// a store is skipped, not turned into an empty store.
func TestS14_DaySumsDropToolAll(t *testing.T) {
	dir, _ := withDaySums(t)
	noStore := filepath.Join(dir, "te100003", "RC100003")
	require.NoError(t, os.MkdirAll(noStore, 0o700))
	other, err := ebow.OpenStorage("TE100002", "RC100002")
	require.NoError(t, err)
	require.NoError(t, other.PutDaySum("DAY/2026/06/01", []byte{1}))
	other.Close()

	require.NoError(t, execTool(t, "daysums-drop", "--all", "--dir", dir))
	assert.Zero(t, daySumCount(t))
	other, err = ebow.OpenStorage("TE100002", "RC100002")
	require.NoError(t, err)
	defer other.Close()
	_, err = other.GetDaySum("DAY/2026/06/01")
	assert.ErrorIs(t, err, ebow.ErrNotFound)
	entries, err := os.ReadDir(noStore)
	require.NoError(t, err)
	assert.Empty(t, entries, "the directory without a store stays untouched")
}

// A mistyped community, or a directory without a store, is refused; the tool does not create a store for it.
func TestS14_DaySumsDropToolUnknownStore(t *testing.T) {
	dir, _ := withDaySums(t)
	assert.Error(t, execTool(t, "daysums-drop", "--tenant", tenant, "--dir", dir, "--ecId", "RC999999"))
	assert.NoDirExists(t, filepath.Join(dir, strings.ToLower(tenant), "RC999999"))

	empty := filepath.Join(dir, strings.ToLower(tenant), "RC999998")
	require.NoError(t, os.MkdirAll(empty, 0o700))
	assert.Error(t, execTool(t, "daysums-drop", "--tenant", tenant, "--dir", dir, "--ecId", "RC999998"))
	entries, err := os.ReadDir(empty)
	require.NoError(t, err)
	assert.Empty(t, entries)
	assert.Equal(t, 2, daySumCount(t))
}

// Criterion 5: a metering point that arrives later reads 0 from the older day sums and its values where it
// has data.
func TestS14_DaySumsLateMeter(t *testing.T) {
	withDaySums(t)
	late := testsupport.CrMsg(ecId, lateConsumer).Direction(model.CONSUMER_DIRECTION).Energy(june1.AddDate(0, 0, 1), "L1",
		map[model.MeterCodeValue][]float64{model.CODE_CON: values(cons, 96), model.CODE_SHARE: values(share, 96), model.CODE_COVER: values(cover, 96)}).Message()
	importMQTT(t, late)
	require.Equal(t, 1, daySumCount(t), "only 2 June dropped")

	got := juneReport(t, true)
	require.Equal(t, juneReport(t, false), got)
	var r model.ReportResponse
	require.NoError(t, json.Unmarshal([]byte(got), &r))
	lr := r.ParticipantReports[2].Meters[0].Report
	testsupport.InDelta(t, sum(values(cons, 96)), lr.Summary.Consumption)
	assert.Equal(t, 0.0, lr.Intermediate.Consumption[0], "1 June: no data")
	testsupport.InDelta(t, sum(values(cons, 96)), lr.Intermediate.Consumption[1])
}
