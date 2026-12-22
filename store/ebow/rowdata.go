package ebow

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"sync"

	"at.ourproject/energystore/internal/logging/glog"
	"at.ourproject/energystore/model"
)

// idPattern begrenzt den Mandanten auf Buchstaben und Ziffern (ecId: ecIdPattern). Beide fliessen in den
// Dateipfad basePath/<tenant>/<ecId> ein; ohne Pruefung koennte ein Wert mit "/" oder ".."
// aus dem vorgesehenen Verzeichnis ausbrechen. Die echten Werte (z.B. "TE100200",
// "AT00999900000TC100200000000000002") sind rein alphanumerisch und bleiben gueltig.
var idPattern = regexp.MustCompile(`^[A-Za-z0-9]+$`)

// ecIdPattern also allows single dashes inside an ecId ("AT00300000000GC90001000000000-001"): no EDA message
// carries one (ECID is [0-9A-Za-z]{1,33}), but a refused ecId means the message's energy is not stored at all
// (261016-ca1), and a dash cannot leave the directory.
var ecIdPattern = regexp.MustCompile(`^[A-Za-z0-9]+(-[A-Za-z0-9]+)*$`)

var (
	connectionPool = NewPool(20)
)

func ClosePool() {
	connectionPool.Close()
}

// ResetPool closes every store of the pool and replaces it with a new, open one of the production size. For tests:
// ClosePool is one-way, but tests need a fresh pool per temporary persistence path, because the pool caches stores
// by tenant/ecId, not by path, for as long as a handle is out.
func ResetPool() {
	connectionPool.Close()
	connectionPool = NewPool(20)
}

// Prevent multiple goroutines from accessing the same resource at the same time (forces turn taking)
type Turns struct {
	mu sync.Mutex
	m  map[string]*sync.Mutex
}

func newTurns() *Turns {
	t := &Turns{
		m: make(map[string]*sync.Mutex),
	}
	return t
}

// Lock a resource by given name
func (t *Turns) lock(name string) func() {
	l := t.mutex(name)
	l.Lock()
	return l.Unlock
}

// mutex returns the lock of a resource by given name.
func (t *Turns) mutex(name string) *sync.Mutex {
	t.mu.Lock()
	defer t.mu.Unlock()
	l, ok := t.m[name]
	if !ok {
		l = &sync.Mutex{}
		t.m[name] = l
	}
	return l
}

type IBowStorage interface {
	GetMeta(key string) (*model.RawSourceMeta, error)
	SetMeta(line *model.RawSourceMeta) error
	GetLineRange(bucket, key, until string) IRange
	SetLines(line []*model.RawSourceLine) error
	GetLine(line *model.RawSourceLine) error
	ListBuckets() ([]string, error)
	GetTenant() string
}

type BowStorage struct {
	db       *DB
	dbObject *DbObject
	tenant   string
	ecId     string

	// discarded: keys of the days whose sums writes through this handle dropped (TakeDiscardedDays)
	discarded map[string]bool

	// empty: an in-memory stand-in for a store that does not exist (OpenStorageForRead), not pooled
	empty bool
}

var turns = newTurns()

// ErrTenantNotSupported refuses a tenant longer than 8 characters, e.g. a sub-community with a suffix (261008-ca3).
var ErrTenantNotSupported = errors.New("tenant not supported by the energy store")

// OpenStorage opens the store of tenant/ecId and creates it if it does not exist yet. Only the
// write paths (MQTT import, Excel import, the cmd tools) may create a store; reads use OpenStorageForRead,
// and so does the raw-data delete: a store that does not exist has nothing to delete.
func OpenStorage(tenant, ecId string) (*BowStorage, error) {
	if err := checkIds(tenant, ecId); err != nil {
		return nil, err
	}
	return openPooled(tenant, ecId)
}

// OpenStorageForRead opens the store of tenant/ecId for a read. A store that does not exist is not
// created (#36): the read gets an empty in-memory store of its own instead, so it answers as for a
// community without data, and nothing is left on disk or in the pool.
func OpenStorageForRead(tenant, ecId string) (*BowStorage, error) {
	if err := checkIds(tenant, ecId); err != nil {
		return nil, err
	}
	if _, err := os.Stat(storePath(tenant, ecId)); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return openPooled(tenant, ecId)
	}
	db, err := openEmpty()
	if err != nil {
		return nil, err
	}
	return &BowStorage{db: db, dbObject: &DbObject{Db: db}, tenant: tenant, ecId: ecId, empty: true}, nil
}

func checkIds(tenant, ecId string) error {
	if len(tenant) > 8 {
		glog.Errorf("tenant %s is too long", tenant)
		return ErrTenantNotSupported
	}
	if !idPattern.MatchString(tenant) {
		glog.Errorf("invalid tenant %q", tenant)
		return fmt.Errorf("invalid tenant")
	}
	if !ecIdPattern.MatchString(ecId) {
		glog.Errorf("invalid ecId %q for tenant %s", ecId, tenant)
		return fmt.Errorf("invalid ecId")
	}
	return nil
}

func openPooled(tenant, ecId string) (*BowStorage, error) {
	db := connectionPool.Get(tenant, ecId)
	if db == nil {
		return nil, errors.New("failed to connect to database")
	}
	return &BowStorage{db: db.Db, dbObject: db, tenant: tenant, ecId: ecId}, nil
}

func (b *BowStorage) Close() {
	if b.empty {
		if b.dbObject.Db != nil {
			_ = b.dbObject.Db.Close()
			b.dbObject.Db = nil
		}
		return
	}
	connectionPool.Put(b.tenant, b.ecId, b.dbObject)
}

func (b *BowStorage) IsOpen() bool {
	return b.dbObject.Db != nil
}

func (b *BowStorage) GetTenant() string {
	return b.tenant
}

func (b *BowStorage) GetEcId() string {
	return b.ecId
}

// LockWrites serialises the read-modify-writes of one store (cpmeta/0 and the rows): the MQTT import,
// the Excel upload and the raw-data delete of the same ecId (known-errors #33, #34). It returns the unlock function.
func (b *BowStorage) LockWrites() func() {
	if b.empty {
		return func() {} // a private in-memory store: nothing to serialise, no lock entry
	}
	return turns.lock(poolKey(b.tenant, b.ecId))
}

func (b *BowStorage) SetLines(line []*model.RawSourceLine) error {
	return b.SetLinesRaw("rawdata", line)
}

func (b *BowStorage) SetLinesRaw(bucket string, line []*model.RawSourceLine) error {
	if err := b.discardDaySums(line); err != nil {
		return err
	}
	i := make([]interface{}, len(line))
	for l := range line {
		i[l] = line[l]
	}
	return b.db.Bucket(bucket).PutBatch(i)
}

func (b *BowStorage) SetLine(line *model.RawSourceLine) error {
	if err := b.discardDaySums([]*model.RawSourceLine{line}); err != nil {
		return err
	}
	return b.db.Bucket("rawdata").Put(line)
}

func (b *BowStorage) SetMeta(line *model.RawSourceMeta) error {

	return b.db.Bucket("metadata").Put(line)
}

func (b *BowStorage) GetMeta(key string) (*model.RawSourceMeta, error) {
	var rawMeta model.RawSourceMeta
	err := b.db.Bucket("metadata").Get(key, &rawMeta)
	return &rawMeta, err
}

func (b *BowStorage) GetLinePrefix(key string) *Iter {
	return b.db.Bucket("rawdata").Prefix(key)
}

func (b *BowStorage) GetLineRange(bucket, key, until string) IRange {
	return b.db.Bucket("rawdata").Range(fmt.Sprintf("%s/%s", bucket, key), fmt.Sprintf("%s/%s", bucket, until))
}

func (b *BowStorage) GetLine(line *model.RawSourceLine) error {
	return b.db.Bucket("rawdata").Get(line.Id, line)
}

func (b *BowStorage) ListBuckets() ([]string, error) {
	return b.db.Buckets(), nil
}
