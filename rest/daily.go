package rest

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"time"

	"at.ourproject/energystore/calculation"
	"at.ourproject/energystore/internal/logging/glog"
	"at.ourproject/energystore/middleware"
	"at.ourproject/energystore/model"
	"github.com/gorilla/mux"
)

// dailyMaxBody bounds the request body as for the billing check: 10,000 meter entries take about 1 MB.
const dailyMaxBody = 4 << 20

// fetchDailyValues: POST /eeg/v2/{ecid}/daily, the values of every local day with quarter hours and QoV per
// metering point (calculation/daily.go), streamed (writeDaily). The same checks as /report: the token's tenant
// (ProtectApp), a member names only its own metering points and reads them only for the time they were its own. A
// meter without from/until is read for the whole range.
func fetchDailyValues() middleware.JWTHandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, claims *middleware.PlatformClaims, tenant string) {
		r.Body = http.MaxBytesReader(w, r.Body, dailyMaxBody) // too large: 400 as the decode error, as billing-check
		var request model.DailyReport
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			respondWithError(w, http.StatusBadRequest, err.Error())
			return
		}
		if len(request.Meters) > calculation.DailyMaxMeters {
			respondWithError(w, http.StatusBadRequest, fmt.Sprintf("at most %d meters", calculation.DailyMaxMeters))
			return
		}
		first, last, err := dailyRange(request.From, request.To)
		if err != nil {
			respondWithError(w, http.StatusBadRequest, err.Error())
			return
		}
		days := int(math.Round(last.Sub(first).Hours()/24)) + 1 // a day of 23 or 25 hours counts once
		if len(request.Meters)*days > calculation.DailyMaxMeterDays {
			respondWithError(w, http.StatusBadRequest,
				fmt.Sprintf("at most %d meter days (meters × days), split the request", calculation.DailyMaxMeterDays))
			return
		}
		meters := make([]string, len(request.Meters))
		for i, m := range request.Meters {
			if m == nil || m.MeterId == "" {
				respondWithError(w, http.StatusBadRequest, "every meter needs a meterId")
				return
			}
			meters[i] = m.MeterId
		}
		own, ok := allowMeters(w, r, claims, tenant, meters)
		if !ok {
			return
		}
		for _, m := range request.Meters {
			if m.From == 0 {
				m.From = first.UnixMilli()
			}
			if m.Until == 0 {
				m.Until = last.UnixMilli()
			}
			if !clampDays(w, own, m.MeterId, &m.From, &m.Until) {
				return
			}
		}

		daily, err := calculation.LoadDaily(tenant, mux.Vars(r)["ecid"], first, last, len(request.Meters))
		if err != nil {
			respondWithQueryError(r.Context(), w, http.StatusInternalServerError, err)
			return
		}
		writeDaily(r.Context(), w, &request, daily)
	}
}

// dailyEncode encodes one meter entry of the answer; tests replace it.
var dailyEncode = func(v *model.DailyMeterValues) ([]byte, error) { return json.Marshal(v) }

// writeDaily streams the answer (model.DailyAnswer) after every check has passed and the day sums are loaded: the
// range, then one meter entry at a time, computed, encoded, written and dropped, so the memory does not grow with
// the answer. After the first byte the status cannot change any more: an error (encoding, a client gone) is
// logged without values and the response aborted (http.ErrAbortHandler, the server drops the connection), so
// the client gets a broken body, never a valid-looking partial JSON.
func writeDaily(ctx context.Context, w http.ResponseWriter, request *model.DailyReport, daily *calculation.Daily) {
	write := func(b []byte, err error) {
		if err == nil {
			_, err = w.Write(b)
		}
		if err != nil {
			glog.ErrorContextf(ctx, "daily answer aborted after the first byte: %v", err)
			panic(http.ErrAbortHandler)
		}
	}
	from, _ := json.Marshal(request.From) // strings: no error
	to, _ := json.Marshal(request.To)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	write([]byte(`{"from":`+string(from)+`,"to":`+string(to)+`,"meters":[`), nil)
	for i, m := range request.Meters {
		if i > 0 {
			write([]byte{','}, nil)
		}
		write(dailyEncode(daily.Meter(m)))
	}
	write([]byte(`]}`), nil)
}

// dailyRange parses the local days from..to (both included) of a daily request: at most
// calculation.DailyMaxDays days.
func dailyRange(from, to string) (first, last time.Time, err error) {
	if first, err = time.ParseInLocation(time.DateOnly, from, time.Local); err != nil {
		return first, last, fmt.Errorf("from is not a date (yyyy-mm-dd): %q", from)
	}
	if last, err = time.ParseInLocation(time.DateOnly, to, time.Local); err != nil {
		return first, last, fmt.Errorf("to is not a date (yyyy-mm-dd): %q", to)
	}
	if last.Before(first) {
		return first, last, fmt.Errorf("to is before from")
	}
	if !last.Before(first.AddDate(0, 0, calculation.DailyMaxDays)) {
		return first, last, fmt.Errorf("at most %d days", calculation.DailyMaxDays)
	}
	return first, last, nil
}
