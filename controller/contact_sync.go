package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/CallTag/backend/config"
	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/model"
)

// MaxContactSyncBodyBytes adalah batas ukuran payload batch sinkronisasi kontak (128 KiB).
const MaxContactSyncBodyBytes = 128 * 1024

// MaxContactsPerSyncRequest membatasi jumlah item per request sinkronisasi kontak.
const MaxContactsPerSyncRequest = 500

type rateWindow struct {
	Start time.Time
	Count int
}

var (
	contactSyncMu      sync.Mutex
	contactSyncWindows = map[string]rateWindow{}
)

const (
	contactSyncMaxPerWindow  = 35
	contactSyncWindowDur     = time.Minute
	contactSyncMaxMapEntries = 10000
)

// ResetContactSyncLimiterForTest mengatur ulang pembatas laju sinkronisasi kontak untuk pengujian.
func ResetContactSyncLimiterForTest() {
	contactSyncMu.Lock()
	defer contactSyncMu.Unlock()
	contactSyncWindows = map[string]rateWindow{}
}

func allowContactSyncUser(userID string, now time.Time) bool {
	return allowRateWindow(&contactSyncMu, contactSyncWindows, userID, now, contactSyncMaxPerWindow, contactSyncWindowDur, contactSyncMaxMapEntries)
}

func allowRateWindow(mu *sync.Mutex, windows map[string]rateWindow, key string, now time.Time, maxCount int, dur time.Duration, maxEntries int) bool {
	mu.Lock()
	defer mu.Unlock()
	for k, v := range windows {
		if !now.Before(v.Start.Add(dur)) {
			delete(windows, k)
		}
	}
	win, exists := windows[key]
	if !exists && len(windows) >= maxEntries {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range windows {
			if oldestKey == "" || v.Start.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.Start
			}
		}
		if oldestKey != "" {
			delete(windows, oldestKey)
		}
	}
	if !exists || !now.Before(win.Start.Add(dur)) {
		windows[key] = rateWindow{Start: now, Count: 1}
		return true
	}
	if win.Count >= maxCount {
		return false
	}
	win.Count++
	windows[key] = win
	return true
}

func requireActiveUserClaims(w http.ResponseWriter, r *http.Request) (*helper.TokenClaims, bool) {
	claims, isAuth, err := helper.AuthenticateRequest(r)
	if err != nil {
		helper.WriteError(w, http.StatusUnauthorized, "Token autentikasi tidak valid atau kedaluwarsa: "+err.Error())
		return nil, false
	}
	if !isAuth || claims == nil || strings.TrimSpace(claims.UserID) == "" || strings.EqualFold(claims.Role, "GUEST") {
		helper.WriteError(w, http.StatusUnauthorized, "Login akun Google aktif diperlukan untuk fitur sinkronisasi kontak")
		return nil, false
	}
	if !config.IsUserActive(r.Context(), claims.UserID, claims.TokenVersion) {
		helper.WriteError(w, http.StatusUnauthorized, "Sesi tidak valid atau akun telah dinonaktifkan")
		return nil, false
	}
	return claims, true
}

// ContactsSyncHandler menangani POST & DELETE /api/v1/contacts/sync.
func ContactsSyncHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		helper.SetCORS(w)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		helper.WriteError(w, http.StatusMethodNotAllowed, "Metode HTTP tidak diizinkan, gunakan POST atau DELETE")
		return
	}

	claims, ok := requireActiveUserClaims(w, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()

	if r.Method == http.MethodDelete {
		deleted, err := config.DeleteUserContacts(ctx, claims.UserID)
		if err != nil {
			helper.WriteError(w, http.StatusInternalServerError, "Gagal menghapus data sinkronisasi kontak")
			return
		}
		helper.WriteSuccess(w, http.StatusOK, "Seluruh tag kontak kontribusi Anda telah dihapus", model.ContactSyncDeleteResponse{
			DeletedCount: deleted,
			Enabled:      false,
		})
		return
	}

	if !allowContactSyncUser(claims.UserID, time.Now().UTC()) {
		helper.WriteError(w, http.StatusTooManyRequests, "Terlalu banyak permintaan sinkronisasi kontak. Coba lagi sebentar.")
		return
	}

	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, MaxContactSyncBodyBytes+1))
	if err != nil {
		helper.WriteError(w, http.StatusBadRequest, "Gagal membaca body request sinkronisasi")
		return
	}
	if len(raw) > MaxContactSyncBodyBytes {
		helper.WriteError(w, http.StatusRequestEntityTooLarge, "Ukuran payload sinkronisasi melebihi batas 128 KiB")
		return
	}

	var req model.ContactSyncRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		helper.WriteError(w, http.StatusBadRequest, "Format JSON sinkronisasi kontak tidak valid")
		return
	}
	if len(req.Contacts) == 0 || len(req.Contacts) > MaxContactsPerSyncRequest {
		helper.WriteError(w, http.StatusBadRequest, "Jumlah item kontak per batch harus antara 1 sampai 500")
		return
	}

	res, err := config.SyncUserContacts(ctx, claims.UserID, req)
	if err != nil {
		if errors.Is(err, config.ErrUserInactive) {
			helper.WriteError(w, http.StatusUnauthorized, "Sesi pengguna tidak valid")
			return
		}
		helper.WriteError(w, http.StatusInternalServerError, "Gagal menyimpan sinkronisasi kontak")
		return
	}
	helper.WriteSuccess(w, http.StatusOK, "Sinkronisasi kontak komunitas berhasil diproses", res)
}

// ContactsSyncStatusHandler menangani GET /api/v1/contacts/sync/status.
func ContactsSyncStatusHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		helper.SetCORS(w)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		helper.WriteError(w, http.StatusMethodNotAllowed, "Metode HTTP tidak diizinkan, gunakan GET")
		return
	}

	claims, ok := requireActiveUserClaims(w, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	status, err := config.GetContactSyncStatus(ctx, claims.UserID)
	if err != nil {
		helper.WriteError(w, http.StatusInternalServerError, "Gagal mengambil status sinkronisasi kontak")
		return
	}
	helper.WriteSuccess(w, http.StatusOK, "Status sinkronisasi kontak berhasil diambil", status)
}
