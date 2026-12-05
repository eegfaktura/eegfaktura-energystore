package mocks

import (
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store/ebow"
	"github.com/stretchr/testify/mock"
	"reflect"
)

func Copy(source interface{}, destin interface{}) {
	x := reflect.ValueOf(source)
	if x.Kind() == reflect.Ptr {
		starX := x.Elem()
		y := reflect.New(starX.Type())
		starY := y.Elem()
		starY.Set(starX)
		reflect.ValueOf(destin).Elem().Set(y.Elem())
	}
}

type MockBowStorage struct{ mock.Mock }
type MockBowRange struct {
	calls    int
	Entries  []*model.RawSourceLine
	ErrValue error
	mock.Mock
}

// GetLine returns the error given to Return, none without one.
func (ms *MockBowStorage) GetLine(line *model.RawSourceLine) error {
	args := ms.Called(line)
	if len(args) > 0 {
		return args.Error(0)
	}
	return nil
}

func (ms *MockBowStorage) SetLines(line []*model.RawSourceLine) error {
	args := ms.Called(line)
	return args.Error(0)
}

func (ms *MockBowStorage) SetMeta(line *model.RawSourceMeta) error {
	args := ms.Called(line)
	return args.Error(0)
}

// GetMeta returns the record given to Return and, as a second value, its error.
func (ms *MockBowStorage) GetMeta(b string) (*model.RawSourceMeta, error) {
	args := ms.Called(b)
	if len(args) > 1 {
		return args.Get(0).(*model.RawSourceMeta), args.Error(1)
	}
	return args.Get(0).(*model.RawSourceMeta), nil
}

// ListBuckets returns the names and the error given to Return, none without values.
func (ms *MockBowStorage) ListBuckets() ([]string, error) {
	args := ms.Called()
	if len(args) > 1 {
		return args.Get(0).([]string), args.Error(1)
	}
	return []string{}, nil
}

func (ms *MockBowStorage) GetLineRange(bucket, key, until string) ebow.IRange {
	args := ms.Called(bucket, key, until)
	return args.Get(0).(ebow.IRange)
}

func (mr *MockBowStorage) GetTenant() string {
	return "te001001"
}

func (mr *MockBowRange) Next(result interface{}) bool {
	_ = mr.Called(result)
	if mr.calls >= len(mr.Entries) {
		return false
	}
	Copy(mr.Entries[mr.calls], result)
	mr.calls += 1
	return true
}

func (mr *MockBowRange) Close() {
	return
}

// Err returns ErrValue; the callers check it after every loop (#31), so it needs no expectation.
func (mr *MockBowRange) Err() error {
	return mr.ErrValue
}
