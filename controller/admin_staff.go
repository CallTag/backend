package controller

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/CallTag/backend/config"
	"github.com/CallTag/backend/helper"
)

func AdminStaff(w http.ResponseWriter, r *http.Request) {
	principal, ok := RequireStaff(w, r, "ADMIN")
	if !ok {
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/admin/staff")
	path = strings.Trim(path, "/")

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	if path == "" {
		switch r.Method {
		case http.MethodGet:
			list, err := config.ListStaff(ctx)
			if err != nil {
				staffJSON(w, 500, "Gagal memuat daftar staf", nil)
				return
			}
			staffJSON(w, 200, "Daftar akun staf", list)
		case http.MethodPost:
			var req struct {
				Username string `json:"username"`
				Password string `json:"password"`
				Role     string `json:"role"`
				Reason   string `json:"reason"`
			}
			if err := helper.DecodeJSON(r, &req); err != nil {
				staffJSON(w, 400, "JSON pembuatan staf tidak valid", nil)
				return
			}
			reason := strings.TrimSpace(req.Reason)
			if reason == "" {
				staffJSON(w, 400, "Alasan pembuatan akun staf wajib diisi", nil)
				return
			}
			created, err := config.CreateStaffWithGeneratedTOTP(ctx, req.Username, req.Password, req.Role)
			if err != nil {
				switch {
				case errors.Is(err, config.ErrStaffExists):
					staffJSON(w, 409, "Username staf sudah terdaftar", nil)
				case errors.Is(err, config.ErrStaffBadInput):
					staffJSON(w, 400, "Username (3–32 karakter), role (MOD/ADMIN), atau kata sandi (12–72 karakter) tidak valid", nil)
				default:
					staffJSON(w, 500, "Gagal membuat akun staf", nil)
				}
				return
			}
			_ = config.RecordAdminAudit(ctx, principal.ID, "STAFF_CREATE", "staff:"+created.ID, reason, nil, created.StaffSummary)
			staffJSON(w, 201, "Akun staf berhasil dibuat", created)
		default:
			staffJSON(w, 405, "Metode tidak diizinkan", nil)
		}
		return
	}

	if strings.HasSuffix(path, "/reset-totp") {
		if r.Method != http.MethodPost {
			staffJSON(w, 405, "Gunakan POST untuk reset TOTP", nil)
			return
		}
		targetID := strings.TrimSuffix(path, "/reset-totp")
		if targetID == "" || strings.Contains(targetID, "/") {
			staffJSON(w, 400, "ID staf tidak valid", nil)
			return
		}
		var req struct {
			Reason string `json:"reason"`
		}
		if err := helper.DecodeJSON(r, &req); err != nil || strings.TrimSpace(req.Reason) == "" {
			staffJSON(w, 400, "Alasan reset autentikator wajib diisi", nil)
			return
		}
		reset, err := config.ResetStaffTOTP(ctx, targetID)
		if err != nil {
			if errors.Is(err, config.ErrStaffNotFound) {
				staffJSON(w, 404, "Akun staf tidak ditemukan", nil)
				return
			}
			staffJSON(w, 500, "Gagal mereset autentikator staf", nil)
			return
		}
		_ = config.RecordAdminAudit(ctx, principal.ID, "STAFF_RESET_TOTP", "staff:"+reset.ID, strings.TrimSpace(req.Reason), nil, reset.StaffSummary)
		staffJSON(w, 200, "Autentikator staf berhasil direset dan sesi lama dicabut", reset)
		return
	}

	if strings.Contains(path, "/") {
		staffJSON(w, 404, "Endpoint staf tidak ditemukan", nil)
		return
	}
	if r.Method != http.MethodPatch {
		staffJSON(w, 405, "Gunakan PATCH untuk memperbarui staf", nil)
		return
	}
	var req struct {
		Role   *string `json:"role"`
		Active *bool   `json:"active"`
		Reason string  `json:"reason"`
	}
	if err := helper.DecodeJSON(r, &req); err != nil || strings.TrimSpace(req.Reason) == "" {
		staffJSON(w, 400, "Payload atau alasan perubahan staf tidak valid", nil)
		return
	}
	updated, err := config.UpdateStaffAccount(ctx, path, principal.ID, req.Role, req.Active)
	if err != nil {
		switch {
		case errors.Is(err, config.ErrStaffNotFound):
			staffJSON(w, 404, "Akun staf tidak ditemukan", nil)
		case errors.Is(err, config.ErrLastActiveAdmin), errors.Is(err, config.ErrStaffSelfLock), errors.Is(err, config.ErrStaffBadInput):
			staffJSON(w, 400, err.Error(), nil)
		default:
			staffJSON(w, 500, "Gagal memperbarui akun staf", nil)
		}
		return
	}
	_ = config.RecordAdminAudit(ctx, principal.ID, "STAFF_UPDATE", "staff:"+updated.ID, strings.TrimSpace(req.Reason), nil, updated)
	staffJSON(w, 200, "Akun staf berhasil diperbarui", updated)
}

func StaffChangePassword(w http.ResponseWriter, r *http.Request) {
	principal, ok := RequireStaff(w, r, "MOD")
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		staffJSON(w, 405, "Gunakan POST untuk mengganti kata sandi", nil)
		return
	}
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := helper.DecodeJSON(r, &req); err != nil {
		staffJSON(w, 400, "JSON ganti kata sandi tidak valid", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if err := config.ChangeStaffPassword(ctx, principal.ID, req.OldPassword, req.NewPassword); err != nil {
		switch {
		case errors.Is(err, config.ErrStaffAuth):
			staffJSON(w, 401, "Kata sandi lama tidak cocok", nil)
		case errors.Is(err, config.ErrStaffBadInput):
			staffJSON(w, 400, "Kata sandi baru harus terdiri dari 12–72 karakter", nil)
		default:
			staffJSON(w, 500, "Gagal mengganti kata sandi", nil)
		}
		return
	}
	_ = config.RecordAdminAudit(ctx, principal.ID, "STAFF_PASSWORD_CHANGE", "staff:"+principal.ID, "Staff rotated own password", nil, nil)
	staffJSON(w, 200, "Kata sandi berhasil diperbarui", nil)
}

