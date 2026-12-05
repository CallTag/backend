package controller

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/CallTag/backend/config"
	"github.com/CallTag/backend/helper"
)

// GetVerifiedNumbers menangani GET /api/v1/verified-numbers untuk membaca daftar nomor resmi & layanan kampus aktif.
func GetVerifiedNumbers(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		helper.SetCORS(w)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		helper.WriteError(w, http.StatusMethodNotAllowed, "Metode HTTP tidak diizinkan, gunakan GET")
		return
	}

	kind := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("kind")))
	if kind != "" && kind != "OFFICIAL" && kind != "BUSINESS" && kind != "PUBLIC_SERVICE" && kind != "CAMPUS" {
		helper.WriteError(w, http.StatusBadRequest, "Parameter kind harus OFFICIAL, BUSINESS, PUBLIC_SERVICE, atau CAMPUS")
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	items, err := config.ListActiveVerifiedNumbers(ctx, kind, query, time.Now().UTC())
	if err != nil {
		helper.WriteError(w, http.StatusInternalServerError, "Gagal mengambil daftar nomor terverifikasi")
		return
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Kind != items[j].Kind {
			return items[i].Kind < items[j].Kind
		}
		if items[i].DisplayLabel != items[j].DisplayLabel {
			return items[i].DisplayLabel < items[j].DisplayLabel
		}
		return items[i].PhoneE164 < items[j].PhoneE164
	})

	helper.WriteSuccess(w, http.StatusOK, "Daftar nomor resmi dan layanan terverifikasi berhasil diambil", map[string]interface{}{
		"items": items,
		"total": len(items),
	})
}

