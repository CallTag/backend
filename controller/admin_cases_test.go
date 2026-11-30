package controller

import (
	"context"
	"encoding/json"
	"github.com/CallTag/backend/config"
	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/model"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAdminCasesAuthorizationAndVersionConflict(t *testing.T) {
	t.Setenv("APP_ENV", "dev")
	t.Setenv("STAFF_ALLOW_MEMORY", "true")
	config.ResetMemoryForTest()
	config.ResetStaffForTest()
	denied := httptest.NewRecorder()
	AdminCases(denied, httptest.NewRequest("GET", "/api/v1/admin/cases", nil))
	if denied.Code != 403 {
		t.Fatal(denied.Code)
	}
	ctx := context.Background()
	if err := config.CreateStaff(ctx, "queue", "a-long-test-password", "MOD", "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"); err != nil {
		t.Fatal(err)
	}
	staff, _ := config.FindStaffByUsername(ctx, "queue")
	raw, session, err := config.IssueStaffSession(ctx, staff, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := config.CreateDisputeCase(ctx, model.DisputeRequest{Phone: "+6287772223344", OwnerName: "Owner", Reason: "Wrong tag"}, "test:owner")
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name: helper.StaffCookieName, Value: raw})
		r.Header.Set("X-CSRF-Token", session.CSRFToken)
		w := httptest.NewRecorder()
		AdminCases(w, r)
		return w
	}
	if w := request("GET", "/api/v1/admin/cases?limit=501", ""); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, query := range []string{"offset=-1", "offset=abc", "overdue=invalid"} {
		if w := request("GET", "/api/v1/admin/cases?"+query, ""); w.Code != 400 {
			t.Errorf("invalid %s: %d %s", query, w.Code, w.Body.String())
		}
	}
	for _, tc := range []struct {
		query, want string
	}{
		{"type=DISPUTE&offset=1&limit=1", `"items":[]`},
		{"type=DISPUTE&offset=1&limit=1", `"total":1`},
		{"type=DISPUTE&overdue=true", `"items":[]`},
	} {
		if w := request("GET", "/api/v1/admin/cases?"+tc.query, ""); w.Code != 200 || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("query %s: expected %s in response, got %d %s", tc.query, tc.want, w.Code, w.Body.String())
		}
	}
	report, _, _, err := config.CreateReportWithIdempotency(ctx, model.SpamReport{
		PhoneE164: "+6287772223355", ReporterUserID: "private-reporter", CategoryCode: model.CategoryTelemarketing,
		CustomTag: "Penawaran", ReporterTrustSnapshot: 1,
	}, "private-idempotency-key")
	if err != nil {
		t.Fatal(err)
	}
	w := request("GET", "/api/v1/admin/cases?status=ACTIVE", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var payload struct {
		Data struct {
			RecentReports []model.AdminRecentReport `json:"recent_reports"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range payload.Data.RecentReports {
		if row.ID == report.ID && row.PhoneE164 == report.PhoneE164 {
			found = true
		}
	}
	if !found {
		t.Fatal("saved report absent from authenticated admin response")
	}
	if strings.Contains(w.Body.String(), "private-reporter") || strings.Contains(w.Body.String(), "private-idempotency-key") {
		t.Fatal("private report data leaked")
	}
	if w := request("GET", "/api/v1/admin/cases?type=DISPUTE", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "queue_count") {
		t.Fatal(w.Code, w.Body.String())
	}
	path := "/api/v1/admin/cases/" + c.DisputeID
	if w := request("PATCH", path, `{"version":1,"action":"ACCEPT","reason":""}`); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request("PATCH", path, `{"version":1,"outcome":"REJECTED","reason":"Evidence supports report"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request("PATCH", path, `{"version":1,"action":"ACCEPT","reason":"Different decision"}`); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
}
