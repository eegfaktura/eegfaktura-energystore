package rest

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"at.ourproject/energystore/calculation"
	"at.ourproject/energystore/excel"
	"at.ourproject/energystore/internal/logging"
	"at.ourproject/energystore/internal/logging/glog"
	"at.ourproject/energystore/middleware"
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/services"
	"at.ourproject/energystore/store"
	"github.com/gorilla/mux"
)

func NewRestServer() *mux.Router {
	initMemberMeters()
	r := mux.NewRouter()
	r.Use(logging.MuxRoute) // route template for the access line (logging.AccessLog, server.go)
	r.HandleFunc("/eeg/v2/{ecid}/report", middleware.ProtectApp(fetchEnergyReportV2())).Methods("POST")
	r.HandleFunc("/eeg/v2/{ecid}/daily", middleware.ProtectApp(fetchDailyValues())).Methods("POST")
	r.HandleFunc("/eeg/v2/{ecid}/meta", middleware.ProtectApp(queryMetaData(true))).Methods("GET")
	r.HandleFunc("/eeg/v2/{ecid}/raw", middleware.ProtectApp(fetchRawEnergyV2())).Methods("POST")
	r.HandleFunc("/eeg/v2/{ecid}/rawdata/delete", middleware.ProtectApp(deleteRawData())).Methods("POST")
	r.HandleFunc("/eeg/v2/{ecid}/intra-day-report", middleware.ProtectApp(fetchIntraDayReportV2())).Methods("POST")
	r.HandleFunc("/eeg/v2/{ecid}/load-curve-report", middleware.ProtectApp(loadCurveReportV2())).Methods("POST", "GET")
	r.HandleFunc("/eeg/v2/{ecid}/combined-report", middleware.ProtectApp(combinedReportV2())).Methods("POST", "GET")
	r.HandleFunc("/eeg/v2/{ecid}/summary", middleware.ProtectApp(fetchSummaryReportV2())).Methods("POST")
	r.HandleFunc("/eeg/v2/{ecid}/billing-check", middleware.ProtectApp(fetchBillingCheck())).Methods("POST")
	r.HandleFunc("/eeg/{ecid}/lastRecordDate", middleware.ProtectApp(lastRecordDate())).Methods("GET")
	// a file: not compressed (uncompressed in compress.go)
	r.HandleFunc("/eeg/{ecid}/excel/report/download", middleware.ProtectApp(exportReport())).Methods("POST")
	// Kubernetes probes, unauthenticated (rest/health.go)
	r.HandleFunc("/healthz", healthz).Methods("GET", "HEAD")
	r.HandleFunc("/readyz", readyz).Methods("GET", "HEAD")

	r = InitQueryApiRouter(r)
	return r
}

// fetchEnergyReportV2 Rest endpoint retrieve energy values of requested participant and period pattern.
func fetchEnergyReportV2() middleware.JWTHandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, claims *middleware.PlatformClaims, tenant string) {
		vars := mux.Vars(r)
		ecid := vars["ecid"]
		energy := &model.ReportResponse{}

		var request model.ReportRequest
		err := json.NewDecoder(r.Body).Decode(&request)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		if err := calculation.ValidateTimeWindows(request.Participants); err != nil {
			respondWithError(w, http.StatusBadRequest, err.Error())
			return
		}

		var meters []string
		for _, p := range request.Participants {
			for _, m := range p.Meters {
				meters = append(meters, m.MeterId)
			}
		}
		logReportRequest(r.Context(), &request, len(meters))
		own, ok := allowMeters(w, r, claims, tenant, meters)
		if !ok {
			return
		}
		for _, p := range request.Participants {
			for _, m := range p.Meters {
				if !clampDays(w, own, m.MeterId, &m.From, &m.Until) {
					return
				}
			}
		}

		if energy, err = calculation.EnergyReportV2(tenant, ecid, request.Participants, request.ReportInterval.Year, request.ReportInterval.Segment, request.ReportInterval.Period); err != nil {
			respondWithQueryError(r.Context(), w, http.StatusInternalServerError, err)
			return
		}
		if own != nil {
			// a member sees the meta records of its own metering points only
			meta := energy.Meta[:0]
			for _, m := range energy.Meta {
				if own.Owns(m.Name) {
					meta = append(meta, m)
				}
			}
			energy.Meta = meta
		}
		respondWithJSON(w, http.StatusOK, &energy)
	}
}

// logReportRequest marks the access line of a report: with time windows every quarter hour is read instead of the stored
// day sums, so these reports are the slow ones (platform#333).
func logReportRequest(ctx context.Context, request *model.ReportRequest, meters int) {
	windows := slices.ContainsFunc(request.Participants, func(p model.ParticipantReport) bool {
		return slices.ContainsFunc(p.Meters, func(m *model.MeterReport) bool { return len(m.TimeWindows) > 0 })
	})
	period := strings.ToUpper(request.ReportInterval.Period) // as in calculation.EnergyReportV2
	if !slices.Contains([]string{"Y", "YH", "YQ", "YM"}, period) {
		period = "other" // the client's text is not logged
	}
	logging.AddAccessAttrs(ctx,
		slog.Bool("report.time_windows", windows),
		slog.String("report.period", period),
		slog.Int("report.metering_points", meters))
}

// fetchRawEnergyV2 Rest endpoint retrieve energy values of requested participant and period pattern.
func fetchRawEnergyV2() middleware.JWTHandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, claims *middleware.PlatformClaims, tenant string) {
		vars := mux.Vars(r)
		ecId := vars["ecid"]

		var request model.RawDataRequest
		err := json.NewDecoder(r.Body).Decode(&request)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		own, ok := allowMeters(w, r, claims, tenant, request.Meters)
		if !ok {
			return
		}
		if own != nil && len(request.Meters) > 0 {
			// one range for all meters: cut to the time they were the member's
			if request.Start, request.End, ok = own.ClampRange(request.Meters, request.Start, request.End); !ok {
				forbidMeter(w)
				return
			}
		}

		cps := make([]store.TargetMP, len(request.Meters))
		for i, meter := range request.Meters {
			cps[i] = store.TargetMP{MeteringPoint: meter}
		}

		resp, err := store.QueryRawData(tenant, ecId, time.UnixMilli(request.Start), time.UnixMilli(request.End), cps, r.URL.Query())
		if err != nil {
			respondWithQueryError(r.Context(), w, http.StatusBadRequest, err)
			return
		}

		respondWithJSON(w, http.StatusOK, &resp)
	}
}

// deleteRawData zeros the raw energy data of a single metering point within a
// time range (Ops maintenance). dryRun=true previews the affected amount without
// writing. Behind ProtectApp: cross-tenant deletion requires the superuser realm
// role; otherwise the caller's tenant claim must contain the target tenant.
func deleteRawData() middleware.JWTHandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, claims *middleware.PlatformClaims, tenant string) {
		ecid := mux.Vars(r)["ecid"]

		// Destructive endpoint: require the superuser role explicitly. ProtectApp
		// alone would let any authenticated user delete data for their own tenant —
		// and energystore is reachable directly by user-facing clients (the web app
		// calls /eeg/v2/... with user tokens). Only superusers may delete.
		if !slices.Contains(claims.RealmAccess.Roles, "superuser") {
			respondWithError(w, http.StatusForbidden, "superuser role required")
			return
		}

		var request struct {
			MeteringPoint string `json:"meteringPoint"`
			Start         int64  `json:"start"`
			End           int64  `json:"end"`
			DryRun        bool   `json:"dryRun"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			respondWithError(w, http.StatusBadRequest, err.Error())
			return
		}
		if ecid == "" || request.MeteringPoint == "" || request.Start == 0 || request.End == 0 || request.Start >= request.End {
			respondWithError(w, http.StatusBadRequest, "ecid, meteringPoint and a valid start<end range are required")
			return
		}

		from := time.UnixMilli(request.Start)
		to := time.UnixMilli(request.End)

		affected, sumKwh, err := store.DeleteRawDataForMeteringPoint(tenant, ecid, request.MeteringPoint, from, to, request.DryRun)
		// Audit line with the operator's user name: documented exception to "no persons in logs"
		// (decision 2026-10-30) — superuser-only destructive ops tool, accountability over anonymity.
		// audit.operator is written only on rawdata.delete.done/.failed (internal/logging).
		if !request.DryRun {
			action, level := "rawdata.delete.done", slog.LevelWarn
			attrs := []slog.Attr{logging.AuditOperator(claims.Username)}
			if err != nil {
				action, level = "rawdata.delete.failed", slog.LevelError
				attrs = append(attrs, logging.ErrorAttrs(err)...)
			}
			// the tenant is in tenant.id (261102-mm1)
			logging.Event(r.Context(), level, action, fmt.Sprintf("RAWDATA-DELETE ec=%s zp=%s from=%s to=%s timesteps=%d",
				ecid, request.MeteringPoint,
				from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339), affected), attrs...)
		}
		if err != nil {
			respondWithQueryError(r.Context(), w, http.StatusBadRequest, err)
			return
		}

		respondWithJSON(w, http.StatusOK, map[string]interface{}{
			"meteringPoint":     request.MeteringPoint,
			"affectedTimesteps": affected,
			"sumKwh":            sumKwh,
			"deleted":           !request.DryRun,
		})
	}
}

func lastRecordDate() middleware.JWTHandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, claims *middleware.PlatformClaims, tenant string) {
		vars := mux.Vars(r)
		ecid := vars["ecid"]

		lastRecord, err := services.GetLastEnergyEntry(tenant, ecid)
		if err != nil {
			if !refuseTenant(w, err) {
				respondWithError(w, http.StatusNotFound, "No entry found")
			}
			return
		}
		respondWithJSON(w, http.StatusOK, map[string]interface{}{"periodEnd": lastRecord})
	}
}

func exportReport() middleware.JWTHandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, claims *middleware.PlatformClaims, tenant string) {

		start := time.Now()
		vars := mux.Vars(r)
		ecid := vars["ecid"]

		glog.Infof("tenant=%s Start Energy Export", tenant)
		var cps excel.ExportParticipantEnergy
		err := json.NewDecoder(r.Body).Decode(&cps)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		meters := make([]string, len(cps.Cps))
		gaps := make([][]model.DateGap, len(cps.Cps))
		for i, cp := range cps.Cps {
			meters[i] = cp.MeteringPoint
			gaps[i] = cp.Gaps
		}
		if err := model.ValidateRequestGaps(gaps); err != nil {
			respondWithError(w, http.StatusBadRequest, err.Error())
			return
		}
		own, ok := allowMeters(w, r, claims, tenant, meters)
		if !ok {
			return
		}
		for i := range cps.Cps {
			if !clampDays(w, own, cps.Cps[i].MeteringPoint, &cps.Cps[i].ActiveSince, &cps.Cps[i].InactiveSince) {
				return
			}
		}

		b, err := excel.ExportEnergyToExcel(r.Context(), tenant, ecid, time.UnixMilli(cps.Start), time.UnixMilli(cps.End), &cps)
		if err != nil {
			if !refuseTenant(w, err) {
				respondWith(r.Context(), w, http.StatusInternalServerError, err)
			}
			return
		}
		w.Header().Set("Content-type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
		w.Header().Set("Content-Disposition", `attachment; filename="myfile.xlsx"`)
		w.Header().Set("filename", fmt.Sprintf("%s-Energy-Report-%s_%s",
			tenant,
			time.UnixMilli(cps.Start).Format("20060102"),
			time.UnixMilli(cps.End).Format("20060102")))

		if _, err := b.WriteTo(w); err != nil {
			glog.ErrorContextf(r.Context(), "error: %v", err)
			_, err = fmt.Fprintf(w, "%s", err)
			if err != nil {
				glog.ErrorContextf(r.Context(), "error: %v", err)
			}
		}
		glog.Infof("tenant=%s Energy Export finish (%v Sec.)", tenant, time.Now().Sub(start).Seconds())
	}
}

func fetchIntraDayReportV2() middleware.JWTHandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, claims *middleware.PlatformClaims, tenant string) {
		vars := mux.Vars(r)
		ecid := vars["ecid"]

		var request struct {
			Start int64 `json:"start"`
			End   int64 `json:"end"`
		}

		err := json.NewDecoder(r.Body).Decode(&request)
		if err != nil {
			respondWithError(w, http.StatusBadRequest, err.Error())
			return
		}

		resp, err := calculation.IntraDayReport(tenant, ecid, time.UnixMilli(request.Start), time.UnixMilli(request.End))
		if err != nil {
			respondWithQueryError(r.Context(), w, http.StatusBadRequest, err)
			return
		}
		respondWithJSON(w, http.StatusOK, &resp)
	}
}

// loadCurveReportV2 serves the load curve report: the range in the body (POST) or in the query (GET).
func loadCurveReportV2() middleware.JWTHandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, claims *middleware.PlatformClaims, tenant string) {
		ecid := mux.Vars(r)["ecid"]

		var start, end int64
		var err error
		if r.Method == http.MethodGet {
			start, end, err = queryRange(r)
		} else {
			var request struct {
				Start int64 `json:"start"`
				End   int64 `json:"end"`
			}
			err = json.NewDecoder(r.Body).Decode(&request)
			start, end = request.Start, request.End
		}
		if err != nil {
			respondWithError(w, http.StatusBadRequest, err.Error())
			return
		}

		resp, err := calculation.LoadCurveReport(tenant, ecid, time.UnixMilli(start), time.UnixMilli(end))
		if err != nil {
			respondWithQueryError(r.Context(), w, http.StatusBadRequest, err)
			return
		}
		respondWithJSON(w, http.StatusOK, &resp)
	}
}

// combinedReportV2 serves the combined report: reports and range in the body (POST) or in the query (GET).
func combinedReportV2() middleware.JWTHandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, claims *middleware.PlatformClaims, tenant string) {
		ecid := mux.Vars(r)["ecid"]

		var request struct {
			Reports []string `json:"reports"`
			Start   int64    `json:"start"`
			End     int64    `json:"end"`
		}
		var err error
		if r.Method == http.MethodGet {
			request.Start, request.End, err = queryRange(r)
			if reportsQuery := r.URL.Query().Get("reports"); len(reportsQuery) > 0 {
				request.Reports = strings.Split(reportsQuery, ",")
			}
		} else {
			err = json.NewDecoder(r.Body).Decode(&request)
		}
		if err != nil {
			respondWithError(w, http.StatusBadRequest, err.Error())
			return
		}

		resp, err := calculation.CombinedReports(tenant, ecid, request.Reports, time.UnixMilli(request.Start), time.UnixMilli(request.End))
		if err != nil {
			respondWithQueryError(r.Context(), w, http.StatusBadRequest, err)
			return
		}
		respondWithJSON(w, http.StatusOK, &resp)
	}
}

// queryRange reads the optional query parameters start and end (milliseconds). An unparsable start is not
// reported when end is given and parsable (the later parse overwrites the error), as before.
func queryRange(r *http.Request) (start, end int64, err error) {
	if q := r.URL.Query().Get("start"); len(q) > 0 {
		start, err = strconv.ParseInt(q, 10, 64)
	}
	if q := r.URL.Query().Get("end"); len(q) > 0 {
		end, err = strconv.ParseInt(q, 10, 64)
	}
	return
}

func fetchSummaryReportV2() middleware.JWTHandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, claims *middleware.PlatformClaims, tenant string) {
		vars := mux.Vars(r)
		ecid := vars["ecid"]

		var request model.EnergyReportRequest

		err := json.NewDecoder(r.Body).Decode(&request)
		if err != nil {
			respondWithError(w, http.StatusBadRequest, err.Error())
			return
		}

		resp, err := calculation.EnergySummary(tenant, ecid, request.Year, request.Segment, request.Period)
		if err != nil {
			respondWithQueryError(r.Context(), w, http.StatusBadRequest, err)
			return
		}

		respondWithJSON(w, http.StatusOK, &resp)
	}
}
