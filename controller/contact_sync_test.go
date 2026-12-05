package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CallTag/backend/config"
	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/model"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

func createActiveAuthHeaderForTest(t *testing.T, displayName string) (string, string) {
	t.Helper()
	t.Setenv("APP_ENV", "dev")
	t.Setenv("STAFF_ALLOW_MEMORY", "true")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("HASH_SALT", "0123456789abcdef")

	suffix := primitive.NewObjectID().Hex()
	u, err := config.FindOrCreateUser(context.Background(), "", displayName, "device-"+suffix)
	if err != nil {
		t.Fatalf("FindOrCreateUser failed: %v", err)
	}
	tok, _, err := helper.GenerateTokenWithVersion(u.ID.Hex(), u.PhoneHash, u.DisplayName, u.Role, u.TrustWeight, u.TokenVersion)
	if err != nil {
		t.Fatalf("GenerateTokenWithVersion failed: %v", err)
	}
	return "Bearer " + tok, u.ID.Hex()
}

func TestContactSyncEndpointsAuthValidationAndLookupMerge(t *testing.T) {
	config.ResetMemoryForTest()
	ResetContactSyncLimiterForTest()
	ResetLookupLimiterForTest()
	ResetStaffLoginLimiterForTest()

	auth1, uid1 := createActiveAuthHeaderForTest(t, "Budi Satu")
	auth2, _ := createActiveAuthHeaderForTest(t, "Siti Dua")
	guestToken, _, err := helper.GenerateToken("", "", "Tamu", "GUEST", 0.5)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Guest & unauthenticated wajib ditolak 401
	unauthReq := httptest.NewRequest(http.MethodPost, "/api/v1/contacts/sync", strings.NewReader(`{"contacts":[{"phone":"081234567890","label":"Test"}]}`))
	unauthRec := httptest.NewRecorder()
	ContactsSyncHandler(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d", unauthRec.Code)
	}

	guestReq := httptest.NewRequest(http.MethodPost, "/api/v1/contacts/sync", strings.NewReader(`{"contacts":[{"phone":"081234567890","label":"Test"}]}`))
	guestReq.Header.Set("Authorization", "Bearer "+guestToken)
	guestRec := httptest.NewRecorder()
	ContactsSyncHandler(guestRec, guestReq)
	if guestRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for GUEST, got %d", guestRec.Code)
	}

	// 2. Payload > 128 KiB -> 413 Request Entity Too Large
	oversized := `{"contacts":[{"phone":"081234567890","label":"` + strings.Repeat("a", MaxContactSyncBodyBytes+256) + `"}]}`
	overReq := httptest.NewRequest(http.MethodPost, "/api/v1/contacts/sync", strings.NewReader(oversized))
	overReq.Header.Set("Authorization", auth1)
	overRec := httptest.NewRecorder()
	ContactsSyncHandler(overRec, overReq)
	if overRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for >128KiB payload, got %d", overRec.Code)
	}

	// 3. > 500 items -> 400 Bad Request
	many := make([]model.ContactSyncItem, 501)
	for i := range many {
		many[i] = model.ContactSyncItem{Phone: fmt.Sprintf("0812%08d", i), Label: "Teman Kelas"}
	}
	manyBytes, _ := json.Marshal(model.ContactSyncRequest{Contacts: many})
	manyReq := httptest.NewRequest(http.MethodPost, "/api/v1/contacts/sync", bytes.NewReader(manyBytes))
	manyReq.Header.Set("Authorization", auth1)
	manyRec := httptest.NewRecorder()
	ContactsSyncHandler(manyRec, manyReq)
	if manyRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >500 items, got %d", manyRec.Code)
	}

	// 4. Sync valid oleh 2 pengguna dengan variasi spasi & huruf besar/kecil
	sync1Body := `{"sync_session_id":"s1","is_final_batch":true,"prune_removed":true,"contacts":[{"phone":"081288887777","label":"Dosen Pemweb"},{"phone":"081299887766","label":"Penipu Kurir"}]}`
	r1 := httptest.NewRequest(http.MethodPost, "/api/v1/contacts/sync", strings.NewReader(sync1Body))
	r1.Header.Set("Authorization", auth1)
	w1 := httptest.NewRecorder()
	ContactsSyncHandler(w1, r1)
	if w1.Code != http.StatusOK {
		t.Fatalf("sync1 failed: %d %s", w1.Code, w1.Body.String())
	}

	sync2Body := `{"sync_session_id":"s2","is_final_batch":true,"prune_removed":true,"contacts":[{"phone":"+6281288887777","label":"dosen  pemweb"}]}`
	r2 := httptest.NewRequest(http.MethodPost, "/api/v1/contacts/sync", strings.NewReader(sync2Body))
	r2.Header.Set("Authorization", auth2)
	w2 := httptest.NewRecorder()
	ContactsSyncHandler(w2, r2)
	if w2.Code != http.StatusOK {
		t.Fatalf("sync2 failed: %d %s", w2.Code, w2.Body.String())
	}

	// 5. Lookup sebagai tamu (no Auth) TIDAK boleh melihat tag kontak pribadi pada nomor CLEAN
	guestLookupReq := httptest.NewRequest(http.MethodGet, "/api/v1/phones/+6281288887777", nil)
	guestLookupRec := httptest.NewRecorder()
	LookupPhone(guestLookupRec, guestLookupReq)
	if guestLookupRec.Code != http.StatusOK {
		t.Fatalf("guest lookup failed: %d", guestLookupRec.Code)
	}
	var guestLookup struct {
		Data model.LookupResponse `json:"data"`
	}
	_ = json.Unmarshal(guestLookupRec.Body.Bytes(), &guestLookup)
	if guestLookup.Data.Found || len(guestLookup.Data.Tags) != 0 || guestLookup.Data.ContactTagCount != 0 {
		t.Fatalf("guest must NOT see private contact tags, got %+v", guestLookup.Data)
	}

	// 6. Lookup sebagai user terautentikasi melihat gabungan tag kontak tanpa duplikasi
	authLookupReq := httptest.NewRequest(http.MethodGet, "/api/v1/phones/+6281288887777", nil)
	authLookupReq.Header.Set("Authorization", auth1)
	authLookupRec := httptest.NewRecorder()
	LookupPhone(authLookupRec, authLookupReq)
	if authLookupRec.Code != http.StatusOK {
		t.Fatalf("auth lookup failed: %d", authLookupRec.Code)
	}
	var authLookup struct {
		Data model.LookupResponse `json:"data"`
	}
	_ = json.Unmarshal(authLookupRec.Body.Bytes(), &authLookup)
	if !authLookup.Data.Found || authLookup.Data.ReputationLevel != model.ReputationClean || authLookup.Data.RiskScore != 0 {
		t.Fatalf("expected Found CLEAN lookup for contact tag, got %+v", authLookup.Data)
	}
	if authLookup.Data.ContactTagCount != 2 || len(authLookup.Data.Tags) != 1 || authLookup.Data.Tags[0].Count != 2 {
		t.Fatalf("expected 1 deduplicated tag count=2 & contact_tag_count=2, got %+v", authLookup.Data)
	}

	// 7. Pada nomor DANGER_SCAM bawaan seed (+6281299887766), tag kontak tidak boleh menimpa RiskScore atau menjadikannya CLEAN
	scamReq := httptest.NewRequest(http.MethodGet, "/api/v1/phones/+6281299887766", nil)
	scamReq.Header.Set("Authorization", auth1)
	scamRec := httptest.NewRecorder()
	LookupPhone(scamRec, scamReq)
	var scamLookup struct {
		Data model.LookupResponse `json:"data"`
	}
	_ = json.Unmarshal(scamRec.Body.Bytes(), &scamLookup)
	if !scamLookup.Data.IsDanger {
		t.Fatalf("expected seeded scammer to remain IsDanger=true, got %+v", scamLookup.Data)
	}

	// 8. Admin Number Directory bisa menemukan nomor yang hanya punya tag kontak (+6281288887777) & mendukung filter
	page, err := config.ListAdminNumbersFiltered(context.Background(), "081288887777", "", "HAS_CONTACT_TAGS", 0)
	if err != nil || len(page.Items) == 0 || page.Items[0].Phone != "+6281288887777" || page.Items[0].ContactTagCount != 2 {
		t.Fatalf("expected admin numbers list HAS_CONTACT_TAGS to include contact-tag-only phone, got %+v err=%v", page, err)
	}

	// 9. Admin override CLEAR_CONTACT_TAGS menyembunyikan tag tanpa membuat dokumen phone_tags palsu,
	// dan muncul di filter SUPPRESSED lalu pulih kembali lewat UNSUPPRESS_CONTACT_TAGS.
	if _, err := config.OverrideAdminPhone(context.Background(), "+6281288887777", "CLEAR_CONTACT_TAGS", "permintaan pemilik nomor", "admin:1"); err != nil {
		t.Fatalf("CLEAR_CONTACT_TAGS override failed: %v", err)
	}
	if pt, _, _ := config.GetAdminPhone(context.Background(), "+6281288887777"); pt != nil {
		t.Fatalf("expected no synthetic phone_tags document created for CLEAR_CONTACT_TAGS, got %+v", pt)
	}
	supPage, err := config.ListAdminNumbersFiltered(context.Background(), "", "", "SUPPRESSED", 0)
	if err != nil || len(supPage.Items) != 1 || supPage.Items[0].Phone != "+6281288887777" || !supPage.Items[0].ContactTagsSuppressed {
		t.Fatalf("expected suppressed number in SUPPRESSED filter, got %+v err=%v", supPage, err)
	}
	supLookupReq := httptest.NewRequest(http.MethodGet, "/api/v1/phones/+6281288887777", nil)
	supLookupReq.Header.Set("Authorization", auth1)
	supLookupRec := httptest.NewRecorder()
	LookupPhone(supLookupRec, supLookupReq)
	var supLookup struct {
		Data model.LookupResponse `json:"data"`
	}
	_ = json.Unmarshal(supLookupRec.Body.Bytes(), &supLookup)
	if supLookup.Data.Found || len(supLookup.Data.Tags) != 0 {
		t.Fatalf("expected suppressed number to hide contact tags, got %+v", supLookup.Data)
	}
	if _, err := config.OverrideAdminPhone(context.Background(), "+6281288887777", "UNSUPPRESS_CONTACT_TAGS", "salah kunci oleh staf", "admin:1"); err != nil {
		t.Fatalf("UNSUPPRESS_CONTACT_TAGS override failed: %v", err)
	}
	unsupLookupReq := httptest.NewRequest(http.MethodGet, "/api/v1/phones/+6281288887777", nil)
	unsupLookupReq.Header.Set("Authorization", auth1)
	unsupLookupRec := httptest.NewRecorder()
	LookupPhone(unsupLookupRec, unsupLookupReq)
	var unsupLookup struct {
		Data model.LookupResponse `json:"data"`
	}
	_ = json.Unmarshal(unsupLookupRec.Body.Bytes(), &unsupLookup)
	if !unsupLookup.Data.Found || unsupLookup.Data.ContactTagCount != 2 {
		t.Fatalf("expected UNSUPPRESS_CONTACT_TAGS to restore contact tags, got %+v", unsupLookup.Data)
	}

	// Endpoint HTTP /api/v1/admin/numbers?contact_filter=... memvalidasi nilai filter
	adminSecret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	if err := config.CreateStaff(context.Background(), "diradmin", "AdminPassword123!", "ADMIN", adminSecret); err != nil {
		t.Fatalf("CreateStaff failed: %v", err)
	}
	adminCookie, _ := loginSeededStaff(t, "diradmin", "AdminPassword123!", adminSecret)
	validDirRec := staffReq(http.MethodGet, "/api/v1/admin/numbers?contact_filter=HAS_CONTACT_TAGS", nil, adminCookie, "")
	if validDirRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on HAS_CONTACT_TAGS filter, got %d %s", validDirRec.Code, validDirRec.Body.String())
	}
	badDirRec := staffReq(http.MethodGet, "/api/v1/admin/numbers?contact_filter=BOGUS", nil, adminCookie, "")
	if badDirRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid contact_filter, got %d %s", badDirRec.Code, badDirRec.Body.String())
	}
	expRec := staffReq(http.MethodGet, "/api/v1/admin/export?dataset=contact_tags_summary&format=csv", nil, adminCookie, "")
	if expRec.Code != http.StatusOK || !strings.Contains(expRec.Body.String(), "phone_e164,saver_count,suppressed,top_tag,top_tags") || !strings.Contains(expRec.Body.String(), "+6281288887777") {
		t.Fatalf("expected CSV contact_tags_summary export, got %d %s", expRec.Code, expRec.Body.String())
	}

	// 10. Status & DELETE /api/v1/contacts/sync + verify user sync reset
	stReq := httptest.NewRequest(http.MethodGet, "/api/v1/contacts/sync/status", nil)
	stReq.Header.Set("Authorization", auth1)
	stRec := httptest.NewRecorder()
	ContactsSyncStatusHandler(stRec, stReq)
	if stRec.Code != http.StatusOK {
		t.Fatalf("status endpoint failed: %d", stRec.Code)
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/contacts/sync", nil)
	delReq.Header.Set("Authorization", auth1)
	delRec := httptest.NewRecorder()
	ContactsSyncHandler(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete contacts failed: %d", delRec.Code)
	}
	statusAfter, _ := config.GetContactSyncStatus(context.Background(), uid1)
	if statusAfter.Enabled || statusAfter.TotalContributed != 0 {
		t.Fatalf("expected contact sync disabled and 0 after DELETE, got %+v", statusAfter)
	}

	// 11. Rate limit lookup 60/min untuk user login (anti-scraping tag kontak)
	ResetLookupLimiterForTest()
	for i := 0; i < lookupAuthedMaxPerWindow; i++ {
		if !allowRateWindow(&lookupRateMu, lookupRateWindows, "user:test-rate", time.Now().UTC(), lookupAuthedMaxPerWindow, lookupWindowDur, lookupMaxMapEntries) {
			t.Fatalf("lookup allowed fewer than %d requests: failed at %d", lookupAuthedMaxPerWindow, i)
		}
	}
	if allowRateWindow(&lookupRateMu, lookupRateWindows, "user:test-rate", time.Now().UTC(), lookupAuthedMaxPerWindow, lookupWindowDur, lookupMaxMapEntries) {
		t.Fatalf("expected request #%d within 1 min to be rate-limited", lookupAuthedMaxPerWindow+1)
	}
}
