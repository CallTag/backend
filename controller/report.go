package controller

import (
	"context"
	"crypto/hmac"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/CallTag/backend/config"
	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/model"
)

type guestDisputeWindow struct {
	Start time.Time
	Count int
}

var (
	guestDisputeMu      sync.Mutex
	guestDisputeWindows = map[string]guestDisputeWindow{}
)

const (
	guestDisputeMaxPerWindow  = 15
	guestDisputeWindowDur     = 15 * time.Minute
	guestDisputeMaxMapEntries = 10000
)

func ResetGuestDisputeLimiterForTest() {
	guestDisputeMu.Lock()
	defer guestDisputeMu.Unlock()
	guestDisputeWindows = map[string]guestDisputeWindow{}
}

func allowGuestDisputeIP(r *http.Request, now time.Time) bool {
	ip := staffClientIP(r)
	guestDisputeMu.Lock()
	defer guestDisputeMu.Unlock()
	for k, v := range guestDisputeWindows {
		if !now.Before(v.Start.Add(guestDisputeWindowDur)) {
			delete(guestDisputeWindows, k)
		}
	}
	win, exists := guestDisputeWindows[ip]
	if !exists && len(guestDisputeWindows) >= guestDisputeMaxMapEntries {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range guestDisputeWindows {
			if oldestKey == "" || v.Start.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.Start
			}
		}
		if oldestKey != "" {
			delete(guestDisputeWindows, oldestKey)
		}
	}
	if !exists || !now.Before(win.Start.Add(guestDisputeWindowDur)) {
		guestDisputeWindows[ip] = guestDisputeWindow{Start: now, Count: 1}
		return true
	}
	if win.Count >= guestDisputeMaxPerWindow {
		return false
	}
	win.Count++
	guestDisputeWindows[ip] = win
	return true
}

// SubmitReport menangani POST /api/v1/reports untuk mengirim laporan spam/scam & tag nama baru.
func SubmitReport(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		helper.SetCORS(w)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		helper.WriteError(w, http.StatusMethodNotAllowed, "Metode HTTP tidak diizinkan, gunakan POST")
		return
	}

	// T-101 & T-103: Wajib token autentikasi User yang valid; Guest & token rusak ditolak 401.
	claims, isAuth, err := helper.AuthenticateRequest(r)
	if err != nil {
		helper.WriteError(w, http.StatusUnauthorized, "Token autentikasi tidak valid atau kedaluwarsa: "+err.Error())
		return
	}
	if !isAuth || claims == nil || strings.TrimSpace(claims.UserID) == "" || strings.EqualFold(claims.Role, "GUEST") {
		helper.WriteError(w, http.StatusUnauthorized, "Autentikasi pengguna diperlukan untuk mengirim laporan spam")
		return
	}

	var req model.ReportRequest
	if err := decodeReportRequest(w, r, &req); err != nil {
		if errors.Is(err, errEvidenceTooLarge) || errors.Is(err, errReportTooLarge) {
			helper.WriteError(w, http.StatusRequestEntityTooLarge, err.Error())
		} else {
			helper.WriteDecodeError(w, err)
		}
		return
	}

	phoneE164 := helper.NormalizePhoneID(req.Phone)
	if len(phoneE164) < 8 {
		helper.WriteError(w, http.StatusBadRequest, "Nomor telepon yang dilaporkan tidak valid")
		return
	}

	// Proteksi Whitelist Nomor Darurat Nasional (112, 110, 113, 118, 119, 115, 123, 14080)
	if len(phoneE164) <= 6 {
		helper.WriteError(w, http.StatusForbidden, "Nomor darurat nasional dilindungi oleh Whitelist Shield dan tidak dapat dilaporkan sebagai spam")
		return
	}

	catMeta, validCat := helper.GetCategoryInfo(req.CategoryCode)
	if !validCat {
		helper.WriteError(w, http.StatusBadRequest, "Kategori tidak valid. Gunakan salah satu: PINJOL_DC, APK_SNIFFING, IMPERSONATION, JUDOL, SOCIAL_ENG, TELEMARKETING, INFO_TAG")
		return
	}

	tagName := strings.TrimSpace(req.CustomTag)
	if tagName == "" {
		tagName = strings.TrimSpace(req.TagName)
	}
	if utf8.RuneCountInString(tagName) > 40 {
		helper.WriteError(w, http.StatusBadRequest, "Panjang custom_tag maksimal 40 karakter")
		return
	}
	if tagName == "" && req.CategoryCode == model.CategoryInfoTag {
		helper.WriteError(w, http.StatusBadRequest, "Nama tag umum wajib diisi")
		return
	}
	if tagName == "" {
		tagName = catMeta.Label
		if utf8.RuneCountInString(tagName) > 40 {
			tagName = string([]rune(tagName)[:40])
		}
	}

	tagName = helper.SanitizeCommentPII(tagName)
	rawComment := strings.TrimSpace(req.Comment)
	if utf8.RuneCountInString(rawComment) > 500 {
		helper.WriteError(w, http.StatusBadRequest, "Panjang komentar maksimal 500 karakter")
		return
	}
	sanitizedComment := helper.SanitizeCommentPII(rawComment)

	callType := strings.TrimSpace(req.CallType)
	if callType == "" {
		callType = "CELLULAR_CALL"
	}

	if req.CategoryCode == model.CategoryInfoTag {
		sanitizedComment = ""
		callType = ""
		req.OccurredOn = ""
		req.EvidenceImage = ""
	}
	idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if len(idemKey) > 128 {
		helper.WriteError(w, http.StatusBadRequest, "Header Idempotency-Key maksimal 128 karakter")
		return
	}

	// T-103: Identitas pelapor murni berasal dari JWT claims.UserID (mengabaikan X-Device-Id)
	reportDoc := model.SpamReport{
		Source:                "APP",
		PhoneE164:             phoneE164,
		ReporterUserID:        claims.UserID,
		IdempotencyKey:        idemKey,
		CategoryCode:          catMeta.Code,
		CustomTag:             tagName,
		TagName:               tagName,
		Comment:               sanitizedComment,
		CallType:              callType,
		OccurredOn:            req.OccurredOn,
		ReporterTrustSnapshot: claims.TrustWeight,
		AppliedWeight:         catMeta.Weight,
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	if !config.IsUserActive(ctx, claims.UserID, claims.TokenVersion) {
		helper.WriteError(w, http.StatusUnauthorized, "Sesi tidak valid atau akun telah dihapus")
		return
	}

	if req.OccurredOn != "" {
		if _, err := time.Parse(time.DateOnly, req.OccurredOn); err != nil {
			helper.WriteError(w, http.StatusBadRequest, "Tanggal kejadian harus menggunakan format YYYY-MM-DD")
			return
		}
	}
	// Cek kuota pelapor sebelum menjalankan decode JPEG bukti untuk mencegah pemborosan CPU/RAM.
	if strings.TrimSpace(req.EvidenceImage) != "" && !config.HasIdempotentReport(ctx, claims.UserID, idemKey) {
		if quota, qErr := config.GetUserQuotaRemaining(ctx, claims.UserID); qErr == nil &&
			(quota.Reports5mRemaining <= 0 || quota.Reports24hRemaining <= 0) {
			w.Header().Set("Retry-After", "300")
			helper.WriteError(w, http.StatusTooManyRequests, "Batas kuota pelaporan terlampaui (maksimal 3 laporan per 5 menit atau 10 laporan per 24 jam)")
			return
		}
	}
	evidence, err := normalizeReportEvidence(req.EvidenceImage)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errEvidenceTooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		helper.WriteError(w, status, err.Error())
		return
	}

	savedReport, updatedTag, created, err := config.CreateReportWithEvidence(ctx, reportDoc, idemKey, evidence)
	if err != nil {
		switch {
		case errors.Is(err, config.ErrQuotaExceeded):
			w.Header().Set("Retry-After", "300")
			helper.WriteError(w, http.StatusTooManyRequests, "Batas kuota pelaporan terlampaui (maksimal 3 laporan per 5 menit atau 10 laporan per 24 jam)")
		case errors.Is(err, config.ErrIdempotencyMismatch):
			helper.WriteError(w, http.StatusConflict, err.Error())
		case errors.Is(err, config.ErrUserInactive):
			helper.WriteError(w, http.StatusUnauthorized, "Sesi tidak valid atau akun telah dihapus")
		default:
			helper.WriteError(w, http.StatusInternalServerError, "Gagal menyimpan dan mengagregasi laporan")
		}
		return
	}

	log.Printf("[controller/report] Laporan diproses target=%s created=%v\n", helper.MaskPhone(phoneE164), created)

	recommendedHub, _ := config.GetOfficialChannelsByCategory(ctx, catMeta.Code)

	resp := model.ReportResponse{
		ReportID:               savedReport.ID.Hex(),
		PhoneTag:               updatedTag,
		RecommendedOfficialHub: recommendedHub,
	}

	if created {
		helper.WriteSuccess(w, http.StatusCreated, "Laporan berhasil disimpan dan skor reputasi nomor telah diperbarui", resp)
		return
	}
	helper.WriteSuccess(w, http.StatusOK, "Laporan sudah tercatat sebelumnya (idempotent)", resp)
}

// SubmitDispute menangani POST /api/v1/disputes bagi pemilik nomor atau tamu yang mengajukan sanggahan (T-105).
func SubmitDispute(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		helper.SetCORS(w)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		helper.WriteError(w, http.StatusMethodNotAllowed, "Metode HTTP tidak diizinkan, gunakan POST")
		return
	}

	claims, isAuth, err := helper.AuthenticateRequest(r)
	if err != nil {
		helper.WriteError(w, http.StatusUnauthorized, "Token autentikasi tidak valid atau kedaluwarsa: "+err.Error())
		return
	}

	var req model.DisputeRequest
	if err := helper.DecodeJSON(r, &req); err != nil {
		helper.WriteDecodeError(w, err)
		return
	}

	phoneE164 := helper.NormalizePhoneID(req.Phone)
	ownerName := strings.TrimSpace(req.OwnerName)
	reason := strings.TrimSpace(req.Reason)
	contactRef := strings.TrimSpace(req.ContactRef)

	if len(phoneE164) < 8 || ownerName == "" || reason == "" {
		helper.WriteError(w, http.StatusBadRequest, "Nomor telepon, nama pemilik, dan alasan sanggahan wajib diisi")
		return
	}
	if utf8.RuneCountInString(ownerName) > 120 || utf8.RuneCountInString(reason) > 1000 || utf8.RuneCountInString(contactRef) > 120 {
		helper.WriteError(w, http.StatusBadRequest, "Panjang data sanggahan melebihi batas (owner_name <= 120, reason <= 1000, contact_ref <= 120)")
		return
	}

	var submitterID string
	if isAuth && claims != nil {
		submitterID = "user:" + claims.UserID
	} else {
		if !allowGuestDisputeIP(r, time.Now().UTC()) {
			w.Header().Set("Retry-After", "900")
			helper.WriteError(w, http.StatusTooManyRequests, "Terlalu banyak pengajuan sanggahan dari jaringan ini. Coba lagi dalam 15 menit atau masuk akun CallTag.")
			return
		}
		guestSeed := strings.TrimSpace(r.Header.Get("X-Device-Id"))
		if guestSeed == "" {
			guestSeed = staffClientIP(r)
		}
		submitterID = "guest:" + helper.HashIdentity(guestSeed)
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	createdCase, trackingToken, err := config.CreateDisputeCase(ctx, req, submitterID)
	if err != nil {
		switch {
		case errors.Is(err, config.ErrDuplicateDispute):
			helper.WriteError(w, http.StatusConflict, err.Error())
		case errors.Is(err, config.ErrQuotaExceeded):
			w.Header().Set("Retry-After", "3600")
			helper.WriteError(w, http.StatusTooManyRequests, "Batas pengajuan sanggahan terlampaui (maksimal 3 sanggahan per 24 jam)")
		default:
			helper.WriteError(w, http.StatusInternalServerError, "Gagal menyimpan pengajuan sanggahan: "+err.Error())
		}
		return
	}

	log.Printf("[controller/report] Sanggahan tersimpan dispute_id=%s target=%s\n", createdCase.DisputeID, helper.MaskPhone(createdCase.PhoneE164))

	resp := model.DisputeResponse{
		DisputeID:     createdCase.DisputeID,
		PhoneE164:     createdCase.PhoneE164,
		OwnerName:     createdCase.OwnerName,
		Reason:        createdCase.Reason,
		Status:        createdCase.Status,
		TrackingToken: trackingToken,
		SubmittedAt:   createdCase.SubmittedAt,
		UpdatedAt:     createdCase.UpdatedAt,
	}

	helper.WriteSuccess(w, http.StatusCreated, "Pengajuan sanggahan (dispute) berhasil disimpan dengan status UNDER_REVIEW", resp)
}

// GetDispute menangani GET /api/v1/disputes/{id} untuk memantau status sanggahan yang tersimpan (T-105).
func GetDispute(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		helper.SetCORS(w)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		helper.WriteError(w, http.StatusMethodNotAllowed, "Metode HTTP tidak diizinkan, gunakan GET")
		return
	}

	claims, isAuth, err := helper.AuthenticateRequest(r)
	if err != nil {
		helper.WriteError(w, http.StatusUnauthorized, "Token autentikasi tidak valid atau kedaluwarsa: "+err.Error())
		return
	}

	disputeID := helper.ExtractPathParam(r.URL.Path, "/api/v1/disputes/")
	if disputeID == "" || strings.Contains(disputeID, "/") {
		helper.WriteError(w, http.StatusBadRequest, "Parameter dispute_id tidak valid")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	doc, err := config.GetDisputeCaseByID(ctx, disputeID)
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			helper.WriteError(w, http.StatusNotFound, "Sanggahan tidak ditemukan")
			return
		}
		helper.WriteError(w, http.StatusInternalServerError, "Gagal mengambil status sanggahan: "+err.Error())
		return
	}

	isOwner := false
	if isAuth && claims != nil && doc.SubmitterID == "user:"+claims.UserID {
		if config.IsUserActive(ctx, claims.UserID, claims.TokenVersion) {
			isOwner = true
		}
	}
	trackingHeader := strings.TrimSpace(r.Header.Get("X-Tracking-Token"))
	tokenAuthorized := false
	if trackingHeader != "" {
		actualHash := helper.HashValue("tracking:" + trackingHeader)
		if !hmac.Equal([]byte(actualHash), []byte(doc.TrackingTokenHash)) {
			helper.WriteError(w, http.StatusForbidden, "X-Tracking-Token sanggahan tidak valid")
			return
		}
		tokenAuthorized = true
	}

	resp := model.DisputeResponse{
		DisputeID:   doc.DisputeID,
		PhoneE164:   doc.PhoneE164,
		Status:      doc.Status,
		SubmittedAt: doc.SubmittedAt,
		UpdatedAt:   doc.UpdatedAt,
	}
	if isOwner || tokenAuthorized {
		resp.OwnerName = doc.OwnerName
		resp.Reason = doc.Reason
		resp.ResolutionNotes = doc.ResolutionNotes
	}

	helper.WriteSuccess(w, http.StatusOK, "Status sanggahan berhasil diambil", resp)
}
