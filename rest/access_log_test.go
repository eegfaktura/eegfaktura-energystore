package rest_test

import (
	"fmt"
	"strings"
	"testing"

	"at.ourproject/energystore/internal/logging"
	"at.ourproject/energystore/internal/testsupport/apitest"
	"at.ourproject/energystore/internal/testsupport/fakeoidc"
	"at.ourproject/energystore/internal/testsupport/logcapture"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// accessLine returns the http.access line of the request with X-Request-Id id.
func accessLine(t *testing.T, out *logcapture.Buffer, id string) (string, map[string]any) {
	t.Helper()
	for _, line := range out.Lines() {
		if m := logcapture.Decode(t, line); m["event.action"] == "http.access" && m["request.id"] == id {
			return line, m
		}
	}
	t.Fatalf("no access line for %s", id)
	return "", nil
}

// TestAccessLineThroughTheRouter: the access line of the real routes (server.go wraps the router in
// logging.AccessLog) carries the route template, the checked tenant and the Keycloak client, for the
// bearer REST routes, GraphQL and the Basic-auth /query API, and nothing about the person.
func TestAccessLineThroughTheRouter(t *testing.T) {
	seed(t)
	out := logcapture.Capture(t, "LOG_LEVEL=info")
	h := logging.AccessLog(apitest.Router())

	token := fakeoidc.Token(map[string]any{
		"tenant": []string{tenant}, "realm_access": map[string]any{"roles": []string{}},
		"access_groups": []string{"/EEG_ADMIN"}, "azp": "at.ourproject.vfeeg.app",
		"email": "person@example.org", "preferred_username": "person.name",
	})
	cases := []struct {
		name, id string
		req      apitest.Request
		status   int
		route    string
		client   string
		op       string
	}{
		{"rest bearer", "t-rest", apitest.Request{Method: "GET", Path: "/eeg/" + ecId + "/lastRecordDate",
			Header: map[string]string{"Authorization": "Bearer " + token, "tenant": strings.ToLower(tenant)}},
			200, "/eeg/{ecid}/lastRecordDate", "at.ourproject.vfeeg.app", ""},
		{"graphql", "t-gql", apitest.Request{Method: "POST", Path: "/query",
			Header: map[string]string{"Authorization": "Bearer " + token, "tenant": tenant},
			Body:   fmt.Sprintf(`{"operationName":"Last","query":"query Last { lastEnergyDate(tenant: \"%s\", ecId: \"%s\") }"}`, tenant, ecId)},
			200, "/query", "at.ourproject.vfeeg.app", "Last"},
		{"graphql anonymous", "t-gql-anon", apitest.Request{Method: "POST", Path: "/query",
			Header: map[string]string{"Authorization": "Bearer " + token, "tenant": tenant},
			Body:   fmt.Sprintf(`{"query":"{ lastEnergyDate(tenant: \"%s\", ecId: \"%s\") }"}`, tenant, ecId)},
			200, "/query", "at.ourproject.vfeeg.app", ""},
		{"basic api", "t-api", apitest.Request{Method: "POST", Path: "/query/" + ecId + "/metadata",
			Header: map[string]string{"Authorization": apitest.Basic(apiUser, apiPass), "X-Tenant": tenant}},
			200, "/query/{ecid}/metadata", fakeoidc.APIClientID, ""},
	}
	for _, c := range cases {
		c.req.Header["X-Request-Id"] = c.id
		rec := apitest.Do(h, c.req)
		require.Equal(t, c.status, rec.Code, c.name)
		line, m := accessLine(t, out, c.id)
		assert.Equal(t, c.route, m["http.route"], c.name)
		assert.Equal(t, "success", m["event.outcome"], c.name)
		assert.Equal(t, tenant, m["tenant.id"], c.name)
		assert.Equal(t, c.client, m["client.id"], c.name)
		if c.op != "" {
			assert.Equal(t, c.op, m["graphql.operation.name"], c.name)
		} else {
			assert.NotContains(t, m, "graphql.operation.name", c.name+": unset when anonymous")
		}
		for _, s := range []string{"person@example.org", "person.name", apiUser, apiPass, token, ecId} {
			assert.NotContains(t, line, s, c.name)
		}
	}

	// refused: no tenant (it was not confirmed), outcome refused
	rec := apitest.Do(h, apitest.Request{Method: "POST", Path: "/query/" + ecId + "/metadata",
		Header: map[string]string{"Authorization": apitest.Basic(apiUser, "wrong"), "X-Tenant": tenant, "X-Request-Id": "t-refused"}})
	require.Equal(t, 403, rec.Code)
	line, m := accessLine(t, out, "t-refused")
	assert.Equal(t, "refused", m["event.outcome"])
	assert.NotContains(t, m, "tenant.id")
	assert.NotContains(t, line, apiUser)
}

// requestLines returns the lines of a request, decoded.
func requestLines(t *testing.T, out *logcapture.Buffer, id string) []map[string]any {
	t.Helper()
	var rs []map[string]any
	for _, m := range out.Records(t) {
		if m["request.id"] == id {
			rs = append(rs, m)
		}
	}
	return rs
}

// TestApplicationLinesOfARequest: warn and error lines in the request path carry request.id, and
// tenant.id when the token check confirmed it (dev#45 L12).
func TestApplicationLinesOfARequest(t *testing.T) {
	seed(t)
	out := logcapture.Capture(t, "LOG_LEVEL=info")
	h := logging.AccessLog(apitest.Router())
	token := apitest.AppToken([]string{tenant})

	// the token check refuses: the tenant in the header was not confirmed
	rec := apitest.Do(h, apitest.Request{Method: "GET", Path: "/eeg/" + ecId + "/lastRecordDate",
		Header: map[string]string{"Authorization": "Bearer " + token, "tenant": "TE999999", "X-Request-Id": "t-header"}})
	require.Equal(t, 403, rec.Code)
	rs := requestLines(t, out, "t-header")
	require.Len(t, rs, 2, "the warning and the access line")
	assert.Equal(t, "warn", rs[0]["log.level"])
	assert.NotContains(t, rs[0], "tenant.id")
	assert.NotContains(t, rs[0]["message"], "TE999999", "the refused tenant is chosen by the client")

	// a resolver refuses the tenant argument: the checked tenant is the header's
	rec = apitest.Do(h, apitest.Request{Method: "POST", Path: "/query",
		Header: map[string]string{"Authorization": "Bearer " + token, "tenant": tenant, "X-Request-Id": "t-gql"},
		Body:   fmt.Sprintf(`{"query":"{ lastEnergyDate(tenant: \"TE999999\", ecId: \"%s\") }"}`, ecId)})
	require.Equal(t, 200, rec.Code)
	rs = requestLines(t, out, "t-gql")
	require.Len(t, rs, 2, "the warning and the access line")
	assert.Equal(t, "warn", rs[0]["log.level"])
	assert.Contains(t, rs[0]["message"], "lastEnergyDate refused")
	assert.NotContains(t, rs[0]["message"], "TE999999", "the refused tenant is chosen by the client")
	assert.Equal(t, tenant, rs[0]["tenant.id"])

	// the audit line of the raw data deletion takes tenant.id from the request as well
	rec = apitest.Do(h, apitest.Request{Method: "POST", Path: "/eeg/v2/" + ecId + "/rawdata/delete",
		Header: map[string]string{"Authorization": "Bearer " + apitest.AppToken([]string{tenant}, "superuser"),
			"tenant": tenant, "X-Request-Id": "t-audit"},
		Body: `{"meteringPoint":"AT0030000000000000000000000000099","start":1000,"end":2000}`})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	rs = requestLines(t, out, "t-audit")
	require.Len(t, rs, 2, "the audit line and the access line")
	assert.Equal(t, "rawdata.delete.done", rs[0]["event.action"])
	assert.Equal(t, tenant, rs[0]["tenant.id"])
	assert.NotContains(t, rs[0]["message"], tenant, "the tenant is in tenant.id, not in the text (261102-mm1)")

	// a superuser's tenant is the unchecked header: a GEA tenant passes, anything else gives no tenant.id
	superuser := "Bearer " + apitest.AppToken([]string{tenant}, "superuser")
	apitest.Do(h, apitest.Request{Method: "GET", Path: "/eeg/" + ecId + "/lastRecordDate",
		Header: map[string]string{"Authorization": superuser, "tenant": "gc123456-001", "X-Request-Id": "t-gea"}})
	_, m := accessLine(t, out, "t-gea")
	assert.Equal(t, "GC123456-001", m["tenant.id"])
	apitest.Do(h, apitest.Request{Method: "GET", Path: "/eeg/" + ecId + "/lastRecordDate",
		Header: map[string]string{"Authorization": superuser, "tenant": "not a tenant", "X-Request-Id": "t-junk"}})
	_, m = accessLine(t, out, "t-junk")
	assert.NotContains(t, m, "tenant.id")
}

// TestAccessLineOfAReport: the line says whether time windows were asked for, the kind of period and the number of
// metering points, but neither which ones nor the client's text (platform#333).
func TestAccessLineOfAReport(t *testing.T) {
	seed(t)
	out := logcapture.Capture(t, "LOG_LEVEL=info")
	h := logging.AccessLog(apitest.Router())
	body := routes()[0].body
	windows := strings.Replace(body, `"meterDir"`, `"timeWindows":[{"key":"T1","from":"10:00","to":"14:00"}],"meterDir"`, 1)
	require.NotEqual(t, body, windows)

	for _, c := range []struct {
		id, body string
		status   int
		windows  bool
		period   string
	}{
		{"t-plain", body, 200, false, "YM"},
		{"t-windows", windows, 200, true, "YM"},
		{"t-period", strings.Replace(body, `"YM"`, `"secret text"`, 1), 200, false, "other"},
		{"t-lower", strings.Replace(body, `"YM"`, `"ym"`, 1), 200, false, "YM"},
	} {
		rec := apitest.Do(h, apitest.Request{Method: "POST", Path: "/eeg/v2/" + ecId + "/report", Body: c.body,
			Header: map[string]string{"Authorization": "Bearer " + apitest.AppToken([]string{tenant}, "superuser"), "tenant": tenant, "X-Request-Id": c.id}})
		require.Equal(t, c.status, rec.Code, c.id)
		line, m := accessLine(t, out, c.id)
		assert.Equal(t, c.windows, m["report.time_windows"], c.id)
		assert.Equal(t, c.period, m["report.period"], c.id)
		assert.EqualValues(t, 1, m["report.metering_points"], c.id)
		for _, s := range []string{meter, "P1", "secret text", ecId} {
			assert.NotContains(t, line, s, c.id)
		}
	}
}
