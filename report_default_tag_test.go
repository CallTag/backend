package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/CallTag/backend/config"
	"github.com/CallTag/backend/model"
	"github.com/CallTag/backend/route"
)

func TestReportEmptyCustomTagFallbackForAllScamCategories(t *testing.T) {
	t.Setenv("APP_ENV", "dev")
	t.Setenv("MONGOSTRING", "")
	t.Setenv("MONGODB_URI", "")
	config.ResetMemoryForTest()

	categories := []model.CategoryCode{
		model.CategoryAPKSniffing,
		model.CategoryPinjolDC,
		model.CategoryImpersonation,
		model.CategoryJudol,
		model.CategorySocialEng,
		model.CategoryTelemarketing,
	}

	for i, cat := range categories {
		token := registerInstallIDForTest(t, fmt.Sprintf("default-tag-reg-%d", i), "Tester")
		phone := fmt.Sprintf("0819000010%02d", i)
		expectedE164 := fmt.Sprintf("+62819000010%02d", i)

		payload, _ := json.Marshal(map[string]string{
			"phone":         phone,
			"category_code": string(cat),
			"custom_tag":    "",
			"comment":       "Pengujian fallback custom_tag kosong",
			"call_type":     "WHATSAPP_CALL",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/reports", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Idempotency-Key", fmt.Sprintf("empty-tag-reg-%s", cat))
		rec := httptest.NewRecorder()
		route.URL(rec, req)

		if rec.Code != http.StatusCreated {
			t.Fatalf("kategori %s dengan custom_tag kosong gagal: status %d, body: %s", cat, rec.Code, rec.Body.String())
		}

		var body struct {
			Success bool                 `json:"success"`
			Data    model.ReportResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("gagal decode respons kategori %s: %v", cat, err)
		}
		if len(body.Data.PhoneTag.Tags) == 0 {
			t.Fatalf("kategori %s tidak menghasilkan tag fallback", cat)
		}
		fallbackTag := strings.TrimSpace(body.Data.PhoneTag.Tags[0].Tag)
		if fallbackTag == "" {
			t.Fatalf("kategori %s menghasilkan tag fallback kosong", cat)
		}
		if runeLen := utf8.RuneCountInString(fallbackTag); runeLen > 40 {
			t.Fatalf("kategori %s menghasilkan tag fallback %d rune (> 40): %q", cat, runeLen, fallbackTag)
		}

		_, reports, err := config.GetAdminPhone(context.Background(), expectedE164)
		if err != nil || len(reports) == 0 {
			t.Fatalf("laporan kategori %s tidak tersimpan (err=%v, len=%d)", cat, err, len(reports))
		}
		if runeLen := utf8.RuneCountInString(reports[0].CustomTag); runeLen == 0 || runeLen > 40 {
			t.Fatalf("custom_tag tersimpan untuk %s tidak valid (%d rune): %q", cat, runeLen, reports[0].CustomTag)
		}
	}
}

func TestReportCustomTagRuneBoundary(t *testing.T) {
	t.Setenv("APP_ENV", "dev")
	t.Setenv("MONGOSTRING", "")
	t.Setenv("MONGODB_URI", "")
	config.ResetMemoryForTest()

	token := registerInstallIDForTest(t, "rune-boundary-install", "Tester")

	// 40 rune UTF-8 multibyte harus diterima, sedangkan 41 rune wajib ditolak 400.
	validTag := strings.Repeat("é", 40)
	okPayload, _ := json.Marshal(map[string]string{
		"phone":         "081900002001",
		"category_code": string(model.CategoryAPKSniffing),
		"custom_tag":    validTag,
		"comment":       "Batas tepat 40 rune",
		"call_type":     "CELLULAR_CALL",
	})
	reqOK := httptest.NewRequest(http.MethodPost, "/api/v1/reports", bytes.NewReader(okPayload))
	reqOK.Header.Set("Content-Type", "application/json")
	reqOK.Header.Set("Authorization", "Bearer "+token)
	reqOK.Header.Set("Idempotency-Key", "rune-boundary-40")
	recOK := httptest.NewRecorder()
	route.URL(recOK, reqOK)
	if recOK.Code != http.StatusCreated {
		t.Fatalf("expected 201 untuk 40 rune custom_tag, got %d: %s", recOK.Code, recOK.Body.String())
	}

	tooLongTag := strings.Repeat("é", 41)
	badPayload, _ := json.Marshal(map[string]string{
		"phone":         "081900002002",
		"category_code": string(model.CategoryAPKSniffing),
		"custom_tag":    tooLongTag,
		"comment":       "Melebihi batas 40 rune",
		"call_type":     "CELLULAR_CALL",
	})
	reqBad := httptest.NewRequest(http.MethodPost, "/api/v1/reports", bytes.NewReader(badPayload))
	reqBad.Header.Set("Content-Type", "application/json")
	reqBad.Header.Set("Authorization", "Bearer "+token)
	reqBad.Header.Set("Idempotency-Key", "rune-boundary-41")
	recBad := httptest.NewRecorder()
	route.URL(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 untuk 41 rune custom_tag, got %d: %s", recBad.Code, recBad.Body.String())
	}
}

