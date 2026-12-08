package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CallTag/backend/config"
	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/model"
)

func TestFeedbackSubmissionRateLimitAndAdminWorkflow(t *testing.T) {
	config.ResetMemoryForTest()
	ResetFeedbackLimiterForTest()
	ResetStaffLoginLimiterForTest()

	t.Setenv("APP_ENV", "dev")
	t.Setenv("STAFF_ALLOW_MEMORY", "true")
	t.Setenv("STAFF_COOKIE_SECURE", "false")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("HASH_SALT", "0123456789abcdef")

	authHeader, _ := createActiveAuthHeaderForTest(t, "Rina Mahasiswa")

	// 1. User login mengirim feedback bernama -> 201 Created
	body1 := `{"category":"EVALUATION","rating":5,"ease_of_use_score":5,"tag_usefulness_score":5,"guard_usefulness_score":4,"favorite_features":["CONTACT_TAGS","ANTI_UNSAVED_CALL"],"comment":"Sangat terbantu melihat nama kontak teman dan memblokir nomor asing.","is_anonymous":false,"app_version":"2.0.0","device_model":"Samsung A54","android_version":"14"}`
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/feedback", strings.NewReader(body1))
	req1.Header.Set("Authorization", authHeader)
	req1.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	SubmitFeedback(rec1, req1)
	if rec1.Code != http.StatusCreated {
		t.Fatalf("expected 201 for logged user feedback, got %d (%s)", rec1.Code, rec1.Body.String())
	}
	var submitEnv1 struct {
		Data model.FeedbackSubmitResponse `json:"data"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &submitEnv1); err != nil {
		t.Fatal(err)
	}
	if submitEnv1.Data.AuthorLabel != "Rina Mahasiswa" || submitEnv1.Data.FeedbackID == "" {
		t.Fatalf("unexpected submit response: %+v", submitEnv1.Data)
	}

	// 2. Guest dengan X-Device-Id mengirim feedback anonim -> 201 Created
	guestBody := `{"category":"BUG_REPORT","rating":4,"comment":"Suara notifikasi mode fokus kadang masih bergetar.","is_anonymous":true}`
	reqGuest := httptest.NewRequest(http.MethodPost, "/api/v1/feedback", strings.NewReader(guestBody))
	reqGuest.Header.Set("X-Device-Id", "dev-guest-001")
	reqGuest.Header.Set("Content-Type", "application/json")
	recGuest := httptest.NewRecorder()
	SubmitFeedback(recGuest, reqGuest)
	if recGuest.Code != http.StatusCreated {
		t.Fatalf("expected 201 for guest feedback, got %d (%s)", recGuest.Code, recGuest.Body.String())
	}

	// 3. Rate limit user login maksimal 5 masukan per 24 jam (termasuk pengajuan tanpa komentar esai)
	noCommentReq := httptest.NewRequest(http.MethodPost, "/api/v1/feedback", strings.NewReader(`{"category":"UI_UX","rating":5}`))
	noCommentReq.Header.Set("Authorization", authHeader)
	noCommentRec := httptest.NewRecorder()
	SubmitFeedback(noCommentRec, noCommentReq)
	if noCommentRec.Code != http.StatusCreated {
		t.Fatalf("optional comment submission should succeed with 201, got %d (%s)", noCommentRec.Code, noCommentRec.Body.String())
	}
	for i := 0; i < 3; i++ {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/feedback", strings.NewReader(`{"category":"UI_UX","rating":5,"comment":"Masukan tambahan ke-`+string(rune('1'+i))+` untuk pengujian batas."}`))
		r.Header.Set("Authorization", authHeader)
		rec := httptest.NewRecorder()
		SubmitFeedback(rec, r)
		if rec.Code != http.StatusCreated {
			t.Fatalf("submission %d should succeed, got %d (%s)", i+2, rec.Code, rec.Body.String())
		}
	}
	overReq := httptest.NewRequest(http.MethodPost, "/api/v1/feedback", strings.NewReader(`{"category":"UI_UX","rating":5,"comment":"Masukan ke-6 yang harus kena batas harian."}`))
	overReq.Header.Set("Authorization", authHeader)
	overRec := httptest.NewRecorder()
	SubmitFeedback(overRec, overReq)
	if overRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 6th submission within 24h, got %d (%s)", overRec.Code, overRec.Body.String())
	}

	// 4. Staf MODERATOR tidak bisa akses admin panel tanpa login -> 403
	unauthAdminReq := httptest.NewRequest(http.MethodGet, "/api/v1/admin/feedback", nil)
	unauthAdminRec := httptest.NewRecorder()
	AdminRoute(unauthAdminRec, unauthAdminReq)
	if unauthAdminRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthenticated admin feedback, got %d", unauthAdminRec.Code)
	}

	// Login staf MODERATOR dan ADMIN
	ctx := context.Background()
	if err := config.CreateStaff(ctx, "mod-feedback", "secure-moderator-pass-123", "MODERATOR", "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"); err != nil {
		t.Fatal(err)
	}
	modStaff, err := config.FindStaffByUsername(ctx, "mod-feedback")
	if err != nil {
		t.Fatal(err)
	}
	modCookie, modSession, err := config.IssueStaffSession(ctx, modStaff, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	if err := config.CreateStaff(ctx, "admin-feedback", "secure-admin-pass-123", "ADMIN", "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"); err != nil {
		t.Fatal(err)
	}
	adminStaff, err := config.FindStaffByUsername(ctx, "admin-feedback")
	if err != nil {
		t.Fatal(err)
	}
	adminCookie, _, err := config.IssueStaffSession(ctx, adminStaff, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	// 5. MODERATOR membaca GET /api/v1/admin/feedback?category=EVALUATION
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/admin/feedback?category=EVALUATION", nil)
	listReq.AddCookie(&http.Cookie{Name: helper.StaffCookieName, Value: modCookie})
	listRec := httptest.NewRecorder()
	AdminRoute(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on list admin feedback, got %d (%s)", listRec.Code, listRec.Body.String())
	}
	var listEnv struct {
		Data model.FeedbackAdminListResponse `json:"data"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listEnv); err != nil {
		t.Fatal(err)
	}
	if listEnv.Data.Summary.TotalCount != 6 || listEnv.Data.Total != 1 {
		t.Fatalf("expected summary total 6 and filtered EVALUATION 1, got %+v", listEnv.Data)
	}

	// 6. PATCH tanpa CSRF ditolak 403, dengan CSRF sukses 200 & mencatat audit
	patchPayload := []byte(`{"status":"FOLLOWED_UP","admin_note":"Sudah dicek dan dimasukkan ke laporan BAB IV"}`)
	badPatchReq := httptest.NewRequest(http.MethodPatch, "/api/v1/admin/feedback/"+submitEnv1.Data.FeedbackID, bytes.NewReader(patchPayload))
	badPatchReq.AddCookie(&http.Cookie{Name: helper.StaffCookieName, Value: modCookie})
	badPatchRec := httptest.NewRecorder()
	AdminRoute(badPatchRec, badPatchReq)
	if badPatchRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF token, got %d", badPatchRec.Code)
	}

	patchReq := httptest.NewRequest(http.MethodPatch, "/api/v1/admin/feedback/"+submitEnv1.Data.FeedbackID, bytes.NewReader(patchPayload))
	patchReq.AddCookie(&http.Cookie{Name: helper.StaffCookieName, Value: modCookie})
	patchReq.Header.Set("X-CSRF-Token", modSession.CSRFToken)
	patchReq.Header.Set("Content-Type", "application/json")
	patchRec := httptest.NewRecorder()
	AdminRoute(patchRec, patchReq)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid PATCH feedback status, got %d (%s)", patchRec.Code, patchRec.Body.String())
	}

	// 7. Download laporan Markdown (.md) untuk MODERATOR
	mdReq := httptest.NewRequest(http.MethodGet, "/api/v1/admin/feedback/report", nil)
	mdReq.AddCookie(&http.Cookie{Name: helper.StaffCookieName, Value: modCookie})
	mdRec := httptest.NewRecorder()
	AdminRoute(mdRec, mdReq)
	if mdRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for markdown report, got %d (%s)", mdRec.Code, mdRec.Body.String())
	}
	if ct := mdRec.Header().Get("Content-Type"); !strings.Contains(ct, "text/markdown") {
		t.Fatalf("expected text/markdown content-type, got %q", ct)
	}
	if !strings.Contains(mdRec.Body.String(), "Sudah dicek dan dimasukkan ke laporan BAB IV") {
		t.Fatalf("markdown report missing admin note:\n%s", mdRec.Body.String())
	}

	// 8. Export CSV user_feedback untuk ADMIN
	csvReq := httptest.NewRequest(http.MethodGet, "/api/v1/admin/export?dataset=user_feedback&format=csv", nil)
	csvReq.AddCookie(&http.Cookie{Name: helper.StaffCookieName, Value: adminCookie})
	csvRec := httptest.NewRecorder()
	AdminRoute(csvRec, csvReq)
	if csvRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for CSV user_feedback export, got %d (%s)", csvRec.Code, csvRec.Body.String())
	}
	if ct := csvRec.Header().Get("Content-Type"); !strings.Contains(ct, "text/csv") {
		t.Fatalf("expected text/csv content-type, got %q", ct)
	}
	csvText := csvRec.Body.String()
	if !strings.Contains(csvText, "feedback_id") || !strings.Contains(csvText, "author_label") || !strings.Contains(csvText, submitEnv1.Data.FeedbackID) {
		t.Fatalf("unexpected CSV output:\n%s", csvText)
	}
}
