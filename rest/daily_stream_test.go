package rest_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"at.ourproject/energystore/internal/testsupport/apitest"
	"at.ourproject/energystore/internal/testsupport/logcapture"
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/rest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// /daily streams its answer (rest/daily.go, writeDaily): memory that does not grow with the answer, gzip that
// passes the pieces on, and an error after the first byte that breaks the response instead of ending it.

// dailyMeters is a request for the year 2026 with n entries of the seeded meter.
func dailyMeters(n int) string {
	var b strings.Builder
	b.WriteString(`{"from":"2026-01-01","to":"2026-12-31","meters":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"meterId":"` + meter + `"}`)
	}
	b.WriteString(`]}`)
	return b.String()
}

// heapWriter is a ResponseWriter that keeps the (gzipped) body and, with sample set, every few writes the live
// heap after a GC.
type heapWriter struct {
	header       http.Header
	body         bytes.Buffer
	writes       int
	sample       bool
	peak         uint64
	encodedFirst int64 // meter entries encoded when the first data past the gzip header arrived; -1 before
	encoded      *atomic.Int64
}

func (w *heapWriter) Header() http.Header { return w.header }
func (w *heapWriter) WriteHeader(int)     {}
func (w *heapWriter) Write(b []byte) (int, error) {
	if w.writes++; w.sample && w.writes%20 == 0 {
		w.peak = max(w.peak, liveHeap())
	}
	n, err := w.body.Write(b)
	if w.encodedFirst < 0 && w.body.Len() > 64 {
		w.encodedFirst = w.encoded.Load()
	}
	return n, err
}

func liveHeap() uint64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// streamDaily sends a /daily request for n entries over a year through the gzip of the server and checks the
// answer: the first bytes leave before half of the entries are encoded, and the body decodes to n equal entries.
// It returns the writer and the size of the JSON answer; with sampleHeap the writer samples the live heap, and
// before is the live heap before the call.
func streamDaily(t *testing.T, n int, sampleHeap bool) (w *heapWriter, answer int64, before uint64) {
	seed(t)
	var encoded atomic.Int64
	var size atomic.Int64
	rest.SetDailyEncode(t, func(v *model.DailyMeterValues) ([]byte, error) {
		encoded.Add(1)
		b, err := json.Marshal(v)
		size.Add(int64(len(b)))
		return b, err
	})
	h := served()
	req := httptest.NewRequest("POST", "/eeg/v2/"+ecId+"/daily", strings.NewReader(dailyMeters(n)))
	for k, v := range withGzip(appHeader()) {
		req.Header.Set(k, v)
	}
	w = &heapWriter{header: http.Header{}, encoded: &encoded, encodedFirst: -1, sample: sampleHeap}
	if sampleHeap {
		before = liveHeap()
	}
	h.ServeHTTP(w, req)

	assert.Equal(t, "application/json", w.header.Get("Content-Type"))
	assert.Equal(t, "gzip", w.header.Get("Content-Encoding"))
	assert.Less(t, w.encodedFirst, int64(n/2), "gzip passes the answer on while it is written")
	assert.GreaterOrEqual(t, w.encodedFirst, int64(0))

	zr, err := gzip.NewReader(bytes.NewReader(w.body.Bytes()))
	require.NoError(t, err)
	var got model.DailyAnswer
	require.NoError(t, json.NewDecoder(zr).Decode(&got))
	require.Len(t, got.Meters, n)
	assert.Equal(t, got.Meters[0], got.Meters[n-1])
	assert.Len(t, got.Meters[0].Columns.Consumption.Value, 365)
	return w, size.Load(), before
}

// 500 meter entries over a year: the answer leaves while it is written and decodes completely.
func TestDailyStreams(t *testing.T) {
	streamDaily(t, 500, false)
}

// 5,000 meter entries over a year (1,825,000 meter days, about 33 MB of JSON): the live heap stays far below the
// answer. Built in memory as before, the answer took about 1 kB of heap per meter day, here about 1.8 GB. Slow
// (a GC every 20 writes): skipped with -short.
func TestDailyStreamsWithBoundedMemory(t *testing.T) {
	if testing.Short() {
		t.Skip("5,000 entries with a GC every 20 writes: not with -short")
	}
	w, answer, before := streamDaily(t, 5000, true)
	require.Greater(t, answer, int64(30<<20))
	growth := int64(w.peak) - int64(before)
	t.Logf("answer %d MB JSON, %d KB gzipped in %d writes, live heap growth at most %d KB",
		answer>>20, w.body.Len()>>10, w.writes, growth>>10)
	// constant parts: the gzip writer, the request, the gzipped body kept here (about 3 MB together)
	assert.Less(t, growth, answer/4, "the live heap does not grow with the answer")
}

// An error after the first byte (here: the encoding of entry 150 of 200) is logged without values and breaks the
// response: the client reads an error, never a complete JSON; plain and gzipped.
func TestDailyAbortsAfterTheFirstByte(t *testing.T) {
	seed(t)
	out := logcapture.Capture(t, "LOG_LEVEL=info")
	var encoded atomic.Int64
	rest.SetDailyEncode(t, func(v *model.DailyMeterValues) ([]byte, error) {
		if encoded.Add(1) == 150 {
			return nil, errors.New("json: unsupported value: NaN")
		}
		return json.Marshal(v)
	})
	srv := httptest.NewServer(served())
	defer srv.Close()
	for _, gz := range []bool{false, true} {
		encoded.Store(0)
		req, err := http.NewRequest("POST", srv.URL+"/eeg/v2/"+ecId+"/daily", strings.NewReader(dailyMeters(200)))
		require.NoError(t, err)
		for k, v := range appHeader() {
			req.Header.Set(k, v)
		}
		if gz {
			req.Header.Set("Accept-Encoding", "gzip")
		}
		client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
		resp, err := client.Do(req)
		if err == nil {
			var body []byte
			body, err = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if !gz {
				assert.Equal(t, 200, resp.StatusCode, "plain: the status and the first entries had left")
				assert.True(t, bytes.HasPrefix(body, []byte(`{"from":"2026-01-01"`)), "plain: %.40s", body)
			}
		}
		require.Error(t, err, fmt.Sprintf("gzip %v: the client must see a broken answer", gz))
		client.CloseIdleConnections()
	}
	var lines int
	for _, line := range out.Lines() {
		if strings.Contains(line, "daily answer aborted") {
			lines++
			assert.Equal(t, "error", logcapture.Decode(t, line)["log.level"], "an encoding error is an error")
			assert.Contains(t, line, "unsupported value")
			assert.NotContains(t, line, meter)
		}
	}
	assert.Equal(t, 2, lines)
}

// goneWriter fails every write as a connection the client has closed.
type goneWriter struct{ header http.Header }

func (w *goneWriter) Header() http.Header { return w.header }
func (w *goneWriter) WriteHeader(int)     {}
func (w *goneWriter) Write([]byte) (int, error) {
	return 0, &net.OpError{Op: "write", Net: "tcp", Err: os.NewSyscallError("write", syscall.EPIPE)}
}

// A client gone (broken pipe) aborts the answer too, but is logged at warn: nothing failed on our side.
func TestDailyClientGoneIsAWarning(t *testing.T) {
	seed(t)
	out := logcapture.Capture(t, "LOG_LEVEL=info")
	req := httptest.NewRequest("POST", "/eeg/v2/"+ecId+"/daily", strings.NewReader(dailyBody(meter)))
	for k, v := range appHeader() {
		req.Header.Set(k, v)
	}
	func() {
		defer func() { assert.Equal(t, http.ErrAbortHandler, recover()) }()
		apitest.Router().ServeHTTP(&goneWriter{header: http.Header{}}, req)
	}()
	var levels []any
	for _, line := range out.Lines() {
		if strings.Contains(line, "daily answer aborted") {
			levels = append(levels, logcapture.Decode(t, line)["log.level"])
		}
	}
	assert.Equal(t, []any{"warn"}, levels)
}
