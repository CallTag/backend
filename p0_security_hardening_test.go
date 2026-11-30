package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CallTag/backend/config"
	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/model"
	"github.com/CallTag/backend/route"
)

func sampleTestJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: 15, G: 118, B: 110, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestP0_ConfirmDangerBlockedForActiveVerifiedNumber(t *testing.T) {
	initQATestStorage(t, "calltag_p0_verified_guard")
	ctx := context.Background()
	verifiedPhone := "+628111500998" // Aktif pada verified_numbers_seed.json (Halo BCA)

	if v, err := config.GetActiveVerifiedNumber(ctx, verifiedPhone, time.Now().UTC()); err != nil || v == nil {
		t.Fatalf("prasyarat gagal: nomor terverifikasi %s tidak aktif: v=%v err=%v", verifiedPhone, v, err)
	}

	// Kirim 6 laporan dari 6 akun unik terhadap nomor terverifikasi resmi.
	for i := 0; i < 6; i++ {
		tok := registerInstallIDForTest(t, "p0-ver-brigade-"+string(rune('a'+i)), "Brigade")
		rec := doJSONRoute(http.MethodPost, "/api/v1/reports", map[string]string{
			"phone":         verifiedPhone,
			"category_code": "APK_SNIFFING",
			"custom_tag":    "Brigade Iseng",
			"comment":       "Tuduhan palsu terhadap nomor resmi",
			"call_type":     "CELLULAR_CALL",
		}, map[string]string{"Authorization": "Bearer " + tok})
		if rec.Code != http.StatusCreated {
			t.Fatalf("laporan %d gagal: %d %s", i, rec.Code, rec.Body.String())
		}
	}

	// Nomor terverifikasi aktif tidak boleh menjadi PendingDangerReview maupun DANGER_SCAM.
	pt, _, err := config.GetAdminPhone(ctx, verifiedPhone)
	if err != nil || pt == nil {
		t.Fatalf("GetAdminPhone gagal: pt=%v err=%v", pt, err)
	}
	if pt.PendingDangerReview || pt.ReputationLevel == model.ReputationDangerScam {
		t.Fatalf("nomor terverifikasi aktif tidak boleh masuk PendingDangerReview/DANGER_SCAM: level=%s pending=%v", pt.ReputationLevel, pt.PendingDangerReview)
	}

	// Bahkan bila kasus REV_ ada secara historis, CONFIRM_DANGER wajib ditolak.
	q, err := config.ListAdminCases(ctx, "ACTIVE", "REPORT_REVIEW", verifiedPhone, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range q.Items {
		if c.SubmitterID == "system:scoring_gate" {
			_, decErr := config.DecideAdminCaseWithVerification(ctx, c.DisputeID, c.Version, "CONFIRM_DANGER", "Coba konfirmasi", "OFFICIAL_ADVISORY", "Catatan pemeriksaan minimal tiga puluh karakter untuk pengujian", "staff:mod")
			if decErr == nil {
				t.Fatalf("CONFIRM_DANGER lolos pada nomor terverifikasi aktif %s", verifiedPhone)
			}
		}
	}
}

func TestP0_AdminPhoneProfileRedactsAuditForModerator(t *testing.T) {
	initQATestStorage(t, "calltag_p0_mod_audit")
	tok := registerInstallIDForTest(t, "p0-audit-reporter", "Pelapor")
	target := "+6281355500112"

	rec := doJSONRoute(http.MethodPost, "/api/v1/reports", map[string]string{
		"phone":          target,
		"category_code":  "PINJOL_DC",
		"custom_tag":     "Pinjol Teror",
		"comment":        "Meneror kontak darurat",
		"call_type":      "WHATSAPP_CALL",
		"occurred_on":    time.Now().UTC().Format("2006-01-02"),
		"evidence_image": base64.StdEncoding.EncodeToString(sampleTestJPEG(t)),
	}, map[string]string{"Authorization": "Bearer " + tok})
	if rec.Code != http.StatusCreated {
		t.Fatalf("laporan gagal: %d %s", rec.Code, rec.Body.String())
	}

	modCookie, modCSRF := loginTestStaffHTTP(t, "p0-mod-secret", "MOD")
	adminCookie, _ := loginTestStaffHTTP(t, "p0-admin-secret", "ADMIN")

	qRec := doJSONRoute(http.MethodGet, "/api/v1/admin/cases?type=REPORT_REVIEW&q="+target, nil, nil, modCookie)
	var q struct {
		Data model.AdminCaseQueue `json:"data"`
	}
	_ = json.Unmarshal(qRec.Body.Bytes(), &q)
	if len(q.Data.Items) == 0 {
		t.Fatal("kasus REPORT_REVIEW tidak ditemukan")
	}
	decRec := doJSONRoute(http.MethodPatch, "/api/v1/admin/cases/"+q.Data.Items[0].DisputeID, map[string]interface{}{
		"version": q.Data.Items[0].Version,
		"action":  "REJECT",
		"reason":  "Ditolak untuk uji audit",
	}, map[string]string{"X-CSRF-Token": modCSRF, "Origin": "http://localhost:8080"}, modCookie)
	if decRec.Code != http.StatusOK {
		t.Fatalf("keputusan gagal: %d %s", decRec.Code, decRec.Body.String())
	}

	// MOD tidak boleh melihat field sensitif AuditLog (actor/before_hash/after_hash) di profil nomor.
	modProf := doJSONRoute(http.MethodGet, "/api/v1/admin/numbers/"+target, nil, nil, modCookie)
	if modProf.Code != http.StatusOK {
		t.Fatalf("MOD profil nomor gagal: %d %s", modProf.Code, modProf.Body.String())
	}
	modBody := modProf.Body.String()
	if strings.Contains(modBody, `"actor"`) || strings.Contains(modBody, `"before_hash"`) || strings.Contains(modBody, `"after_hash"`) {
		t.Fatalf("MOD menerima AuditLog mentah pada profil nomor: %s", modBody)
	}
	if !strings.Contains(modBody, `"has_evidence":true`) {
		t.Fatalf("Profil nomor staf harus menyertakan metadata bukti laporan: %s", modBody)
	}

	// ADMIN tetap melihat audit penuh.
	adminProf := doJSONRoute(http.MethodGet, "/api/v1/admin/numbers/"+target, nil, nil, adminCookie)
	if adminProf.Code != http.StatusOK || !strings.Contains(adminProf.Body.String(), `"actor"`) {
		t.Fatalf("ADMIN seharusnya melihat audit penuh: %d %s", adminProf.Code, adminProf.Body.String())
	}
}

func TestP0_DisputeGetBlocksInternalCasesRedactsOwnerAndIgnoresDeviceRole(t *testing.T) {
	initQATestStorage(t, "calltag_p0_dispute_idor")
	tok := registerInstallIDForTest(t, "p0-disp-reporter", "Pelapor")
	repRec := doJSONRoute(http.MethodPost, "/api/v1/reports", map[string]string{
		"phone":         "081355500221",
		"category_code": "SOCIAL_ENG",
		"custom_tag":    "Penipu Hadiah",
		"comment":       "Meminta transfer pajak hadiah",
		"call_type":     "CELLULAR_CALL",
	}, map[string]string{"Authorization": "Bearer " + tok})
	if repRec.Code != http.StatusCreated {
		t.Fatalf("report gagal: %d %s", repRec.Code, repRec.Body.String())
	}
	var repResp struct {
		Data struct {
			ReportID string `json:"report_id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(repRec.Body.Bytes(), &repResp)
	if repResp.Data.ReportID == "" {
		t.Fatalf("report_id kosong: %s", repRec.Body.String())
	}

	// 1. Kasus internal RPT_<report_id> tidak boleh terbaca melalui GET /api/v1/disputes/{id}.
	peekInternal := doJSONRoute(http.MethodGet, "/api/v1/disputes/RPT_"+repResp.Data.ReportID, nil, nil)
	if peekInternal.Code != http.StatusNotFound {
		t.Fatalf("GET /api/v1/disputes/RPT_... wajib 404, got %d: %s", peekInternal.Code, peekInternal.Body.String())
	}

	// 2. Bacaan publik tanpa tracking token harus meredaksi owner_name & reason.
	dispRec := doJSONRoute(http.MethodPost, "/api/v1/disputes", map[string]string{
		"phone":       "081355500221",
		"owner_name":  "Budi Santoso Pribadi",
		"reason":      "Bukti kepemilikan rahasia",
		"contact_ref": "budi@example.test",
	}, map[string]string{"X-Device-Id": "p0-guest-dev"})
	if dispRec.Code != http.StatusCreated {
		t.Fatalf("submit dispute gagal: %d %s", dispRec.Code, dispRec.Body.String())
	}
	var disp struct {
		Data model.DisputeResponse `json:"data"`
	}
	_ = json.Unmarshal(dispRec.Body.Bytes(), &disp)

	pubGet := doJSONRoute(http.MethodGet, "/api/v1/disputes/"+disp.Data.DisputeID, nil, nil)
	if pubGet.Code != http.StatusOK {
		t.Fatalf("bacaan publik dispute gagal: %d", pubGet.Code)
	}
	if strings.Contains(pubGet.Body.String(), "Budi Santoso") || strings.Contains(pubGet.Body.String(), "Bukti kepemilikan") {
		t.Fatalf("bacaan publik dispute membocorkan owner_name/reason: %s", pubGet.Body.String())
	}

	// 3. Device JWT dengan role ADMIN palsu tidak boleh membuka reason/owner_name.
	forgedAdminJWT, _, err := helper.GenerateTokenWithVersion("fake-user-id", "", "Fake Admin", "ADMIN", 1.0, 1)
	if err != nil {
		t.Fatal(err)
	}
	forgedGet := doJSONRoute(http.MethodGet, "/api/v1/disputes/"+disp.Data.DisputeID, nil, map[string]string{
		"Authorization": "Bearer " + forgedAdminJWT,
	})
	if strings.Contains(forgedGet.Body.String(), "Budi Santoso") || strings.Contains(forgedGet.Body.String(), "Bukti kepemilikan") {
		t.Fatalf("Device JWT role ADMIN berhasil membocorkan detail sanggahan: %s", forgedGet.Body.String())
	}

	// 4. Dengan X-Tracking-Token sah, owner_name & reason tampil.
	tokGet := doJSONRoute(http.MethodGet, "/api/v1/disputes/"+disp.Data.DisputeID, nil, map[string]string{
		"X-Tracking-Token": disp.Data.TrackingToken,
	})
	if tokGet.Code != http.StatusOK || !strings.Contains(tokGet.Body.String(), "Budi Santoso") || !strings.Contains(tokGet.Body.String(), "Bukti kepemilikan") {
		t.Fatalf("X-Tracking-Token sah gagal membuka detail sanggahan: %d %s", tokGet.Code, tokGet.Body.String())
	}
}

func TestP0_DeleteAccountScrubsDisputePIIAndPreventsSybilLoop(t *testing.T) {
	initQATestStorage(t, "calltag_p0_sybil_pdp")
	ctx := context.Background()
	target := "+6281355500333"
	sub := "google-sub-sybil-test-01"

	// 1. User login, kirim laporan & sanggahan, lalu hapus akun.
	createUser := func(name string) (model.User, error) {
		if config.MongoConnected {
			return config.FindOrCreateGoogleUser(ctx, sub, name, "sybil@example.test")
		}
		return config.FindOrCreateUser(ctx, "", name, "sybil-device-01")
	}
	u1, err := createUser("Sybil One")
	if err != nil {
		t.Fatal(err)
	}
	jwt1, _, err := helper.GenerateTokenWithVersion(u1.ID.Hex(), "", u1.DisplayName, u1.Role, u1.TrustWeight, u1.TokenVersion)
	if err != nil {
		t.Fatal(err)
	}
	r1 := doJSONRoute(http.MethodPost, "/api/v1/reports", map[string]string{
		"phone":         target,
		"category_code": "APK_SNIFFING",
		"custom_tag":    "Kurir Palsu",
		"comment":       "Mengirim file APK",
		"call_type":     "WHATSAPP_CHAT",
	}, map[string]string{"Authorization": "Bearer " + jwt1})
	if r1.Code != http.StatusCreated {
		t.Fatalf("laporan 1 gagal: %d %s", r1.Code, r1.Body.String())
	}
	d1 := doJSONRoute(http.MethodPost, "/api/v1/disputes", map[string]string{
		"phone":       target,
		"owner_name":  "Nama Pribadi Pelapor",
		"reason":      "Sanggahan pribadi",
		"contact_ref": "pribadi@example.test",
	}, map[string]string{"Authorization": "Bearer " + jwt1})
	if d1.Code != http.StatusCreated {
		t.Fatalf("sanggahan gagal: %d %s", d1.Code, d1.Body.String())
	}
	var disp struct {
		Data model.DisputeResponse `json:"data"`
	}
	_ = json.Unmarshal(d1.Body.Bytes(), &disp)

	delRec := doJSONRoute(http.MethodDelete, "/api/v1/me", nil, map[string]string{"Authorization": "Bearer " + jwt1})
	if delRec.Code != http.StatusAccepted {
		t.Fatalf("DELETE /api/v1/me gagal: %d %s", delRec.Code, delRec.Body.String())
	}

	// Cek UU PDP: sanggahan milik akun terhapus harus dibersihkan PII kontak & submitter_id-nya.
	modCase, err := config.GetDisputeCaseByID(ctx, disp.Data.DisputeID)
	if err != nil {
		t.Fatal(err)
	}
	if modCase.SubmitterID == "user:"+u1.ID.Hex() || modCase.ContactRef != "" {
		t.Fatalf("PII sanggahan belum dibersihkan saat DELETE /api/v1/me: submitter=%q contact_ref=%q", modCase.SubmitterID, modCase.ContactRef)
	}

	// 2. Login ulang dengan identitas yang sama dan coba kirim laporan lagi ke nomor yang sama (Sybil loop).
	u2, err := createUser("Sybil Two")
	if err != nil {
		t.Fatal(err)
	}
	jwt2, _, err := helper.GenerateTokenWithVersion(u2.ID.Hex(), "", u2.DisplayName, u2.Role, u2.TrustWeight, u2.TokenVersion)
	if err != nil {
		t.Fatal(err)
	}
	r2 := doJSONRoute(http.MethodPost, "/api/v1/reports", map[string]string{
		"phone":         target,
		"category_code": "APK_SNIFFING",
		"custom_tag":    "Kurir Palsu 2",
		"comment":       "Ulangi laporan via akun baru",
		"call_type":     "WHATSAPP_CHAT",
	}, map[string]string{"Authorization": "Bearer " + jwt2})
	if r2.Code != http.StatusOK && r2.Code != http.StatusCreated {
		t.Fatalf("unexpected status on relogin report: %d %s", r2.Code, r2.Body.String())
	}

	// Jumlah unique_reporters tidak boleh bertambah menjadi 2 dari google_sub yang sama!
	lookup := doJSONRoute(http.MethodGet, "/api/v1/phones/"+target, nil, nil)
	var lookResp struct {
		Data model.LookupResponse `json:"data"`
	}
	_ = json.Unmarshal(lookup.Body.Bytes(), &lookResp)
	if lookResp.Data.UniqueReporters > 1 {
		t.Fatalf("Sybil loop berhasil menaikkan unique_reporters menjadi %d dari satu google_sub yang sama", lookResp.Data.UniqueReporters)
	}
}

func TestP0_HTTPServerHardenedTimeoutsAndSecurityHeaders(t *testing.T) {
	srv := newHTTPServer("8080", http.HandlerFunc(route.URL))
	if srv.ReadHeaderTimeout <= 0 || srv.ReadTimeout <= 0 || srv.WriteTimeout <= 0 || srv.IdleTimeout <= 0 {
		t.Fatalf("http.Server wajib memiliki timeout eksplisit: %+v", srv)
	}

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/healthz gagal: %d", rec.Code)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("header keamanan standar belum terpasang: %+v", rec.Header())
	}
}

func TestP2_MongoStaffManagementAndPhoneOverride(t *testing.T) {
	initQATestStorage(t, "calltag_qa_p2_staff_override")
	adminCookie, adminCSRF := loginTestStaffHTTP(t, "p2-mongo-admin", "ADMIN")

	// 1. Buat akun MOD via endpoint MongoDB
	createRec := doJSONRoute(http.MethodPost, "/api/v1/admin/staff", map[string]string{
		"username": "p2-mongo-mod",
		"password": "ModPasswordMongo#2026",
		"role":     "MOD",
		"reason":   "Tambah moderator uji MongoDB",
	}, map[string]string{"X-CSRF-Token": adminCSRF, "Origin": "http://localhost:8080"}, adminCookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/admin/staff gagal: %d %s", createRec.Code, createRec.Body.String())
	}
	var created struct {
		Data model.StaffProvisionResponse `json:"data"`
	}
	_ = json.Unmarshal(createRec.Body.Bytes(), &created)
	if created.Data.ID == "" || created.Data.TOTPSecret == "" {
		t.Fatalf("respons pembuatan staf tidak lengkap: %+v", created.Data)
	}

	// 2. Uji override SET_BLACKLIST lalu CLEAR_BLACKLIST di MongoDB
	overrideSet := doJSONRoute(http.MethodPost, "/api/v1/admin/numbers/+6281999112233/override", map[string]string{
		"action": "SET_BLACKLIST",
		"reason": "Konfirmasi laporan resmi blacklist MongoDB",
	}, map[string]string{"X-CSRF-Token": adminCSRF, "Origin": "http://localhost:8080"}, adminCookie)
	if overrideSet.Code != http.StatusOK {
		t.Fatalf("SET_BLACKLIST MongoDB gagal: %d %s", overrideSet.Code, overrideSet.Body.String())
	}
	lookupBlack := doJSONRoute(http.MethodGet, "/api/v1/phones/+6281999112233", nil, nil)
	var look1 struct {
		Data model.LookupResponse `json:"data"`
	}
	_ = json.Unmarshal(lookupBlack.Body.Bytes(), &look1)
	if !look1.Data.IsOfficialBlacklisted || look1.Data.ReputationLevel != model.ReputationDangerScam {
		t.Fatalf("SET_BLACKLIST MongoDB tidak terefleksi di lookup: %+v", look1.Data)
	}

	overrideClear := doJSONRoute(http.MethodPost, "/api/v1/admin/numbers/+6281999112233/override", map[string]string{
		"action": "CLEAR_BLACKLIST",
		"reason": "Koreksi pencabutan blacklist MongoDB",
	}, map[string]string{"X-CSRF-Token": adminCSRF, "Origin": "http://localhost:8080"}, adminCookie)
	if overrideClear.Code != http.StatusOK {
		t.Fatalf("CLEAR_BLACKLIST MongoDB gagal: %d %s", overrideClear.Code, overrideClear.Body.String())
	}

	// 3. Uji reset TOTP + nonaktifkan MOD di MongoDB
	resetRec := doJSONRoute(http.MethodPost, "/api/v1/admin/staff/"+created.Data.ID+"/reset-totp", map[string]string{
		"reason": "Ganti HP autentikator MongoDB",
	}, map[string]string{"X-CSRF-Token": adminCSRF, "Origin": "http://localhost:8080"}, adminCookie)
	if resetRec.Code != http.StatusOK {
		t.Fatalf("reset-totp MongoDB gagal: %d %s", resetRec.Code, resetRec.Body.String())
	}

	inactive := false
	patchRec := doJSONRoute(http.MethodPatch, "/api/v1/admin/staff/"+created.Data.ID, map[string]any{
		"active": inactive,
		"reason": "Nonaktifkan moderator uji MongoDB",
	}, map[string]string{"X-CSRF-Token": adminCSRF, "Origin": "http://localhost:8080"}, adminCookie)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH /api/v1/admin/staff/{id} MongoDB gagal: %d %s", patchRec.Code, patchRec.Body.String())
	}
}

func TestP3_CorsAllowlistEnforcement(t *testing.T) {
	initQATestStorage(t, "calltag_qa_p3_cors")

	// Default tanpa CORS_ALLOWED_ORIGINS -> wildcard *
	t.Setenv("CORS_ALLOWED_ORIGINS", "")
	recDefault := doJSONRoute(http.MethodGet, "/health", nil, map[string]string{"Origin": "https://anything.example"})
	if got := recDefault.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("default CORS diharapkan *, dapat %q", got)
	}

	// Dengan CORS_ALLOWED_ORIGINS -> hanya izinkan origin cocok
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://calltag.github.io, https://docs.calltag.id")
	recAllowed := doJSONRoute(http.MethodGet, "/health", nil, map[string]string{"Origin": "https://calltag.github.io"})
	if got := recAllowed.Header().Get("Access-Control-Allow-Origin"); got != "https://calltag.github.io" {
		t.Fatalf("origin diizinkan gagal cocok: %q", got)
	}
	if !strings.Contains(recAllowed.Header().Get("Vary"), "Origin") {
		t.Fatalf("Vary: Origin wajib dipasang saat CORS allowlist aktif, dapat %q", recAllowed.Header().Get("Vary"))
	}

	recBlocked := doJSONRoute(http.MethodGet, "/health", nil, map[string]string{"Origin": "https://evil.example"})
	if got := recBlocked.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("origin tidak terdaftar tidak boleh diberi Access-Control-Allow-Origin, dapat %q", got)
	}
}

func TestP3_ReportQuotaRejectsBeforeEvidenceDecode(t *testing.T) {
	initQATestStorage(t, "calltag_qa_p3_quota_order")
	reg := doJSONRoute(http.MethodPost, "/api/v1/auth/device", map[string]string{
		"install_id":   "inst-p3-quota-order",
		"display_name": "Quota Order Tester",
	}, nil)
	if reg.Code != http.StatusOK {
		t.Fatalf("auth device gagal: %d %s", reg.Code, reg.Body.String())
	}
	var env map[string]any
	_ = json.Unmarshal(reg.Body.Bytes(), &env)
	tok := env["data"].(map[string]any)["token"].(string)

	// Habiskan kuota 3 laporan per 5 menit
	for i := 1; i <= 3; i++ {
		rec := doJSONRoute(http.MethodPost, "/api/v1/reports", map[string]string{
			"phone":         "08137777000" + string(rune('0'+i)),
			"category_code": "TELEMARKETING",
			"custom_tag":    "Spam Uji",
		}, map[string]string{"Authorization": "Bearer " + tok})
		if rec.Code != http.StatusCreated {
			t.Fatalf("laporan #%d gagal: %d %s", i, rec.Code, rec.Body.String())
		}
	}

	// Laporan ke-4 mengirim evidence_image rusak: harus ditolak 429 (kuota) SEBELUM decode JPEG (bukan 400).
	rec4 := doJSONRoute(http.MethodPost, "/api/v1/reports", map[string]string{
		"phone":          "081377770009",
		"category_code":  "TELEMARKETING",
		"custom_tag":     "Spam Uji 4",
		"evidence_image": "!!!bukan-base64-jpeg!!!",
	}, map[string]string{"Authorization": "Bearer " + tok})
	if rec4.Code != http.StatusTooManyRequests {
		t.Fatalf("laporan ke-4 saat kuota habis harus ditolak 429 sebelum decode JPEG, dapat %d: %s", rec4.Code, rec4.Body.String())
	}
}

func TestP3_GuestDisputeIPRateLimitBlocksRotatingDeviceIds(t *testing.T) {
	initQATestStorage(t, "calltag_qa_p3_guest_dispute_ip")
	for i := 0; i < 15; i++ {
		phone := "08138888" + strings.Repeat("0", 4-len(strconv.Itoa(i))) + strconv.Itoa(i)
		rec := doJSONRoute(http.MethodPost, "/api/v1/disputes", map[string]string{
			"phone":      phone,
			"owner_name": "Pemilik Tamu",
			"reason":     "Uji batas IP sanggahan tamu",
		}, map[string]string{"X-Device-Id": "rotating-guest-" + strconv.Itoa(i)})
		if rec.Code != http.StatusCreated {
			t.Fatalf("sanggahan tamu #%d gagal: %d %s", i+1, rec.Code, rec.Body.String())
		}
	}

	// Permintaan ke-16 dengan X-Device-Id baru dari IP sama wajib ditolak 429.
	rec16 := doJSONRoute(http.MethodPost, "/api/v1/disputes", map[string]string{
		"phone":      "081388889999",
		"owner_name": "Pemilik Tamu Flood",
		"reason":     "Flood via rotasi X-Device-Id",
	}, map[string]string{"X-Device-Id": "rotating-guest-flood"})
	if rec16.Code != http.StatusTooManyRequests {
		t.Fatalf("flood sanggahan tamu dengan X-Device-Id acak wajib diblokir 429, dapat %d: %s", rec16.Code, rec16.Body.String())
	}
}
