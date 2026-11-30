package controller

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/jpeg"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/CallTag/backend/config"
	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/model"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

const (
	maxReportEvidenceBytes  = 512 * 1024
	maxReportEvidenceSide   = 2048
	maxReportEvidenceBase64 = (maxReportEvidenceBytes + 2) / 3 * 4
	maxReportBodyBytes      = helper.MaxBodyBytes + maxReportEvidenceBase64
	adminReportPath         = "/api/v1/admin/reports/"
)

var (
	errReportTooLarge   = errors.New("Ukuran payload laporan melebihi batas maksimal")
	errEvidenceTooLarge = errors.New("Ukuran gambar bukti maksimal 512 KiB")
	errEvidenceInvalid  = errors.New("Bukti harus berupa gambar JPEG yang valid dengan panjang dan lebar maksimal 2048 piksel")
)

func decodeReportRequest(w http.ResponseWriter, r *http.Request, req *model.ReportRequest) error {
	body := http.MaxBytesReader(w, r.Body, maxReportBodyBytes)
	defer body.Close()
	raw, err := io.ReadAll(body)
	var sizeErr *http.MaxBytesError
	if errors.As(err, &sizeErr) {
		return errReportTooLarge
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, req); err != nil {
		return err
	}
	if len(req.EvidenceImage) > maxReportEvidenceBase64 {
		return errEvidenceTooLarge
	}
	if len(raw)-len(req.EvidenceImage) > helper.MaxBodyBytes {
		return helper.ErrBodyTooLarge
	}
	return nil
}

func normalizeReportEvidence(encoded string) ([]byte, error) {
	if encoded == "" {
		return nil, nil
	}
	if strings.ContainsAny(encoded, "\r\n") {
		return nil, errEvidenceInvalid
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, errEvidenceInvalid
	}
	if len(raw) > maxReportEvidenceBytes {
		return nil, errEvidenceTooLarge
	}
	imageConfig, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	if err != nil || imageConfig.Width < 1 || imageConfig.Height < 1 || imageConfig.Width > maxReportEvidenceSide || imageConfig.Height > maxReportEvidenceSide {
		return nil, errEvidenceInvalid
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, errEvidenceInvalid
	}
	// Encode from pixels to discard metadata and trailing data before storage.
	var clean bytes.Buffer
	for _, quality := range []int{80, 60, 40} {
		clean.Reset()
		if err := jpeg.Encode(&clean, img, &jpeg.Options{Quality: quality}); err != nil {
			return nil, errEvidenceInvalid
		}
		if clean.Len() <= maxReportEvidenceBytes {
			return clean.Bytes(), nil
		}
	}
	return nil, errEvidenceTooLarge
}

func adminReportEvidence(w http.ResponseWriter, r *http.Request) {
	if _, ok := RequireStaff(w, r, "MOD"); !ok {
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		staffJSON(w, http.StatusMethodNotAllowed, "Gunakan GET untuk melihat bukti", nil)
		return
	}
	id, err := primitive.ObjectIDFromHex(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, adminReportPath), "/evidence"))
	if err != nil {
		staffJSON(w, http.StatusBadRequest, "ID laporan tidak valid", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	image, err := config.GetReportEvidence(ctx, id)
	if errors.Is(err, config.ErrNotFound) {
		staffJSON(w, http.StatusNotFound, "Bukti laporan tidak ditemukan", nil)
		return
	}
	if err != nil {
		staffJSON(w, http.StatusInternalServerError, "Gagal mengambil bukti laporan", nil)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(image)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	_, _ = w.Write(image)
}
