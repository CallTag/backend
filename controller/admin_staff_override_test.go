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

func staffReq(method, path string, body any, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
	var rBody *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rBody = bytes.NewReader(raw)
	} else {
		rBody = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, "http://localhost"+path, rBody)
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:43210"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("Origin", "http://localhost")
	}
	rec := httptest.NewRecorder()
	AdminRoute(rec, req)
	return rec
}

func loginSeededStaff(t *testing.T, username, password, secret string) (*http.Cookie, string) {
	t.Helper()
	ResetStaffLoginLimiterForTest()
	code, err := helper.StaffTOTPCode(secret, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	rec := staffReq(http.MethodPost, "/api/v1/admin/login", map[string]string{
		"username":  username,
		"password":  password,
		"totp_code": code,
	}, nil, "")
	if rec.Code != 200 {
		t.Fatalf("login %s gagal: %d %s", username, rec.Code, rec.Body.String())
	}
	var sessionCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == helper.StaffCookieName {
			sessionCookie = c
		}
	}
	var parsed struct {
		Data model.StaffPrincipal `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
	return sessionCookie, parsed.Data.CSRFToken
}

func TestAdminStaffLifecycleAndLastAdminGuard(t *testing.T) {
	t.Setenv("APP_ENV", "dev")
	t.Setenv("STAFF_ALLOW_MEMORY", "true")
	config.ResetMemoryForTest()
	ResetStaffLoginLimiterForTest()

	adminSecret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	if err := config.CreateStaff(context.Background(), "rootadmin", "AdminPassword123!", "ADMIN", adminSecret); err != nil {
		t.Fatal(err)
	}
	adminCookie, adminCSRF := loginSeededStaff(t, "rootadmin", "AdminPassword123!", adminSecret)

	// 1. ADMIN buat akun MOD baru melalui API (otomatis generate TOTP).
	createRec := staffReq(http.MethodPost, "/api/v1/admin/staff", map[string]string{
		"username": "modbaru",
		"password": "ModPassword123!",
		"role":     "MOD",
		"reason":   "Penambahan moderator shift pagi",
	}, adminCookie, adminCSRF)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/admin/staff gagal: %d %s", createRec.Code, createRec.Body.String())
	}
	var created struct {
		Data struct {
			ID         string `json:"id"`
			Username   string `json:"username"`
			Role       string `json:"role"`
			Active     bool   `json:"active"`
			TOTPSecret string `json:"totp_secret"`
			OTPAuthURI string `json:"otpauth_uri"`
		} `json:"data"`
	}
	_ = json.Unmarshal(createRec.Body.Bytes(), &created)
	if created.Data.ID == "" || created.Data.TOTPSecret == "" || !strings.HasPrefix(created.Data.OTPAuthURI, "otpauth://totp/") {
		t.Fatalf("respons create staff tidak lengkap: %+v", created.Data)
	}

	// 2. List staff tidak boleh membocorkan password_hash maupun totp_secret.
	listRec := staffReq(http.MethodGet, "/api/v1/admin/staff", nil, adminCookie, "")
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/admin/staff gagal: %d %s", listRec.Code, listRec.Body.String())
	}
	if strings.Contains(listRec.Body.String(), "password_hash") || strings.Contains(listRec.Body.String(), created.Data.TOTPSecret) {
		t.Fatalf("daftar staf membocorkan rahasia: %s", listRec.Body.String())
	}

	// 3. modbaru bisa login dengan TOTP yang dibuat, tetapi ditolak 403 saat akses /admin/staff.
	modCookie, modCSRF := loginSeededStaff(t, "modbaru", "ModPassword123!", created.Data.TOTPSecret)
	modList := staffReq(http.MethodGet, "/api/v1/admin/staff", nil, modCookie, "")
	if modList.Code != http.StatusForbidden {
		t.Fatalf("MOD seharusnya 403 pada GET /api/v1/admin/staff, got %d", modList.Code)
	}

	// 4. Penjaga last-admin: rootadmin tidak boleh menonaktifkan atau menurunkan role dirinya sebagai satu-satunya ADMIN.
	rootStaff, _ := config.FindStaffByUsername(context.Background(), "rootadmin")
	selfDisable := staffReq(http.MethodPatch, "/api/v1/admin/staff/"+rootStaff.ID, map[string]any{
		"active": false,
		"reason": "Coba nonaktifkan diri sendiri",
	}, adminCookie, adminCSRF)
	if selfDisable.Code != http.StatusBadRequest {
		t.Fatalf("menonaktifkan admin terakhir harus 400, got %d %s", selfDisable.Code, selfDisable.Body.String())
	}
	selfDemote := staffReq(http.MethodPatch, "/api/v1/admin/staff/"+rootStaff.ID, map[string]any{
		"role":   "MOD",
		"reason": "Coba turunkan admin terakhir",
	}, adminCookie, adminCSRF)
	if selfDemote.Code != http.StatusBadRequest {
		t.Fatalf("menurunkan role admin terakhir harus 400, got %d %s", selfDemote.Code, selfDemote.Body.String())
	}

	// 5. Nonaktifkan modbaru -> sesi aktif modbaru langsung dicabut.
	disableRec := staffReq(http.MethodPatch, "/api/v1/admin/staff/"+created.Data.ID, map[string]any{
		"active": false,
		"reason": "Offboarding moderator",
	}, adminCookie, adminCSRF)
	if disableRec.Code != http.StatusOK {
		t.Fatalf("nonaktifkan modbaru gagal: %d %s", disableRec.Code, disableRec.Body.String())
	}
	checkModSess := staffReq(http.MethodGet, "/api/v1/admin/auth/session", nil, modCookie, "")
	if checkModSess.Code != http.StatusForbidden {
		t.Fatalf("sesi staf nonaktif seharusnya langsung tidak berlaku (403), got %d", checkModSess.Code)
	}

	// 6. Aktifkan kembali & reset TOTP modbaru.
	_ = staffReq(http.MethodPatch, "/api/v1/admin/staff/"+created.Data.ID, map[string]any{
		"active": true,
		"reason": "Reaktivasi moderator",
	}, adminCookie, adminCSRF)
	resetRec := staffReq(http.MethodPost, "/api/v1/admin/staff/"+created.Data.ID+"/reset-totp", map[string]string{
		"reason": "Perangkat autentikator hilang",
	}, adminCookie, adminCSRF)
	if resetRec.Code != http.StatusOK {
		t.Fatalf("reset TOTP gagal: %d %s", resetRec.Code, resetRec.Body.String())
	}
	var resetData struct {
		Data struct {
			TOTPSecret string `json:"totp_secret"`
			OTPAuthURI string `json:"otpauth_uri"`
		} `json:"data"`
	}
	_ = json.Unmarshal(resetRec.Body.Bytes(), &resetData)
	if resetData.Data.TOTPSecret == "" || resetData.Data.TOTPSecret == created.Data.TOTPSecret {
		t.Fatalf("reset TOTP harus menghasilkan rahasia baru: %+v", resetData.Data)
	}

	// 7. Ganti password mandiri staf.
	modCookie2, modCSRF2 := loginSeededStaff(t, "modbaru", "ModPassword123!", resetData.Data.TOTPSecret)
	_ = modCSRF
	pwWrong := staffReq(http.MethodPost, "/api/v1/admin/auth/password", map[string]string{
		"old_password": "SalahPassword123!",
		"new_password": "BaruPassword123!",
	}, modCookie2, modCSRF2)
	if pwWrong.Code != http.StatusUnauthorized {
		t.Fatalf("password lama salah harus 401, got %d", pwWrong.Code)
	}
	pwOK := staffReq(http.MethodPost, "/api/v1/admin/auth/password", map[string]string{
		"old_password": "ModPassword123!",
		"new_password": "BaruPassword123!",
	}, modCookie2, modCSRF2)
	if pwOK.Code != http.StatusOK {
		t.Fatalf("ganti password mandiri gagal: %d %s", pwOK.Code, pwOK.Body.String())
	}
}

func TestAdminPhoneOverrideDangerFilterAndExportAudit(t *testing.T) {
	t.Setenv("APP_ENV", "dev")
	t.Setenv("STAFF_ALLOW_MEMORY", "true")
	config.ResetMemoryForTest()
	ResetStaffLoginLimiterForTest()

	adminSecret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	modSecret := "MZXW6YTBOI6W23TBNFXGS3TBOI6W23TB"
	_ = config.CreateStaff(context.Background(), "overadmin", "AdminPassword123!", "ADMIN", adminSecret)
	_ = config.CreateStaff(context.Background(), "overmod", "ModPassword123!", "MOD", modSecret)
	adminCookie, adminCSRF := loginSeededStaff(t, "overadmin", "AdminPassword123!", adminSecret)
	modCookie, modCSRF := loginSeededStaff(t, "overmod", "ModPassword123!", modSecret)

	target := "+6281399900011"
	// MOD tidak boleh melakukan override reputasi manual.
	modOverride := staffReq(http.MethodPost, "/api/v1/admin/numbers/"+target+"/override", map[string]string{
		"action": "SET_BLACKLIST",
		"reason": "Coba override oleh MOD",
	}, modCookie, modCSRF)
	if modOverride.Code != http.StatusForbidden {
		t.Fatalf("MOD override harus 403, got %d", modOverride.Code)
	}

	// Nomor terverifikasi aktif tidak boleh masuk blacklist resmi.
	verBlacklist := staffReq(http.MethodPost, "/api/v1/admin/numbers/+628111500998/override", map[string]string{
		"action": "SET_BLACKLIST",
		"reason": "Coba blacklist nomor resmi",
	}, adminCookie, adminCSRF)
	if verBlacklist.Code != http.StatusBadRequest {
		t.Fatalf("blacklist nomor resmi harus 400, got %d %s", verBlacklist.Code, verBlacklist.Body.String())
	}

	// ADMIN set blacklist resmi -> nomor menjadi DANGER_SCAM.
	setBL := staffReq(http.MethodPost, "/api/v1/admin/numbers/"+target+"/override", map[string]string{
		"action": "SET_BLACKLIST",
		"reason": "Daftar hitam resmi Komdigi #2026-01",
	}, adminCookie, adminCSRF)
	if setBL.Code != http.StatusOK {
		t.Fatalf("SET_BLACKLIST gagal: %d %s", setBL.Code, setBL.Body.String())
	}
	pt, _, _ := config.GetAdminPhone(context.Background(), target)
	if pt == nil || !pt.IsOfficialBlacklisted || pt.ReputationLevel != model.ReputationDangerScam {
		t.Fatalf("SET_BLACKLIST tidak memperbarui reputasi: %+v", pt)
	}

	// ADMIN cabut blacklist resmi -> reputasi turun kembali.
	clearBL := staffReq(http.MethodPost, "/api/v1/admin/numbers/"+target+"/override", map[string]string{
		"action": "CLEAR_BLACKLIST",
		"reason": "Koreksi daftar hitam resmi",
	}, adminCookie, adminCSRF)
	if clearBL.Code != http.StatusOK {
		t.Fatalf("CLEAR_BLACKLIST gagal: %d %s", clearBL.Code, clearBL.Body.String())
	}
	pt2, _, _ := config.GetAdminPhone(context.Background(), target)
	if pt2 == nil || pt2.IsOfficialBlacklisted {
		t.Fatalf("CLEAR_BLACKLIST tidak mencabut flag: %+v", pt2)
	}

	// Export mencatat audit DATASET_EXPORT.
	expRec := staffReq(http.MethodGet, "/api/v1/admin/export?dataset=phone_tags&format=json", nil, adminCookie, "")
	if expRec.Code != http.StatusOK {
		t.Fatalf("export gagal: %d", expRec.Code)
	}
	auditRec := staffReq(http.MethodGet, "/api/v1/admin/audit?limit=20", nil, adminCookie, "")
	if !strings.Contains(auditRec.Body.String(), "DATASET_EXPORT") || !strings.Contains(auditRec.Body.String(), "PHONE_OVERRIDE") {
		t.Fatalf("audit tidak mencatat DATASET_EXPORT / PHONE_OVERRIDE: %s", auditRec.Body.String())
	}
}

