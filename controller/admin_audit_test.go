package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/CallTag/backend/config"
	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/model"
)

func auditStaffRequest(t *testing.T, role string) func(string) *httptest.ResponseRecorder {
	t.Helper()
	ctx := context.Background()
	username := strings.ToLower(role) + "-audit"
	if err := config.CreateStaff(ctx, username, "a-long-test-password", role, "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"); err != nil {
		t.Fatal(err)
	}
	staff, err := config.FindStaffByUsername(ctx, username)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := config.IssueStaffSession(ctx, staff, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return func(path string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.AddCookie(&http.Cookie{Name: helper.StaffCookieName, Value: token})
		response := httptest.NewRecorder()
		AdminRoute(response, request)
		return response
	}
}

func resetAuditTest(t *testing.T) {
	t.Helper()
	t.Setenv("APP_ENV", "dev")
	t.Setenv("STAFF_ALLOW_MEMORY", "true")
	config.ResetMemoryForTest()
	config.ResetStaffForTest()
	t.Cleanup(config.ResetMemoryForTest)
	t.Cleanup(config.ResetStaffForTest)
}

func TestAdminAuditFiltersBeforePagination(t *testing.T) {
	resetAuditTest(t)
	request := auditStaffRequest(t, "ADMIN")
	ctx := context.Background()
	add := func(actor, action, target string) {
		t.Helper()
		if err := config.RecordAdminAudit(ctx, actor, action, target, "Reviewed", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	const endpoint = "/api/v1/admin/audit?"
	const target = "DSP_example"
	add("reviewer", "ACCEPT", target)
	add("reviewer", "NEEDS_INFO", target)
	add("other", "REJECT", target)
	for i := 0; i < 501; i++ {
		add("reviewer", "REJECT", "DSP_example_suffix")
	}
	filter := endpoint + "actor=reviewer&target=" + target + "&limit=1"
	read := func(path string, action string) (model.AuditLog, string) {
		t.Helper()
		response := request(path)
		var payload struct {
			Data []model.AuditLog `json:"data"`
		}
		err := json.Unmarshal(response.Body.Bytes(), &payload)
		if response.Code != http.StatusOK || err != nil || len(payload.Data) != 1 || payload.Data[0].Action != action || payload.Data[0].Target != target {
			t.Fatalf("want %s audit for %s, got %d %s", action, target, response.Code, response.Body.String())
		}
		return payload.Data[0], response.Header().Get("X-Next-Cursor")
	}
	first, cursor := read(filter, "NEEDS_INFO")
	if cursor == "" {
		t.Fatal("first page has no next cursor")
	}
	add("reviewer", "REJECT", target)
	if _, next := read(filter+"&cursor="+url.QueryEscape(cursor), "ACCEPT"); next != "" {
		t.Fatalf("last page has extra cursor: %q", next)
	}
	boundary := url.QueryEscape(first.CreatedAt.Format(time.RFC3339Nano))
	if _, next := read(filter+"&from="+boundary+"&to="+boundary, "NEEDS_INFO"); next != "" {
		t.Fatalf("exact date range has extra cursor: %q", next)
	}
	for _, query := range []string{"from=invalid", "from=2026-11-28T00:00:00Z&to=2026-11-27T00:00:00Z", "cursor=invalid"} {
		if response := request(endpoint + query); response.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d %s", query, response.Code, response.Body.String())
		}
	}
}

func TestAdminCaseAuditOnlyIncludesSelectedCaseAndWithholdsGlobalFields(t *testing.T) {
	resetAuditTest(t)
	request := auditStaffRequest(t, "MOD")
	ctx := context.Background()
	first, _, err := config.CreateDisputeCase(ctx, model.DisputeRequest{
		Phone: "+6287772223344", OwnerName: "Owner", Reason: "Wrong tag",
	}, "test:owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.DecideAdminCase(ctx, first.DisputeID, 1, "NEEDS_INFO", "Need additional evidence", "private-staff-id"); err != nil {
		t.Fatal(err)
	}
	if _, err := config.DecideAdminCase(ctx, first.DisputeID, 2, "REJECT", "Report corroborated", "private-staff-id"); err != nil {
		t.Fatal(err)
	}
	if err := config.RecordAdminAudit(ctx, "private-staff-id", "ACCEPT", first.DisputeID+"_other", "Unrelated audit", nil, nil); err != nil {
		t.Fatal(err)
	}
	response := request("/api/v1/admin/cases/" + first.ID.Hex())
	var payload struct {
		Data struct {
			Audit []struct {
				Action string    `json:"action"`
				Reason string    `json:"reason"`
				Time   time.Time `json:"created_at"`
			} `json:"audit"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	audit := payload.Data.Audit
	if response.Code != http.StatusOK || len(audit) != 2 || audit[0].Action != "REJECT" || audit[0].Reason != "Report corroborated" || audit[0].Time.IsZero() || audit[1].Action != "NEEDS_INFO" {
		t.Fatalf("case history missing or out of order: %d %s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	for _, private := range []string{"private-staff-id", "before_hash", "after_hash", "Unrelated audit"} {
		if strings.Contains(body, private) {
			t.Errorf("case detail exposes %q", private)
		}
	}
	if global := request("/api/v1/admin/audit"); global.Code != http.StatusForbidden {
		t.Fatalf("moderator can read admin audit: %d %s", global.Code, global.Body.String())
	}
}
