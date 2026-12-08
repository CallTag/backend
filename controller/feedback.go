package controller

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/CallTag/backend/config"
	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/model"
)

var (
	feedbackMu      sync.Mutex
	feedbackWindows = map[string]rateWindow{}
)

const (
	feedbackMaxPerWindow  = 5
	feedbackWindowDur     = 24 * time.Hour
	feedbackMaxMapEntries = 10000
)

// ResetFeedbackLimiterForTest mengatur ulang pembatas laju pengiriman feedback untuk pengujian.
func ResetFeedbackLimiterForTest() {
	feedbackMu.Lock()
	defer feedbackMu.Unlock()
	feedbackWindows = map[string]rateWindow{}
}

func allowFeedbackSubmission(key string, now time.Time) bool {
	return allowRateWindow(&feedbackMu, feedbackWindows, key, now, feedbackMaxPerWindow, feedbackWindowDur, feedbackMaxMapEntries)
}

// SubmitFeedback menangani POST /api/v1/feedback dari aplikasi seluler.
func SubmitFeedback(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		helper.SetCORS(w)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		helper.WriteError(w, http.StatusMethodNotAllowed, "Metode HTTP tidak diizinkan, gunakan POST")
		return
	}

	var req model.FeedbackRequest
	if err := helper.DecodeJSON(r, &req); err != nil {
		helper.WriteDecodeError(w, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()

	claims, isAuth, authErr := helper.AuthenticateRequest(r)
	if authErr != nil {
		helper.WriteError(w, http.StatusUnauthorized, "Token autentikasi tidak valid atau kedaluwarsa: "+authErr.Error())
		return
	}

	var rateKey string
	var submitterID string
	authorLabel := "Pengguna Tamu"

	if isAuth && claims != nil && strings.TrimSpace(claims.UserID) != "" && !strings.EqualFold(claims.Role, "GUEST") {
		if !config.IsUserActive(ctx, claims.UserID, claims.TokenVersion) {
			helper.WriteError(w, http.StatusUnauthorized, "Sesi tidak valid atau akun telah dinonaktifkan")
			return
		}
		rateKey = "user:" + claims.UserID
		submitterID = "user:" + claims.UserID
		if u, err := config.GetUserByID(ctx, claims.UserID); err == nil {
			if name := strings.TrimSpace(u.DisplayName); name != "" {
				authorLabel = name
			} else {
				authorLabel = "Pengguna CallTag"
			}
		} else {
			authorLabel = "Pengguna CallTag"
		}
	} else {
		if devID := strings.TrimSpace(r.Header.Get("X-Device-Id")); devID != "" {
			hashed := helper.HashValue("feedback-dev:" + devID)
			rateKey = "device:" + hashed
			submitterID = "device:" + hashed
		} else {
			hashedIP := helper.HashValue("feedback-ip:" + staffClientIP(r))
			rateKey = "ip:" + hashedIP
			submitterID = "ip:" + hashedIP
		}
	}

	if !allowFeedbackSubmission(rateKey, time.Now().UTC()) {
		helper.WriteError(w, http.StatusTooManyRequests, "Batas pengiriman feedback tercapai (maksimal 5 masukan per 24 jam). Terima kasih atas kontribusi Anda.")
		return
	}

	created, err := config.CreateUserFeedback(ctx, req, submitterID, authorLabel)
	if err != nil {
		if errors.Is(err, config.ErrInvalidFeedback) {
			helper.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		helper.WriteError(w, http.StatusInternalServerError, "Gagal menyimpan masukan feedback")
		return
	}

	helper.WriteSuccess(w, http.StatusCreated, "Terima kasih, masukan Anda berhasil dikirim", model.FeedbackSubmitResponse{
		FeedbackID:  created.FeedbackID,
		Status:      created.Status,
		Category:    created.Category,
		Rating:      created.Rating,
		AuthorLabel: created.AuthorLabel,
		CreatedAt:   created.CreatedAt,
	})
}

func parseAdminFeedbackFilter(r *http.Request) (config.FeedbackAdminFilter, string) {
	params := r.URL.Query()
	filter := config.FeedbackAdminFilter{
		Category: strings.ToUpper(strings.TrimSpace(params.Get("category"))),
		Status:   strings.ToUpper(strings.TrimSpace(params.Get("status"))),
		Query:    strings.TrimSpace(params.Get("q")),
		Limit:    50,
		Offset:   0,
	}
	if raw := strings.TrimSpace(params.Get("rating")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 5 {
			return filter, "Parameter rating harus berupa angka 1 sampai 5"
		}
		filter.Rating = n
	}
	if raw := strings.TrimSpace(params.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 200 {
			return filter, "Parameter limit harus bernilai 1 sampai 200"
		}
		filter.Limit = n
	}
	if raw := strings.TrimSpace(params.Get("offset")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return filter, "Parameter offset harus berupa bilangan bulat non-negatif"
		}
		filter.Offset = n
	}
	return filter, ""
}

// AdminFeedback menangani endpoint admin panel untuk membaca, mengekspor laporan .md, dan menindaklanjuti feedback.
func AdminFeedback(w http.ResponseWriter, r *http.Request) {
	principal, ok := RequireStaff(w, r, "MODERATOR")
	if !ok {
		return
	}

	tail := strings.TrimPrefix(r.URL.Path, "/api/v1/admin/feedback")
	tail = strings.Trim(tail, "/")

	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()

	// GET /api/v1/admin/feedback/report -> unduh laporan Markdown (.md)
	if tail == "report" {
		if r.Method != http.MethodGet {
			staffJSON(w, http.StatusMethodNotAllowed, "Gunakan GET untuk mengunduh laporan feedback", nil)
			return
		}
		filter, errMsg := parseAdminFeedbackFilter(r)
		if errMsg != "" {
			staffJSON(w, http.StatusBadRequest, errMsg, nil)
			return
		}
		md, err := config.BuildFeedbackMarkdownReport(ctx, filter)
		if err != nil {
			if errors.Is(err, config.ErrInvalidFeedback) {
				staffJSON(w, http.StatusBadRequest, err.Error(), nil)
				return
			}
			staffJSON(w, http.StatusInternalServerError, "Gagal menyusun laporan Markdown feedback", nil)
			return
		}
		_ = config.RecordAdminAudit(ctx, principal.ID, "FEEDBACK_REPORT_EXPORT", "export:feedback_report", "Staff exported feedback Markdown report", nil, map[string]any{
			"category": filter.Category,
			"status":   filter.Status,
			"rating":   filter.Rating,
		})
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="calltag-feedback-report.md"`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(md))
		return
	}

	// GET /api/v1/admin/feedback -> ringkasan & daftar feedback
	if tail == "" {
		if r.Method != http.MethodGet {
			staffJSON(w, http.StatusMethodNotAllowed, "Gunakan GET untuk membaca daftar feedback", nil)
			return
		}
		filter, errMsg := parseAdminFeedbackFilter(r)
		if errMsg != "" {
			staffJSON(w, http.StatusBadRequest, errMsg, nil)
			return
		}
		res, err := config.ListAdminFeedback(ctx, filter)
		if err != nil {
			if errors.Is(err, config.ErrInvalidFeedback) {
				staffJSON(w, http.StatusBadRequest, err.Error(), nil)
				return
			}
			staffJSON(w, http.StatusInternalServerError, "Gagal mengambil data feedback pengguna", nil)
			return
		}
		staffJSON(w, http.StatusOK, "Daftar feedback pengguna", res)
		return
	}

	// PATCH /api/v1/admin/feedback/{id} -> ubah status / catatan tindak lanjut
	if strings.Contains(tail, "/") {
		staffJSON(w, http.StatusNotFound, "Rute feedback admin tidak ditemukan", nil)
		return
	}
	if r.Method != http.MethodPatch {
		staffJSON(w, http.StatusMethodNotAllowed, "Gunakan PATCH untuk memperbarui status feedback", nil)
		return
	}
	var req model.FeedbackStatusUpdateRequest
	if err := helper.DecodeJSON(r, &req); err != nil {
		helper.WriteDecodeError(w, err)
		return
	}
	updated, err := config.UpdateAdminFeedbackStatus(ctx, tail, req.Status, req.AdminNote, principal.Username)
	if err != nil {
		if errors.Is(err, config.ErrNotFound) {
			staffJSON(w, http.StatusNotFound, "Feedback tidak ditemukan", nil)
			return
		}
		if errors.Is(err, config.ErrInvalidFeedback) {
			staffJSON(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		staffJSON(w, http.StatusInternalServerError, "Gagal memperbarui status feedback", nil)
		return
	}
	_ = config.RecordAdminAudit(ctx, principal.ID, "FEEDBACK_UPDATE", "feedback:"+updated.FeedbackID, updated.AdminNote, nil, map[string]any{
		"status":      updated.Status,
		"reviewed_by": updated.ReviewedBy,
	})
	staffJSON(w, http.StatusOK, "Status feedback diperbarui", updated)
}
