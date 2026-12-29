package controller

import (
	"embed"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/CallTag/backend/config"
	"github.com/CallTag/backend/helper"
)

//go:embed adminweb
var adminAssets embed.FS

// Respons staf tidak memakai kebijakan CORS publik milik endpoint aplikasi.
type staffResponseWriter struct {
	http.ResponseWriter
	wrote bool
}

func (w *staffResponseWriter) WriteHeader(code int) {
	if w.wrote {
		return
	}
	w.wrote = true
	for key := range w.Header() {
		if strings.HasPrefix(strings.ToLower(key), "access-control-") {
			w.Header().Del(key)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.ResponseWriter.WriteHeader(code)
}
func (w *staffResponseWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

// AdminRoute menyajikan shell panel publik dan API data yang memerlukan sesi staf.
func AdminRoute(out http.ResponseWriter, r *http.Request) {
	w := &staffResponseWriter{ResponseWriter: out}
	path := r.URL.Path
	if path == "/admin" || strings.HasPrefix(path, "/admin/") {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			helper.WriteError(w, 405, "Gunakan GET untuk halaman panel")
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' blob: data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		name := "adminweb/index.html"
		contentType := "text/html; charset=utf-8"
		if strings.HasPrefix(path, "/admin/assets/") {
			switch strings.TrimPrefix(path, "/admin/assets/") {
			case "admin.js":
				name = "adminweb/admin.js"
				contentType = "text/javascript; charset=utf-8"
			case "admin.css":
				name = "adminweb/admin.css"
				contentType = "text/css; charset=utf-8"
			case "calltag-logo.png":
				name = "adminweb/calltag-logo.png"
				contentType = "image/png"
			case "favicon.png":
				name = "adminweb/favicon.png"
				contentType = "image/png"
			case "fonts/fonts.css":
				name = "adminweb/fonts/fonts.css"
				contentType = "text/css; charset=utf-8"
			case "fonts/funnel-display-400-700.woff2":
				name = "adminweb/fonts/funnel-display-400-700.woff2"
				contentType = "font/woff2"
			case "fonts/funnel-sans-400-600.woff2":
				name = "adminweb/fonts/funnel-sans-400-600.woff2"
				contentType = "font/woff2"
			case "fonts/dm-mono-400.woff2":
				name = "adminweb/fonts/dm-mono-400.woff2"
				contentType = "font/woff2"
			case "fonts/dm-mono-500.woff2":
				name = "adminweb/fonts/dm-mono-500.woff2"
				contentType = "font/woff2"
			default:
				http.NotFound(w, r)
				return
			}
		} else {
			switch path {
			case "/admin", "/admin/", "/admin/login", "/admin/reports", "/admin/disputes", "/admin/numbers", "/admin/verified", "/admin/emergency", "/admin/channels", "/admin/feedback", "/admin/audit", "/admin/staff":
			default:
				http.NotFound(w, r)
				return
			}
		}
		body, err := fs.ReadFile(adminAssets, name)
		if err != nil {
			helper.WriteError(w, 500, "Aset panel tidak tersedia")
			return
		}
		w.Header().Set("Content-Type", contentType)
		if r.Method == http.MethodHead {
			w.WriteHeader(200)
			return
		}
		_, _ = w.Write(body)
		return
	}
	switch {
	case path == "/api/v1/admin/login" || path == "/api/v1/admin/auth/login":
		StaffLogin(w, r)
	case path == "/api/v1/admin/logout" || path == "/api/v1/admin/auth/logout":
		StaffLogout(w, r)
	case path == "/api/v1/admin/auth/session":
		StaffSession(w, r)
	case path == "/api/v1/admin/auth/password":
		StaffChangePassword(w, r)
	case path == "/api/v1/admin/staff" || strings.HasPrefix(path, "/api/v1/admin/staff/"):
		AdminStaff(w, r)
	case path == "/api/v1/admin/cases" || strings.HasPrefix(path, "/api/v1/admin/cases/"):
		AdminCases(w, r)
	case strings.HasPrefix(path, adminReportPath) && strings.HasSuffix(path, "/evidence"):
		adminReportEvidence(w, r)
	case path == "/api/v1/admin/numbers":
		AdminNumberDirectory(w, r)
	case (strings.HasPrefix(path, "/api/v1/admin/numbers/") || strings.HasPrefix(path, "/api/v1/admin/phones/")) && strings.HasSuffix(path, "/override"):
		AdminPhoneOverride(w, r)
	case strings.HasPrefix(path, "/api/v1/admin/numbers/") || strings.HasPrefix(path, "/api/v1/admin/phones/"):
		AdminPhoneProfile(w, r)
	case path == "/api/v1/admin/import":
		AdminImport(w, r)
	case path == "/api/v1/admin/export":
		AdminExport(w, r)
	case path == "/api/v1/admin/audit":
		adminAudit(w, r)
	case path == "/api/v1/admin/feedback" || strings.HasPrefix(path, "/api/v1/admin/feedback/"):
		AdminFeedback(w, r)
	case strings.HasPrefix(path, "/api/v1/admin/verified") || strings.HasPrefix(path, "/api/v1/admin/emergency") || strings.HasPrefix(path, "/api/v1/admin/channels") || strings.HasPrefix(path, "/api/v1/admin/official-channels"):
		AdminCuration(w, r)
	default:
		if _, ok := RequireStaff(w, r, "MOD"); ok {
			helper.WriteError(w, 404, "Endpoint staf tidak ditemukan")
		}
	}
}

func adminAudit(w http.ResponseWriter, r *http.Request) {
	if _, ok := RequireStaff(w, r, "ADMIN"); !ok {
		return
	}
	if r.Method != http.MethodGet {
		helper.WriteError(w, 405, "Gunakan GET untuk audit")
		return
	}
	params := r.URL.Query()
	limit := 100
	if raw := params.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 500 {
			helper.WriteError(w, 400, "Limit harus 1–500")
			return
		}
		limit = n
	}
	filter := config.AdminAuditFilter{Actor: params.Get("actor"), Target: strings.TrimSpace(params.Get("target")), Cursor: params.Get("cursor")}
	for key, dst := range map[string]*time.Time{"from": &filter.From, "to": &filter.To} {
		if raw := params.Get(key); raw != "" {
			parsed, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				helper.WriteError(w, 400, "Tanggal audit harus RFC3339")
				return
			}
			*dst = parsed
		}
	}
	if !filter.From.IsZero() && !filter.To.IsZero() && filter.From.After(filter.To) {
		helper.WriteError(w, 400, "Tanggal awal audit harus sebelum atau sama dengan tanggal akhir")
		return
	}
	rows, next, err := config.ListAdminAuditPage(r.Context(), filter, limit)
	if err == config.ErrInvalidAuditCursor {
		helper.WriteError(w, 400, "Penanda halaman audit tidak valid")
		return
	}
	if err != nil {
		helper.WriteError(w, 500, "Gagal memuat audit")
		return
	}
	if next != "" {
		w.Header().Set("X-Next-Cursor", next)
	}
	helper.WriteSuccess(w, 200, "Audit perubahan staf", rows)
}
