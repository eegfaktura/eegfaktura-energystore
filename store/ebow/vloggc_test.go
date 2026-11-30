package ebow

// Tests mit echtem Badger (konzept-energystore-vlog-gc.md, Akzeptanzkriterien). In CI mit dem ganzen
// Paket. Die grosse Datei (1 GB) nur mit VLOGGC_BIG=1.

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Wie cpmeta/0 einer grossen Gemeinschaft: ueber der ValueThreshold von 128 KB, landet im Value Log.
const vlogGCTestValue = 200 << 10

func vlogGCTestConfig(base string) VlogGCConfig {
	cfg := VlogGCConfig{
		Enabled: true, CheckEvery: time.Minute, Window: "00:00-23:59",
		DiscardRatio: 0.5, ProbeRatio: 0.1,
		MinVlogBytes: 1 << 20, MaxBytesPerRun: 100 << 30, BasePath: base,
	}
	if err := cfg.parse(); err != nil {
		panic(err)
	}
	return cfg
}

func vlogGCTestBase(t *testing.T) string {
	base := t.TempDir()
	usePath(t, base)
	return base
}

// fillVlog ueberschreibt einen grossen Schluessel wiederholt, mit Oeffnen und Schliessen dazwischen
// wie im Betrieb: jede Rueckgabe des letzten Pool-Platzes schliesst die Datenbank, das naechste
// Oeffnen beginnt eine neue Value-Log-Datei.
func fillVlog(t *testing.T, tenant, ecId string, cycles, writesPerCycle int) {
	t.Helper()
	val := make([]byte, vlogGCTestValue)
	for c := 0; c < cycles; c++ {
		st, err := OpenStorage(tenant, ecId)
		require.NoError(t, err)
		bdb := st.db.Badger()
		for i := 0; i < writesPerCycle; i++ {
			_, _ = rand.Read(val)
			require.NoError(t, bdb.Update(func(txn *badger.Txn) error { return txn.Set([]byte("cpmeta/0"), val) }))
		}
		st.Close()
	}
}

// flatten erzwingt die Kompaktierung und damit die Verwurfsstatistik. In Prod ist sie laut Diagnose
// vom 11.09.2026 bereits zu 100 % verbucht; der Test stellt denselben Ausgangszustand her.
//
// Badger setzt die Lese-Wasserlinie beim Oeffnen asynchron (readMark.Done in einer Goroutine). Laeuft
// Flatten davor, verwirft die Kompaktierung keine alten Versionen, es entsteht keine Statistik und
// RunValueLogGC meldet ErrNoRewrite. Ein zweites Flatten auf denselben Tabellen findet nichts mehr
// (unterste Ebene erst nach einer Stunde), daher je Versuch ein neuer Wert und eine kurze Pause nach
// dem Oeffnen.
//
// Erfolg heisst: DIESES Flatten hat Statistik geschrieben. "Irgendeine Statistik vorhanden" reicht
// nicht -- schon waehrend fillVlog kompaktiert Badger automatisch (mehr als NumLevelZeroTables
// L0-Tabellen) und verbucht dabei die bis dahin ueberholten Dateien. Verlor Flatten danach das Rennen,
// fehlten die spaeteren Dateien in der Statistik; der Lauf schrieb dann z. B. nur 8 von 12 um.
func flatten(t *testing.T, tenant, ecId string) {
	t.Helper()
	dir := filepath.Join(viper.GetString("persistence.path"), tenant, ecId)
	deadline := time.Now().Add(5 * time.Second)
	for attempt := 0; ; attempt++ {
		before := discardTotal(dir)
		st, err := OpenStorage(tenant, ecId)
		require.NoError(t, err)
		if attempt > 0 {
			time.Sleep(50 * time.Millisecond)
		}
		require.NoError(t, st.db.Badger().Flatten(1))
		st.Close()
		if discardTotal(dir) > before {
			return
		}
		require.True(t, time.Now().Before(deadline), "keine Verwurfsstatistik nach %d Versuchen", attempt+1)
		fillVlog(t, tenant, ecId, 1, 1)
	}
}

// discardTotal summiert die verworfenen Bytes aller Slots der Datei DISCARD (Aufbau wie in
// discardCandidate).
func discardTotal(dir string) (total uint64) {
	buf, _ := os.ReadFile(filepath.Join(dir, "DISCARD"))
	for i := 0; i+16 <= len(buf); i += 16 {
		if binary.BigEndian.Uint64(buf[i:]) == 0 {
			break
		}
		total += binary.BigEndian.Uint64(buf[i+8:])
	}
	return total
}

func refFor(base, tenant, ecId string) vlogRef {
	dir := filepath.Join(base, tenant, ecId)
	b, _, _ := vlogBytes(dir)
	return vlogRef{tenant: tenant, ecId: ecId, dir: dir, vlogBytes: b}
}

func TestVlogGCReclaimsValueLog(t *testing.T) {
	base := vlogGCTestBase(t)
	tenant, ecId := "tegc0001", "ECIDVLOGGC0001"
	fillVlog(t, tenant, ecId, 12, 40) // 12 Dateien zu ~8 MB, wie im Prod-Mittel
	flatten(t, tenant, ecId)

	ref := refFor(base, tenant, ecId)
	info := discardCandidate(ref.dir, 0)
	t.Logf("vorher: %d MB Value Log, Kandidat fid %d Verhaeltnis %.2f", ref.vlogBytes>>20, info.fid, info.ratio)
	require.Greater(t, ref.vlogBytes, int64(50<<20))

	budget := int64(100 << 30)
	started := time.Now()
	res := collectDatabase(context.Background(), vlogGCTestConfig(base), ref, time.Now().Add(time.Hour), &budget)
	elapsed := time.Since(started)

	after, _, _ := vlogBytes(ref.dir)
	require.NoError(t, res.err)
	assert.False(t, res.skipped)
	assert.Greater(t, res.rewrites, 5)
	assert.Less(t, after, ref.vlogBytes/4, "Value Log muss deutlich schrumpfen")
	assert.Greater(t, res.freed, ref.vlogBytes/2)
	t.Logf("nachher: %d MB, %d Umschreibungen, %d MB gelesen, %v gesamt, %v je Aufruf",
		after>>20, res.rewrites, res.read>>20, elapsed.Round(time.Millisecond),
		(elapsed / time.Duration(res.rewrites)).Round(time.Millisecond))
}

// Zeit je Aufruf fuer eine 1-GB-Datei (Dateien aus der Zeit vor der Rotation, 862 davon in Prod).
func TestVlogGCBigFile(t *testing.T) {
	if os.Getenv("VLOGGC_BIG") == "" {
		t.Skip("VLOGGC_BIG=1 setzen: schreibt rund 1 GB")
	}
	base := vlogGCTestBase(t)
	tenant, ecId := "tegc0002", "ECIDVLOGGC0002"
	fillVlog(t, tenant, ecId, 1, 5000) // eine Datei um 1 GB
	// Danach weitere Sitzungen: die grosse Datei ist nicht mehr die aktuelle, und mit mehr als
	// NumLevelZeroTables (4) L0-Tabellen kompaktiert Badger -- sonst findet Flatten nichts.
	fillVlog(t, tenant, ecId, 8, 5)
	flatten(t, tenant, ecId)

	ref := refFor(base, tenant, ecId)
	cand := discardCandidate(ref.dir, 0)
	t.Logf("Kandidat fid %d, %d MB, Verhaeltnis %.2f", cand.fid, cand.size>>20, cand.ratio)

	st, err := OpenStorage(tenant, ecId)
	require.NoError(t, err)
	defer st.Close()
	started := time.Now()
	require.NoError(t, st.db.Badger().RunValueLogGC(0.5))
	t.Logf("ein Aufruf auf %d MB: %v", cand.size>>20, time.Since(started).Round(time.Millisecond))
}

// Ein offener Iterator (z. B. ein laufender Export) schiebt das Loeschen umgeschriebener Dateien auf.
func TestVlogGCDeferredWithOpenIterator(t *testing.T) {
	base := vlogGCTestBase(t)
	tenant, ecId := "tegc0003", "ECIDVLOGGC0003"
	fillVlog(t, tenant, ecId, 8, 40)
	flatten(t, tenant, ecId)
	ref := refFor(base, tenant, ecId)

	st, err := OpenStorage(tenant, ecId) // haelt die Datenbank offen wie ein Export
	require.NoError(t, err)
	txn := st.db.Badger().NewTransaction(false)
	it := txn.NewIterator(badger.DefaultIteratorOptions)

	budget := int64(100 << 30)
	res := collectDatabase(context.Background(), vlogGCTestConfig(base), ref, time.Now().Add(time.Hour), &budget)
	require.NoError(t, res.err)
	assert.Greater(t, res.rewrites, 0)
	// Nicht exakt gleich: das Oeffnen beginnt eine neue aktuelle Datei, die vorige zaehlt wieder mit.
	during, _, _ := vlogBytes(ref.dir)
	assert.Greater(t, during, ref.vlogBytes*3/4, "bei offenem Iterator bleiben die Dateien liegen")

	it.Close()
	txn.Discard()
	afterIter, _, _ := vlogBytes(ref.dir)
	assert.Less(t, afterIter, ref.vlogBytes/4, "nach dem Schliessen des Iterators werden sie geloescht")
	st.Close()
}

// Gleiche ecId unter zwei Tenants: der Pool ist nach Tenant UND ecId geschluesselt und liefert die
// Datenbank des angefragten Tenants -- der Lauf bearbeitet sie, die des anderen bleibt unberuehrt.
func TestVlogGCDirectoryCheck(t *testing.T) {
	base := vlogGCTestBase(t)
	ecId := "ECIDVLOGGC0004"
	fillVlog(t, "tegcaaaa", ecId, 3, 40) // Pool-Eintrag fuer tegcaaaa/ecId
	fillVlog(t, "tegcbbbb", ecId, 8, 40) // Pool-Eintrag fuer tegcbbbb/ecId, genug Altdaten zum Aufraeumen
	flatten(t, "tegcbbbb", ecId)

	otherBefore, _, _ := vlogBytes(filepath.Join(base, "tegcaaaa", ecId))
	ref := refFor(base, "tegcbbbb", ecId)
	budget := int64(100 << 30)
	res := collectDatabase(context.Background(), vlogGCTestConfig(base), ref, time.Now().Add(time.Hour), &budget)
	require.NoError(t, res.err)
	assert.False(t, res.skipped)
	assert.Greater(t, res.rewrites, 0)
	otherAfter, _, _ := vlogBytes(filepath.Join(base, "tegcaaaa", ecId))
	assert.Equal(t, otherBefore, otherAfter, "die Datenbank des anderen Tenants darf nicht angefasst werden")
}

// Liefert der Pool ein anderes Verzeichnis als das aufgezaehlte (hier: Tenant-Verzeichnis in
// Grossbuchstaben, der Pool oeffnet klein geschrieben), wird uebersprungen statt fremd aufgeraeumt.
func TestVlogGCSkipsWhenPoolOpensOtherDir(t *testing.T) {
	base := vlogGCTestBase(t)
	ecId := "ECIDVLOGGC0007"
	st, err := OpenStorageTest("TEGCEEEE", ecId, base) // am Pool vorbei, Verzeichnis in Grossbuchstaben
	require.NoError(t, err)
	require.NoError(t, st.db.Badger().Update(func(txn *badger.Txn) error {
		return txn.Set([]byte("cpmeta/0"), make([]byte, vlogGCTestValue))
	}))
	st.CloseTestDriver()

	ref := refFor(base, "TEGCEEEE", ecId)
	budget := int64(100 << 30)
	res := collectDatabase(context.Background(), vlogGCTestConfig(base), ref, time.Now().Add(time.Hour), &budget)
	assert.True(t, res.skipped)
	assert.Equal(t, 0, res.rewrites)
}

// Mehrfach vergebene ecId: der Lauf legt nie selbst einen Pool-Eintrag an.
func TestVlogGCSharedEcIdNeverPinsPool(t *testing.T) {
	base := vlogGCTestBase(t)
	// own pool: the OpenStorage at the end leaves an entry, and the next run (-count>1) found it at the start
	// (energystore 261130-mm2)
	prev := connectionPool
	connectionPool = NewPool(20)
	t.Cleanup(func() {
		connectionPool.Close()
		connectionPool = prev
	})
	ecId := "ECIDVLOGGC0005"
	for _, tenant := range []string{"tegccccc", "tegcdddd"} {
		st, err := OpenStorageTest(tenant, ecId, base)
		require.NoError(t, err)
		require.NoError(t, st.db.Badger().Update(func(txn *badger.Txn) error {
			return txn.Set([]byte("cpmeta/0"), make([]byte, vlogGCTestValue))
		}))
		st.CloseTestDriver()
	}
	refs, err := enumerateVlogDBs(base)
	require.NoError(t, err)
	require.Len(t, refs, 2)
	budget := int64(100 << 30)
	for _, ref := range refs {
		assert.True(t, ref.sharedEcId)
		res := collectDatabase(context.Background(), vlogGCTestConfig(base), ref, time.Now().Add(time.Hour), &budget)
		assert.True(t, res.skipped, ref.dir)
	}
	exists, _ := connectionPool.holdsEntry(ecId, "tegccccc")
	assert.False(t, exists, "der Lauf darf keinen Pool-Eintrag anlegen")

	// Haelt der Pool die ecId bereits unter einem der Tenants, wird genau dieser bearbeitet.
	st, err := OpenStorage("tegccccc", ecId)
	require.NoError(t, err)
	st.Close()
	for _, ref := range refs {
		res := collectDatabase(context.Background(), vlogGCTestConfig(base), ref, time.Now().Add(time.Hour), &budget)
		assert.Equal(t, ref.tenant != "tegccccc", res.skipped, ref.dir)
	}
}

func TestVlogGCStopsOnCancel(t *testing.T) {
	base := vlogGCTestBase(t)
	tenant, ecId := "tegc0006", "ECIDVLOGGC0006"
	fillVlog(t, tenant, ecId, 4, 40)
	flatten(t, tenant, ecId)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	budget := int64(100 << 30)
	res := collectDatabase(ctx, vlogGCTestConfig(base), refFor(base, tenant, ecId), time.Now().Add(time.Hour), &budget)
	assert.Equal(t, 0, res.rewrites)
}

func TestVlogGCBudget(t *testing.T) {
	base := vlogGCTestBase(t)
	tenant, ecId := "tegc0007", "ECIDVLOGGC0007"
	fillVlog(t, tenant, ecId, 10, 40)
	flatten(t, tenant, ecId)
	budget := int64(1) // erschoepft nach dem ersten Aufruf
	res := collectDatabase(context.Background(), vlogGCTestConfig(base), refFor(base, tenant, ecId), time.Now().Add(time.Hour), &budget)
	assert.Equal(t, 1, res.rewrites)
	assert.LessOrEqual(t, budget, int64(0))
}

// Ganzer Lauf: nur Datenbanken ueber minVlog, eine Summenzeile, keine Fehler.
func TestVlogGCRun(t *testing.T) {
	base := vlogGCTestBase(t)
	fillVlog(t, "tegc0008", "ECIDVLOGGC0008", 6, 40)
	flatten(t, "tegc0008", "ECIDVLOGGC0008")
	fillVlog(t, "tegc0009", "ECIDVLOGGC0009", 1, 1) // klein, unter minVlog
	before := refFor(base, "tegc0008", "ECIDVLOGGC0008").vlogBytes

	cfg := vlogGCTestConfig(base)
	cfg.MinVlogBytes = 8 << 20
	runVlogGC(context.Background(), cfg, time.Now().Add(time.Hour))
	after := refFor(base, "tegc0008", "ECIDVLOGGC0008").vlogBytes
	assert.Less(t, after, before/4)
}

// Endet der Lauf in der letzten Datenbank am Budget, muss die Summenzeile das sagen (in Dev
// meldete sie nach einem Neustart mitten im Lauf "alle Datenbanken bearbeitet").
func TestVlogGCRunReportsStopInLastDatabase(t *testing.T) {
	base := vlogGCTestBase(t)
	fillVlog(t, "tegc0010", "ECIDVLOGGC0010", 6, 40)
	flatten(t, "tegc0010", "ECIDVLOGGC0010")
	cfg := vlogGCTestConfig(base)
	cfg.MaxBytesPerRun = 1
	assert.Equal(t, "Budget je Lauf erreicht", runVlogGC(context.Background(), cfg, time.Now().Add(time.Hour)))
}

// Die hoechste Datei zaehlt nur bei offener Datenbank nicht (vorbelegt auf 2 GiB); bei
// geschlossener enthaelt sie Daten. In Dev blieb sonst eine Datenbank mit 280 MB in ihrer
// letzten Datei unter minVlog.
func TestVlogGCSizeCountsClosedNewestFile(t *testing.T) {
	base := vlogGCTestBase(t)
	tenant, ecId := "tegc0011", "ECIDVLOGGC0011"
	fillVlog(t, tenant, ecId, 1, 40) // eine Sitzung: alle Daten in der hoechsten Datei
	dir := filepath.Join(base, tenant, ecId)
	closed, _, _ := vlogBytes(dir)
	assert.Greater(t, closed, int64(5<<20), "geschlossen: die hoechste Datei zaehlt mit")

	st, err := OpenStorage(tenant, ecId) // Oeffnen legt eine neue, vorbelegte Datei an
	require.NoError(t, err)
	open, _, _ := vlogBytes(dir)
	st.Close()
	assert.InDelta(t, closed, open, float64(1<<20), "offen: die vorbelegte Datei zaehlt nicht")
}

// Der Probelauf oeffnet keine Datenbank und aendert keine Datei, sagt aber dieselbe Arbeit voraus,
// die der echte Lauf danach tut.
func TestVlogGCDryRunChangesNothing(t *testing.T) {
	base := vlogGCTestBase(t)
	tenant, ecId := "tegc0012", "ECIDVLOGGC0012"
	fillVlog(t, tenant, ecId, 12, 40)
	flatten(t, tenant, ecId)
	ref := refFor(base, tenant, ecId)

	snapshot := func() map[string]int64 {
		files := map[string]int64{}
		require.NoError(t, filepath.Walk(ref.dir, func(p string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() {
				files[filepath.Base(p)] = fi.Size()
			}
			return err
		}))
		return files
	}
	before := snapshot()

	cfg := vlogGCTestConfig(base)
	cfg.DryRun = true
	budget := int64(100 << 30)
	dry := collectDatabase(context.Background(), cfg, ref, time.Now().Add(time.Hour), &budget)
	require.NoError(t, dry.err)
	assert.Equal(t, before, snapshot(), "der Probelauf darf nichts aendern")
	assert.Greater(t, dry.rewrites, 5)
	assert.Greater(t, dry.freed, ref.vlogBytes/2)

	cfg.DryRun = false
	budget = int64(100 << 30)
	real := collectDatabase(context.Background(), cfg, ref, time.Now().Add(time.Hour), &budget)
	require.NoError(t, real.err)
	t.Logf("Probelauf: %d Umschreibungen, %d MB frei; echt: %d Umschreibungen, %d MB frei",
		dry.rewrites, dry.freed>>20, real.rewrites, real.freed>>20)
	assert.InDelta(t, real.rewrites, dry.rewrites, 1)
	assert.InDelta(t, real.freed, dry.freed, float64(real.freed)/5)
}

// Probelauf mit Budget: er zaehlt es herunter wie der echte Lauf und haelt an derselben Stelle.
func TestVlogGCDryRunBudget(t *testing.T) {
	base := vlogGCTestBase(t)
	tenant, ecId := "tegc0013", "ECIDVLOGGC0013"
	fillVlog(t, tenant, ecId, 10, 40)
	flatten(t, tenant, ecId)
	cfg := vlogGCTestConfig(base)
	cfg.DryRun = true
	budget := int64(1)
	res := collectDatabase(context.Background(), cfg, refFor(base, tenant, ecId), time.Now().Add(time.Hour), &budget)
	assert.Equal(t, 1, res.rewrites)
	assert.LessOrEqual(t, budget, int64(0))
}

func TestVlogGCDisabledStartsNothing(t *testing.T) {
	wait := StartVlogGC(context.Background(), VlogGCConfig{Enabled: false})
	done := make(chan struct{})
	go func() { wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wait blockiert, obwohl ausgeschaltet")
	}
}

func TestVlogGCStartStopsOnCancel(t *testing.T) {
	cfg := vlogGCTestConfig(vlogGCTestBase(t))
	cfg.Window = "03:00-03:01" // praktisch nie offen: der Test prueft nur das Beenden
	require.NoError(t, cfg.parse())
	ctx, cancel := context.WithCancel(context.Background())
	wait := StartVlogGC(ctx, cfg)
	cancel()
	done := make(chan struct{})
	go func() { wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Hintergrundlauf endet nicht nach cancel")
	}
}

func TestVlogGCConfigDefaultsOff(t *testing.T) {
	cfg, err := ReadVlogGCConfig()
	require.NoError(t, err)
	assert.False(t, cfg.Enabled)
	assert.Equal(t, "02:00-04:30", cfg.Window)
	assert.Equal(t, 0.5, cfg.DiscardRatio)
	assert.Equal(t, int64(100<<20), cfg.MinVlogBytes)
	assert.Equal(t, int64(50<<30), cfg.MaxBytesPerRun)
	assert.False(t, cfg.DryRun)

	for _, w := range []string{"02:00", "25:00-03:00", "02:00-02:00", "a-b"} {
		c := VlogGCConfig{Window: w, CheckEvery: time.Minute, DiscardRatio: 0.5, ProbeRatio: 0.1}
		assert.Error(t, c.parse(), w)
	}
}

// Fenster in Europe/Vienna, unabhaengig von der Zeitzone des Containers (Eingaben in UTC).
func TestVlogGCWindow(t *testing.T) {
	night := VlogGCConfig{Window: "02:00-04:30", CheckEvery: time.Minute, DiscardRatio: 0.5, ProbeRatio: 0.1}
	require.NoError(t, night.parse())
	cross := VlogGCConfig{Window: "23:00-01:00", CheckEvery: time.Minute, DiscardRatio: 0.5, ProbeRatio: 0.1}
	require.NoError(t, cross.parse())

	utc := func(s string) time.Time {
		tm, err := time.Parse("2006-01-02 15:04", s)
		require.NoError(t, err)
		return tm
	}
	tests := []struct {
		cfg     VlogGCConfig
		now     string // UTC
		in      bool
		day     string
		comment string
	}{
		{night, "2026-07-01 00:30", true, "2026-07-01", "02:30 Sommerzeit"},
		{night, "2026-07-01 02:29", true, "2026-07-01", "04:29 Sommerzeit"},
		{night, "2026-07-01 02:31", false, "", "04:31 Sommerzeit"},
		{night, "2026-07-01 02:00", true, "2026-07-01", "04:00 Sommerzeit -- in UTC laege das Fenster woanders"},
		{night, "2026-01-15 01:00", true, "2026-01-15", "02:00 Winterzeit"},
		{night, "2026-01-15 03:31", false, "", "04:31 Winterzeit"},
		{night, "2026-03-29 00:30", false, "", "Umstellung Sommerzeit: 01:30, 02:00 gibt es nicht"},
		{night, "2026-03-29 01:30", true, "2026-03-29", "Umstellung Sommerzeit: 03:30"},
		// Die Stunde 02:00-03:00 gibt es zweimal; time.Date nimmt die zweite. Der Lauf beginnt an
		// diesem einen Tag also eine Stunde spaeter -- unkritisch, aber hier festgehalten.
		{night, "2026-10-25 00:30", false, "", "Umstellung Winterzeit: erste 02:30, Fenster beginnt mit der zweiten"},
		{night, "2026-10-25 01:30", true, "2026-10-25", "Umstellung Winterzeit: zweite 02:30"},
		{night, "2026-10-25 03:31", false, "", "Umstellung Winterzeit: 04:31"},
		{cross, "2026-07-01 22:30", true, "2026-07-01", "00:30 am Folgetag, Fenster begann am 01.07."},
		{cross, "2026-07-01 21:30", true, "2026-07-01", "23:30"},
		{cross, "2026-07-01 23:30", false, "", "01:30"},
	}
	for _, tt := range tests {
		in, _, day := tt.cfg.window(utc(tt.now))
		assert.Equal(t, tt.in, in, fmt.Sprintf("%s (%s)", tt.now, tt.comment))
		assert.Equal(t, tt.day, day, fmt.Sprintf("%s (%s)", tt.now, tt.comment))
	}
}
