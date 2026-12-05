package ebow

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	testEcId = "ECID123456TEST"
	testRc   = "TE999999"
)

// testPool is a pool of its own on a temporary persistence path: the pool tests do not share the process-wide
// pool, so none depends on what another left in it or on the order of the tests.
func testPool(t *testing.T) *Pool {
	t.Helper()
	vlogGCTestBase(t)
	p := NewPool(20)
	t.Cleanup(p.Close)
	return p
}

// TestTenantIsolation sichert ab, dass zwei Mandanten mit DERSELBEN ecId getrennte
// Pool-Objekte bekommen. Vorher war der Pool allein nach ecId geschluesselt, der zweite
// Mandant bekam die DB des ersten (unter dessen Verzeichnis) zurueck.
func TestTenantIsolation(t *testing.T) {
	p := testPool(t)
	const ecId = "SHAREDECID01"
	const tenantA = "TE000011"
	const tenantB = "TE000022"

	dbA := p.Get(tenantA, ecId)
	assert.NotNil(t, dbA)
	dbB := p.Get(tenantB, ecId)
	assert.NotNil(t, dbB)

	objA, _ := p.lookup(tenantA, ecId)
	objB, _ := p.lookup(tenantB, ecId)
	assert.NotNil(t, objA)
	assert.NotNil(t, objB)
	// Getrennte Pool-Objekte, jeweils unter dem eigenen Mandanten.
	assert.NotSame(t, objA, objB)
	// Pool-Objekt haelt den Mandanten klein, wie der Dateipfad basePath/<tenant>/<ecId>.
	assert.Equal(t, strings.ToLower(tenantA), objA.tenant)
	assert.Equal(t, strings.ToLower(tenantB), objB.tenant)
	assert.NotEqual(t, poolKey(tenantA, ecId), poolKey(tenantB, ecId))

	p.Put(tenantA, ecId, dbA)
	p.Put(tenantB, ecId, dbB)
}

// TestOpenStorageRejectsInvalidIds sichert ab, dass Werte mit Pfad-Metazeichen abgelehnt
// werden, bevor sie in filepath.Join geraten.
func TestOpenStorageRejectsInvalidIds(t *testing.T) {
	bad := []struct{ tenant, ecId string }{
		{"TE100200", "../../etc"},
		{"TE100200", "a/b"},
		{"..", "AT00999900000TC100200000000000002"},
		{"TE100200", ""},
		{"", "AT00999900000TC100200000000000002"},
	}
	for _, c := range bad {
		s, err := OpenStorage(c.tenant, c.ecId)
		assert.Error(t, err, "tenant=%q ecId=%q sollte abgelehnt werden", c.tenant, c.ecId)
		assert.Nil(t, s)
	}
}

func TestPutEmptyDbObj(t *testing.T) {
	p := testPool(t)
	p.Put("TE999998", testEcId, nil)

	_, ok := p.lookup("TE999998", testEcId)
	assert.False(t, ok)
}

func TestOpenObject(t *testing.T) {
	p := testPool(t)
	db := p.Get(testRc, testEcId)
	assert.NotNil(t, db)

	dbObj, _ := p.lookup(testRc, testEcId)
	assert.Equal(t, 19, dbObj.available())

	p.Put(testRc, testEcId, db)
	assert.Nil(t, db.Db)
	assert.Equal(t, 20, dbObj.available())
	dbObj.mu.Lock()
	assert.Nil(t, dbObj.db, "letzte Rueckgabe schliesst die DB")
	dbObj.mu.Unlock()
}

// TestOpenMaxObject: das 21. Get wartet, bis ein Handle zurueckkommt.
func TestOpenMaxObject(t *testing.T) {
	p := testPool(t)
	var db [20]*DbObject
	for i := range db {
		db[i] = p.Get(testRc, testEcId)
		assert.NotNil(t, db[i].Db)
	}
	dbObj, _ := p.lookup(testRc, testEcId)
	assert.Equal(t, 0, dbObj.available())

	got := make(chan *DbObject)
	go func() { got <- p.Get(testRc, testEcId) }()

	select {
	case <-got:
		t.Fatal("Get darf bei ausgeschoepftem Pool nicht zurueckkommen")
	case <-time.After(100 * time.Millisecond):
	}

	p.Put(testRc, testEcId, db[0])
	var extra *DbObject
	select {
	case extra = <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("wartendes Get bekam das zurueckgegebene Handle nicht")
	}
	assert.NotNil(t, extra.Db)
	assert.False(t, extra.Db.Badger().IsClosed())

	for i := 1; i < 20; i++ {
		p.Put(testRc, testEcId, db[i])
	}
	p.Put(testRc, testEcId, extra)
	assert.Equal(t, 20, dbObj.available())
}

// TestPutTwiceIsIgnored: ein zweites Put desselben Handles zaehlt nicht doppelt.
func TestPutTwiceIsIgnored(t *testing.T) {
	p := testPool(t)
	a := p.Get(testRc, testEcId)
	b := p.Get(testRc, testEcId)
	p.Put(testRc, testEcId, a)
	p.Put(testRc, testEcId, a)

	dbObj, _ := p.lookup(testRc, testEcId)
	assert.Equal(t, 19, dbObj.available())
	assert.False(t, b.Db.Badger().IsClosed(), "doppeltes Put darf die DB eines anderen Nutzers nicht schliessen")
	p.Put(testRc, testEcId, b)
}

// TestPoolConcurrentGetPut stellt das Muster GC gegen Import nach: mehrere Goroutinen holen und
// geben Handles derselben DB und anderer Mandanten zurueck, die DB wird dabei laufend geschlossen
// und wieder geoeffnet. Kein ausgegebenes Handle darf auf eine geschlossene DB zeigen; mit -race
// darf es keine Data Race geben (frueher: Map ohne gemeinsame Sperre, Schliessen ausserhalb von mu).
func TestPoolConcurrentGetPut(t *testing.T) {
	p := testPool(t)
	tenants := []string{"TE000101", "TE000102", "TE000103"}
	const workers = 8
	const rounds = 40

	var wg sync.WaitGroup
	errs := make(chan string, workers*rounds)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			tenant := tenants[w%len(tenants)]
			for r := 0; r < rounds; r++ {
				obj := p.Get(tenant, testEcId)
				if obj == nil || obj.Db == nil {
					errs <- "Get lieferte kein Handle"
					continue
				}
				if obj.Db.Badger().IsClosed() {
					errs <- "Get lieferte eine geschlossene DB"
				}
				p.Put(tenant, testEcId, obj)
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	for _, tenant := range tenants {
		dbObj, ok := p.lookup(tenant, testEcId)
		if assert.True(t, ok) {
			assert.Equal(t, 20, dbObj.available())
		}
	}
}

// TestPoolCloseWakesWaitersAndRefusesGet: nach Close bekommt ein wartendes Get nil statt zu
// haengen, und ein spaeteres Get oeffnet keine DB mehr; ausgegebene Handles lassen sich noch
// zurueckgeben.
func TestPoolCloseWakesWaitersAndRefusesGet(t *testing.T) {
	vlogGCTestBase(t)
	p := NewPool(1)
	held := p.Get(testRc, testEcId)
	assert.NotNil(t, held)

	got := make(chan *DbObject)
	go func() { got <- p.Get(testRc, testEcId) }()
	awaitWaiting(t, p, 1)

	p.Close()
	select {
	case o := <-got:
		assert.Nil(t, o)
	case <-time.After(2 * time.Second):
		t.Fatal("wartendes Get haengt nach Close")
	}
	assert.Nil(t, p.Get(testRc, testEcId))
	assert.Nil(t, p.Get(testRc, "OTHERECID01"), "auch fuer eine neue ecId kein Oeffnen nach Close")
	p.Put(testRc, testEcId, held)
}

// TestFailedOpenWakesNextWaiter: schlaegt das Oeffnen fuer einen geweckten Get fehl, muss er
// den naechsten Wartenden wecken, sonst haengt dieser trotz freiem Platz.
func TestFailedOpenWakesNextWaiter(t *testing.T) {
	base := vlogGCTestBase(t)
	p := NewPool(1)
	held := p.Get(testRc, testEcId)
	assert.NotNil(t, held)

	got := make(chan *DbObject, 2)
	for i := 0; i < 2; i++ {
		go func() { got <- p.Get(testRc, testEcId) }()
	}
	awaitWaiting(t, p, 2)

	// Ab jetzt schlaegt jedes Oeffnen fehl: der Basispfad ist eine Datei.
	notDir := filepath.Join(base, "not-a-dir")
	assert.NoError(t, os.WriteFile(notDir, []byte("x"), 0o600))
	viper.Set("persistence.path", notDir) // vlogGCTestBase restores the old path

	p.Put(testRc, testEcId, held) // letzte Rueckgabe schliesst die DB, beide Wartenden muessen oeffnen
	for i := 0; i < 2; i++ {
		select {
		case o := <-got:
			assert.Nil(t, o)
		case <-time.After(2 * time.Second):
			t.Fatal("zweiter Wartender wurde nach fehlgeschlagenem Oeffnen nicht geweckt")
		}
	}
}

// awaitWaiting waits until n Get calls of testRc/testEcId wait for a free handle.
func awaitWaiting(t *testing.T, p *Pool, n int) {
	t.Helper()
	obj, ok := p.lookup(testRc, testEcId)
	require.True(t, ok)
	require.Eventually(t, func() bool {
		obj.mu.Lock()
		defer obj.mu.Unlock()
		return obj.waiting == n
	}, 5*time.Second, time.Millisecond, "%d waiting Get", n)
}
