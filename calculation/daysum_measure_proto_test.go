package calculation

// Measurement of the day-sum prototype. Heavy (builds a synthetic store of up to ~1 GB), therefore only with
// the flag:  go test ./calculation/ -run TestProtoDaySums -proto-daysum -v -timeout 60m
// Store directory: $PROTO_STORE_DIR, otherwise ../proto-store (next to the package, on disk; not t.TempDir,
// which is tmpfs in the WSL test container). The store is deleted at the end.

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"

	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store"
	"at.ourproject/energystore/store/ebow"
)

var protoDaySum = flag.Bool("proto-daysum", false, "run the day-sum prototype measurement")

const protoReps = 5

func protoRequest(kind string, nCons, nProd int) []model.ParticipantReport {
	from := time.Date(2023, 1, 1, 0, 0, 0, 0, time.Local).UnixMilli()
	until := time.Date(2030, 12, 31, 0, 0, 0, 0, time.Local).UnixMilli()
	meter := func(name string) *model.MeterReport {
		m := &model.MeterReport{MeterId: name, From: from, Until: until}
		switch name {
		case consumerName(protoUntilIdx):
			m.Until = protoUntilDay.UnixMilli()
		case consumerName(protoJoinIdx):
			m.From = protoJoinDay.UnixMilli()
		}
		return m
	}
	one := func(name string) []model.ParticipantReport {
		return []model.ParticipantReport{{ParticipantId: "P-" + name, Meters: []*model.MeterReport{meter(name)}}}
	}
	switch kind {
	case "single":
		return one(consumerName(0))
	case "until":
		return one(consumerName(protoUntilIdx))
	}
	var all []model.ParticipantReport
	for i := 0; i < nCons; i++ {
		all = append(all, one(consumerName(i))...)
	}
	for i := 0; i < nProd; i++ {
		all = append(all, one(producerName(i))...)
	}
	return all
}

type protoPeriod struct {
	code         string
	year, segnum int
}

func (p protoPeriod) String() string { return fmt.Sprintf("%s%d/%d", p.code, p.segnum, p.year) }

func protoPeriods() []protoPeriod {
	ps := []protoPeriod{{"Y", protoYear, 0}, {"Y", protoYear - 1, 0}, {"YH", protoYear, 1}, {"YH", protoYear, 2}}
	for q := 1; q <= 4; q++ {
		ps = append(ps, protoPeriod{"YQ", protoYear, q})
	}
	for m := 1; m <= 12; m++ {
		ps = append(ps, protoPeriod{"YM", protoYear, m})
	}
	return ps
}

func median(ds []time.Duration) time.Duration {
	s := slices.Clone(ds)
	slices.Sort(s)
	return s[len(s)/2]
}

func TestProtoDaySums(t *testing.T) {
	if !*protoDaySum {
		t.Skip("prototype measurement: run with -proto-daysum")
	}
	for _, sz := range []struct {
		name       string
		cons, prod int
	}{{"tiny", 12, 3}, {"viere", 800, 330}, {"medium", 300, 30}} {
		t.Run(sz.name, func(t *testing.T) { runProto(t, sz.name, sz.cons, sz.prod) })
	}
}

func runProto(t *testing.T, name string, nCons, nProd int) {
	base := os.Getenv("PROTO_STORE_DIR")
	if base == "" {
		base = filepath.Join("..", "proto-store")
	}
	base, _ = filepath.Abs(filepath.Join(base, name))
	_ = os.RemoveAll(base)
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	oldPath := viper.GetString("persistence.path")
	viper.Set("persistence.path", base)
	t.Cleanup(func() { viper.Set("persistence.path", oldPath) })
	dbDir := filepath.Join(base, strings.ToLower(protoTenant), protoEcId)

	var table []string
	note := func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		table = append(table, line)
		t.Log(line)
	}
	defer func() {
		t.Logf("=== RESULT %s (%d consumers, %d producers)\n%s", name, nCons, nProd, strings.Join(table, "\n"))
	}()

	t0 := time.Now()
	rows, err := buildProtoStore(nCons, nProd)
	if err != nil {
		t.Fatal(err)
	}
	sst, vlog, other := dirSize(dbDir)
	note("store built: %d rows in %v; size sst=%.1f MB vlog=%.1f MB other=%.1f MB", rows, time.Since(t0).Round(time.Second),
		float64(sst)/1e6, float64(vlog)/1e6, float64(other)/1e6)

	report := func(kind string, p protoPeriod) []byte {
		resp, err := EnergyReportV2(protoTenant, protoEcId, protoRequest(kind, nCons, nProd), p.year, p.segnum, p.code)
		if err != nil {
			t.Fatalf("%s %s: %v", kind, p, err)
		}
		b, err := json.Marshal(resp)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	measure := func(label string, n int, prep func(), f func()) time.Duration {
		var ds []time.Duration
		for i := 0; i < n; i++ {
			if prep != nil {
				prep()
			}
			s := time.Now()
			f()
			ds = append(ds, time.Since(s))
		}
		m := median(ds)
		note("%-44s median %8.3f s  (n=%d, min %.3f, max %.3f)", label, m.Seconds(), n, slices.Min(ds).Seconds(), slices.Max(ds).Seconds())
		return m
	}
	withDb := func(f func(db *ebow.BowStorage) error) {
		db, err := ebow.OpenStorage(protoTenant, protoEcId)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := f(db); err != nil {
			t.Fatal(err)
		}
	}
	drop := func() { withDb(func(db *ebow.BowStorage) error { return db.DropDaySums() }) }
	Y, YM5, empty := protoPeriod{"Y", protoYear, 0}, protoPeriod{"YM", protoYear, 5}, protoPeriod{"Y", protoYear - 1, 0}

	// 1. today
	measure("1 today  Y  single (fixed cost: Y 2024, no rows)", protoReps, nil, func() { report("single", empty) })
	measure("1 today  Y  single", protoReps, nil, func() { report("single", Y) })
	measure("1 today  Y  all meters", protoReps, nil, func() { report("all", Y) })
	measure("1 today  YM single (May)", protoReps, nil, func() { report("single", YM5) })
	ref := map[string][]byte{}
	for _, kind := range []string{"single", "until", "all"} {
		for _, p := range protoPeriods() {
			ref[kind+" "+p.String()] = report(kind, p)
		}
	}

	restore := useDaySums()
	defer restore()

	// 2. first fetch; size after the first fill (before any drop leaves garbage)
	first := report("single", Y)
	note("2 first fetch stats: stored=%d cached=%d unlocked=%d; bit-identical to today: %v",
		protoLast.stored, protoLast.cached, protoLast.unlocked, bytes.Equal(first, ref["single "+Y.String()]))
	sst2, vlog2, other2 := dirSize(dbDir)
	var entryBytes, entries int
	withDb(func(db *ebow.BowStorage) error {
		m, err := db.GetDaySums(fmt.Sprintf("DAY/%d/", protoYear))
		for _, v := range m {
			entryBytes += len(v)
			entries++
		}
		return err
	})
	note("6 size with day sums: sst=%.1f MB (+%.2f MB) vlog=%.1f MB other=%.1f MB; %d entries, %.0f bytes each (uncompressed)",
		float64(sst2)/1e6, float64(sst2-sst)/1e6, float64(vlog2)/1e6, float64(other2)/1e6, entries, float64(entryBytes)/float64(max(entries, 1)))

	measure("2 first    Y  single (with hour values)", protoReps, drop, func() { report("single", Y) })
	protoWithHours = false
	measure("2 first    Y  single (without hour values)", protoReps, drop, func() { report("single", Y) })
	protoWithHours = true
	measure("2 first    YM single (May)", protoReps, drop, func() { report("single", YM5) })

	// 3. follow-up
	drop()
	report("single", Y)
	measure("3 follow   Y  single", protoReps, nil, func() { report("single", Y) })
	note("3 follow-up stats: stored=%d cached=%d unlocked=%d", protoLast.stored, protoLast.cached, protoLast.unlocked)
	measure("3 follow   Y  all meters", protoReps, nil, func() { report("all", Y) })
	measure("3 follow   YM single (May)", protoReps, nil, func() { report("single", YM5) })

	// 4. bit-identical: every request kind and period, from the day sums against the rows
	var diffs []string
	for _, kind := range []string{"single", "until", "all"} {
		for _, p := range protoPeriods() {
			if got := report(kind, p); !bytes.Equal(got, ref[kind+" "+p.String()]) {
				diffs = append(diffs, kind+" "+p.String()+": "+firstDiff(got, ref[kind+" "+p.String()]))
			}
		}
	}
	note("4 bit-identical (%d reports: single/until/all × %d periods): %d differences %v",
		3*len(protoPeriods()), len(protoPeriods()), len(diffs), diffs)

	// 5. discard: a correction of one day through SetLines, the next report computes only that day
	correct := func() {
		withDb(func(db *ebow.BowStorage) error {
			defer db.LockWrites()()
			it := db.GetLinePrefix("CP/2025/09/10/")
			var lines []*model.RawSourceLine
			var l model.RawSourceLine
			for it.Next(&l) {
				c := l.Copy(0)
				c.QoVConsumers, c.QoVProducers = slices.Clone(l.QoVConsumers), slices.Clone(l.QoVProducers)
				lines = append(lines, &c)
			}
			it.Close()
			lines[48].Consumers[0] = round6(lines[48].Consumers[0] + 0.000111)
			return db.SetLinesDiscardDaySums(lines)
		})
	}
	var stats []protoStats
	measure("5 discard  Y  single (one day recomputed)", protoReps, correct, func() { report("single", Y); stats = append(stats, protoLast) })
	daySums := report("single", Y)
	restore()
	rowsNow := report("single", Y)
	note("5 discard stats %v; bit-identical to today after the corrections: %v", stats, bytes.Equal(daySums, rowsNow))

	// fixed cost again, long after the build (right after it Badger may still compact the new tables)
	measure("1 today  fixed cost again at the end (Y 2024)", protoReps, nil, func() { report("single", empty) })

	// 7. stage 2: /summary Y from the rows against the hour values of the day entries
	var today *store.ReportData
	measure("7 today  summary Y", protoReps, nil, func() {
		r, err := EnergySummary(protoTenant, protoEcId, protoYear, 0, "Y")
		if err != nil {
			t.Fatal(err)
		}
		today = r.([]interface{})[0].(*store.ReportData)
	})
	var fromHours store.ReportData
	measure("7 hours  summary Y (365 day entries)", protoReps, nil, func() {
		fromHours = store.ReportData{}
		withDb(func(db *ebow.BowStorage) error {
			m, err := db.GetDaySums(fmt.Sprintf("DAY/%d/", protoYear))
			for _, k := range slices.Sorted(maps.Keys(m)) {
				d, err := decodeDaySum(m[k])
				if err != nil {
					return err
				}
				for h := 0; h < len(d.hours)/4; h++ {
					fromHours.Consumed += d.hours[4*h]
					fromHours.Allocated += d.hours[4*h+1]
					fromHours.Distributed += d.hours[4*h+2]
					fromHours.Produced += d.hours[4*h+3]
				}
			}
			return err
		})
	})
	note("7 deviation hours-today kWh: consumed %.3g (of %.3f) allocated %.3g distributed %.3g produced %.3g (of %.3f)",
		fromHours.Consumed-today.Consumed, today.Consumed, fromHours.Allocated-today.Allocated,
		fromHours.Distributed-today.Distributed, fromHours.Produced-today.Produced, today.Produced)
	note("7 max relative deviation %.3g", math.Max(math.Abs(fromHours.Consumed/today.Consumed-1), math.Abs(fromHours.Produced/today.Produced-1)))
}

// firstDiff describes where two JSON documents first differ.
func firstDiff(a, b []byte) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	lo, hi := max(i-80, 0), i+40
	return fmt.Sprintf("len %d/%d at %d: …%s… vs …%s…", len(a), len(b), i, a[lo:min(hi, len(a))], b[lo:min(hi, len(b))])
}
