package controller

import (
	"errors"
	"github.com/CallTag/backend/config"
	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/model"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func AdminCases(w http.ResponseWriter, r *http.Request) {
	staff, ok := RequireStaff(w, r, "MODERATOR")
	if !ok {
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/admin/cases")
	id = strings.Trim(id, "/")
	id = strings.TrimSuffix(id, "/decision")
	if strings.Contains(id, "/") {
		helper.WriteError(w, 400, "Invalid case ID")
		return
	}
	switch r.Method {
	case http.MethodGet:
		if id != "" {
			out, err := config.GetAdminCase(r.Context(), id)
			if err != nil {
				adminCaseError(w, err)
				return
			}
			out.Audit, err = config.ListAdminCaseAudit(r.Context(), out.Case.DisputeID)
			if err != nil {
				adminCaseError(w, err)
				return
			}
			helper.WriteSuccess(w, 200, "Case detail", out)
			return
		}
		params := r.URL.Query()
		filter := config.AdminCaseFilter{Status: strings.ToUpper(params.Get("status")), Type: strings.ToUpper(params.Get("type")), Query: params.Get("q")}
		if raw := params.Get("limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 500 {
				helper.WriteError(w, 400, "Limit must be 1..500")
				return
			}
			filter.Limit = n
		}
		if raw := params.Get("offset"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 {
				helper.WriteError(w, 400, "Offset must be a nonnegative integer")
				return
			}
			filter.Offset = n
		}
		switch params.Get("overdue") {
		case "", "false":
		case "true":
			filter.Overdue = true
		default:
			helper.WriteError(w, 400, "Overdue must be true or false")
			return
		}
		out, err := config.ListAdminCasesPage(r.Context(), filter)
		if err != nil {
			adminCaseError(w, err)
			return
		}
		helper.WriteSuccess(w, 200, "Moderation queue", out)
	case http.MethodPatch:
		var req struct {
			CaseID             string `json:"case_id"`
			Version            int    `json:"version"`
			Action             string `json:"action"`
			Outcome            string `json:"outcome"`
			Reason             string `json:"reason"`
			VerificationSource string `json:"verification_source"`
			VerificationNotes  string `json:"verification_notes"`
		}
		if err := helper.DecodeJSON(r, &req); err != nil {
			helper.WriteDecodeError(w, err)
			return
		}
		if id == "" {
			id = req.CaseID
		} else if req.CaseID != "" && req.CaseID != id {
			helper.WriteError(w, 400, "Case IDs differ")
			return
		}
		if req.Action == "" {
			req.Action = req.Outcome
		}
		switch req.Action {
		case "ACCEPTED":
			req.Action = "ACCEPT"
		case "CONFIRMED":
			req.Action = "CONFIRM_DANGER"
		case "REJECTED":
			req.Action = "REJECT"
		}
		out, err := config.DecideAdminCaseWithVerification(r.Context(), id, req.Version, req.Action, req.Reason, staff.ID, req.VerificationSource, req.VerificationNotes)
		if err != nil {
			adminCaseError(w, err)
			return
		}
		helper.WriteSuccess(w, 200, "Moderation decision recorded", out)
	default:
		helper.WriteError(w, 405, "Use GET or PATCH")
	}
}
func adminCaseError(w http.ResponseWriter, err error) {
	if errors.Is(err, config.ErrInvalidVerification) {
		helper.WriteError(w, 400, "Pilih sumber verifikasi dan isi catatan 30–1000 karakter yang menjelaskan kaitan nomor dengan kejadian. Gunakan catatan yang berbeda dari alasan keputusan.")
		return
	}
	code := 500
	msg := "Terjadi kesalahan internal saat memproses kasus"
	switch {
	case errors.Is(err, config.ErrCaseConflict):
		code = 409
		msg = "Kasus sudah diperbarui moderator lain. Muat ulang kasus untuk melihat versi terbaru."
	case errors.Is(err, config.ErrNotFound):
		code = 404
		msg = "Kasus moderasi tidak ditemukan"
	case errors.Is(err, config.ErrInvalidDecision):
		code = 400
		msg = "Keputusan tidak valid, ambang batas belum terpenuhi, atau nomor sedang terverifikasi resmi"
	}
	helper.WriteError(w, code, msg)
}
func AdminPhoneOverride(w http.ResponseWriter, r *http.Request) {
	principal, ok := RequireStaff(w, r, "ADMIN")
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		helper.WriteError(w, 405, "Gunakan POST untuk override reputasi nomor")
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/api/v1/admin/numbers/")
	if p == r.URL.Path {
		p = strings.TrimPrefix(r.URL.Path, "/api/v1/admin/phones/")
	}
	p = strings.TrimSuffix(p, "/override")
	if p == "" || strings.Contains(p, "/") {
		helper.WriteError(w, 400, "Nomor telepon tidak valid")
		return
	}
	var req struct {
		Action string `json:"action"`
		Reason string `json:"reason"`
	}
	if err := helper.DecodeJSON(r, &req); err != nil {
		helper.WriteError(w, 400, "JSON override tidak valid")
		return
	}
	updated, err := config.OverrideAdminPhone(r.Context(), p, req.Action, req.Reason, principal.ID)
	if err != nil {
		adminCaseError(w, err)
		return
	}
	helper.WriteSuccess(w, 200, "Override reputasi nomor berhasil diterapkan", updated)
}
func AdminPhoneProfile(w http.ResponseWriter, r *http.Request) {
	staff, ok := RequireStaff(w, r, "MODERATOR")
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		helper.WriteError(w, 405, "Use GET")
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/api/v1/admin/phones/")
	if p == r.URL.Path {
		p = strings.TrimPrefix(r.URL.Path, "/api/v1/admin/numbers/")
	}
	if strings.Contains(p, "/") {
		helper.WriteError(w, 400, "Invalid phone")
		return
	}
	normalized := helper.NormalizePhoneID(p)
	phone, reports, err := config.GetAdminPhone(r.Context(), normalized)
	if err != nil {
		adminCaseError(w, err)
		return
	}
	cases, audits, err := config.GetAdminPhoneHistory(r.Context(), normalized)
	if err != nil {
		adminCaseError(w, err)
		return
	}
	verified, _ := config.GetActiveVerifiedNumber(r.Context(), normalized, time.Now().UTC())
	contactTags, contactTagCount, contactTagsSuppressed, _ := config.AggregateContactTags(r.Context(), normalized, 1)
	var visibleAudit interface{} = audits
	if staff.Role != "ADMIN" {
		redacted := make([]model.AdminCaseAuditEvent, 0, len(audits))
		for _, a := range audits {
			redacted = append(redacted, model.AdminCaseAuditEvent{
				Action:             a.Action,
				Reason:             a.Reason,
				VerificationSource: a.VerificationSource,
				VerificationNotes:  a.VerificationNotes,
				CreatedAt:          a.CreatedAt,
			})
		}
		visibleAudit = redacted
	}
	helper.WriteSuccess(w, 200, "Phone profile", map[string]interface{}{
		"phone":                   phone,
		"verified":                verified,
		"contact_tags":            contactTags,
		"contact_tag_count":       contactTagCount,
		"contact_tags_suppressed": contactTagsSuppressed,
		"reports":                 staffReportsWithEvidence(reports),
		"cases":                   cases,
		"audit":                   visibleAudit,
	})
}

func staffReportsWithEvidence(reports []model.SpamReport) []model.StaffReport {
	visible := make([]model.StaffReport, 0, len(reports))
	for _, report := range reports {
		report.ReporterUserID = ""
		report.IdempotencyKey = ""
		visible = append(visible, model.StaffReport{
			SpamReport:   report,
			OccurredOn:   report.OccurredOn,
			HasEvidence:  report.EvidenceHash != "",
			EvidenceHash: report.EvidenceHash,
		})
	}
	return visible
}

// Keep moderation evidence while withholding identifiers used for backend deduplication.
func reportsForStaff(reports []model.SpamReport) []model.SpamReport {
	visible := make([]model.SpamReport, len(reports))
	copy(visible, reports)
	for i := range visible {
		visible[i].ReporterUserID = ""
		visible[i].IdempotencyKey = ""
	}
	return visible
}

func AdminNumberDirectory(w http.ResponseWriter, r *http.Request) {
	if _, ok := RequireStaff(w, r, "MOD"); !ok {
		return
	}
	if r.Method != http.MethodGet {
		helper.WriteError(w, 405, "Gunakan GET")
		return
	}
	params := r.URL.Query()
	query := strings.TrimSpace(params.Get("q"))
	reputation := params.Get("reputation")
	contactFilter := strings.ToUpper(strings.TrimSpace(params.Get("contact_filter")))
	if contactFilter != "" && contactFilter != "HAS_CONTACT_TAGS" && contactFilter != "SUPPRESSED" {
		helper.WriteError(w, 400, "Filter tag kontak tidak valid")
		return
	}
	offset := 0
	var err error
	if raw := params.Get("offset"); raw != "" {
		offset, err = strconv.Atoi(raw)
	}
	if err != nil || offset < 0 || len(query) > 160 {
		helper.WriteError(w, 400, "Pencarian atau halaman tidak valid")
		return
	}
	result, err := config.ListAdminNumbersFiltered(r.Context(), query, reputation, contactFilter, offset)
	if err != nil {
		adminCaseError(w, err)
		return
	}
	helper.WriteSuccess(w, 200, "Direktori reputasi nomor", result)
}
