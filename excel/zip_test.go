package excel

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xuri/excelize/v2"

	"at.ourproject/energystore/internal/testsupport"
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store/ebow"
)

// zipParts unpacks a workbook with the standard library, as any reader of the file would.
func zipParts(t *testing.T, b []byte) map[string]string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	require.NoError(t, err)
	parts := map[string]string{}
	for _, e := range z.File {
		require.Equal(t, zip.Deflate, e.Method, e.Name)
		r, err := e.Open()
		require.NoError(t, err)
		c, err := io.ReadAll(r) // checks the CRC
		require.NoError(t, err)
		parts[e.Name] = string(c)
	}
	return parts
}

// The export's compressor changes the packing only: every part of the workbook is byte for byte the one of the
// default writer of excelize.
func TestExportZipPartsUnchanged(t *testing.T) {
	db := testsupport.TempStore(t, "TE100001", "RC100001")
	start := time.Date(2026, 10, 24, 0, 0, 0, 0, time.Local)
	end := start.AddDate(0, 0, 2)
	require.NoError(t, db.SetMeta(&model.RawSourceMeta{Id: "cpmeta/0", NumberOfMetering: 1, CounterPoints: []*model.CounterPointMeta{
		{Name: "C0", SourceIdx: 0, Dir: model.CONSUMER_DIRECTION, PeriodStart: "24.10.2026 00:00:00", PeriodEnd: "26.10.2026 23:45:00"}}}))
	var lines []*model.RawSourceLine
	for i := 0; i < 3*96; i++ {
		d := start.AddDate(0, 0, i/96)
		l := model.MakeRawSourceLine(fmt.Sprintf("CP/%s/%.2d/%.2d/00", d.Format("2006/01/02"), i%96/4, i%4*15), 3, 0)
		l.Consumers = []float64{float64(i) / 7, float64(i) / 9, float64(i) / 11}
		l.QoVConsumers = []int{1, i%3 + 1, i % 4}
		lines = append(lines, l)
	}
	require.NoError(t, db.SetLines(lines))

	export := func(f *excelize.File) map[string]string {
		defer f.Close()
		b, err := NewEnergyRunner([]Sheet{&SummarySheet{name: "Summary", excel: f}, &EnergySheet{name: "Energiedaten", excel: f}}).
			run(ebow.IBowStorage(db), f, start, end, &ExportParticipantEnergy{CommunityId: "RC100001", Cps: []ParticipantCp{
				{MeteringPoint: "C0", Name: "Mitglied", Direction: model.CONSUMER_DIRECTION, ActiveSince: start.UnixMilli(), InactiveSince: end.UnixMilli()}}})
		require.NoError(t, err)
		return zipParts(t, b.Bytes())
	}
	want := export(excelize.NewFile())
	require.Greater(t, len(want["xl/worksheets/sheet2.xml"]), 50_000)
	require.Equal(t, want, export(excelize.NewFile().SetZipWriter(newZipWriter)))

	// and the endpoint's function gives a workbook that opens
	b, err := ExportEnergyToExcel(context.Background(), "TE100001", "RC100001", start, end, &ExportParticipantEnergy{CommunityId: "RC100001",
		Cps: []ParticipantCp{{MeteringPoint: "C0", Name: "Mitglied", Direction: model.CONSUMER_DIRECTION, ActiveSince: start.UnixMilli(), InactiveSince: end.UnixMilli()}}})
	require.NoError(t, err)
	f, err := excelize.OpenReader(b)
	require.NoError(t, err)
	defer f.Close()
	require.Equal(t, []string{"Summary", "Energiedaten"}, f.GetSheetList())
}
