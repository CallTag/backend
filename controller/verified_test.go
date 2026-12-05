package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/CallTag/backend/config"
	"github.com/CallTag/backend/model"
)

func TestVerifiedNumbersSeedCountAndCampusEndpoint(t *testing.T) {
	config.ResetMemoryForTest()

	now := time.Now().UTC()
	_, err := config.UpsertVerifiedNumber(context.Background(), model.VerifiedNumber{
		PhoneE164:    "+62222000111",
		Kind:         "CAMPUS",
		DisplayLabel: "BAAK Kampus Teknik",
		SourceURL:    "https://akademik.kampus.ac.id/kontak",
		VerifiedBy:   "admin-kampus",
		VerifiedAt:   now.Add(-time.Hour),
		ExpiresAt:    now.Add(24 * time.Hour),
		Status:       "ACTIVE",
	})
	if err != nil {
		t.Fatalf("UpsertVerifiedNumber CAMPUS failed: %v", err)
	}

	reqAll := httptest.NewRequest(http.MethodGet, "/api/v1/verified-numbers", nil)
	recAll := httptest.NewRecorder()
	GetVerifiedNumbers(recAll, reqAll)
	if recAll.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/verified-numbers failed: %d %s", recAll.Code, recAll.Body.String())
	}
	var allResp struct {
		Data struct {
			Items []model.VerifiedNumber `json:"items"`
			Total int                    `json:"total"`
		} `json:"data"`
	}
	_ = json.Unmarshal(recAll.Body.Bytes(), &allResp)
	if allResp.Data.Total < 70 {
		t.Fatalf("expected >= 70 active verified numbers (including 70+ seeds), got %d", allResp.Data.Total)
	}

	reqCampus := httptest.NewRequest(http.MethodGet, "/api/v1/verified-numbers?kind=CAMPUS", nil)
	recCampus := httptest.NewRecorder()
	GetVerifiedNumbers(recCampus, reqCampus)
	if recCampus.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/verified-numbers?kind=CAMPUS failed: %d", recCampus.Code)
	}
	var campusResp struct {
		Data struct {
			Items []model.VerifiedNumber `json:"items"`
			Total int                    `json:"total"`
		} `json:"data"`
	}
	_ = json.Unmarshal(recCampus.Body.Bytes(), &campusResp)
	if campusResp.Data.Total != 1 || campusResp.Data.Items[0].DisplayLabel != "BAAK Kampus Teknik" {
		t.Fatalf("unexpected CAMPUS filter response: %+v", campusResp.Data)
	}
}

