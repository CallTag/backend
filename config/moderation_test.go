package config

import (
	"context"
	"errors"
	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/model"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"testing"
	"time"
)

func TestModerationDisputeCorrectsAllReportsAndRetries(t *testing.T) {
	ResetMemoryForTest()
	ctx := context.Background()
	phone := "+6287771122334"
	now := time.Now().UTC()
	memMu.Lock()
	memAdminAudit = map[primitive.ObjectID]model.AuditLog{}
	reps := []model.SpamReport{}
	for i := 0; i < 16; i++ {
		reps = append(reps, model.SpamReport{ID: primitive.NewObjectID(), PhoneE164: phone, ReporterUserID: primitive.NewObjectID().Hex(), CategoryCode: model.CategoryAPKSniffing, Status: "VALIDATED", CreatedAt: now.Add(-time.Hour)})
	}
	p := model.PhoneTag{PhoneE164: phone, ModeratorConfirmedDanger: true}
	memSpamReports[phone] = reps
	memPhoneTags[phone] = helper.AggregatePhoneTag(&p, reps, 1)
	memMu.Unlock()
	c, _, err := CreateDisputeCase(ctx, model.DisputeRequest{Phone: phone, OwnerName: "Owner", Reason: "False reports"}, "test:owner")
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecideAdminCase(ctx, c.DisputeID, 1, "ACCEPT", "Evidence verified", "staff:1")
	if err != nil || got.Status != "ACCEPTED" || got.Version != 2 {
		t.Fatalf("decision %+v %v", got, err)
	}
	p2, reps, err := GetAdminPhone(ctx, phone)
	if err != nil || len(reps) != 16 || p2.TotalReports != 0 || p2.ModeratorConfirmedDanger {
		t.Fatalf("correction %+v reps=%d err=%v", p2, len(reps), err)
	}
	for _, r := range reps {
		if r.Status != "REJECTED" {
			t.Fatal("report remained active")
		}
	}
	audits, _ := ListAdminAudit(ctx, 100)
	if len(audits) != 1 || audits[0].BeforeHash == audits[0].AfterHash {
		t.Fatalf("audit %+v", audits)
	}
	if _, err = DecideAdminCase(ctx, c.DisputeID, 1, "ACCEPT", "Evidence verified", "staff:1"); err != nil {
		t.Fatal("identical retry", err)
	}
	if _, err = DecideAdminCase(ctx, c.DisputeID, 1, "REJECT", "Changed mind", "staff:1"); !errors.Is(err, ErrCaseConflict) {
		t.Fatalf("stale decision %v", err)
	}
	memMu.RLock()
	last := memSyncChanges[len(memSyncChanges)-1]
	memMu.RUnlock()
	if last.Op != "DELETE" || last.Key != phone {
		t.Fatalf("revocation %+v", last)
	}
}
func TestModerationDangerRequiresLiveUniqueReporters(t *testing.T) {
	ResetMemoryForTest()
	ctx := context.Background()
	phone := "+6287771122335"
	now := time.Now().UTC()
	c := model.ModerationCase{ID: primitive.NewObjectID(), DisputeID: "REV_test", PhoneE164: phone, Type: "REPORT_REVIEW", SubmitterID: "system:scoring_gate", Status: "OPEN", Version: 1, SubmittedAt: now}
	memMu.Lock()
	memModerationCases[c.DisputeID] = c
	memPhoneTags[phone] = model.PhoneTag{PhoneE164: phone, RiskScore: 100, UniqueReporters: 9, PendingDangerReview: true}
	memMu.Unlock()
	const verification = "Staf menemukan pesan dari nomor ini yang meminta pemasangan APK dengan menyamar sebagai kurir."
	if _, err := DecideAdminCaseWithVerification(ctx, c.DisputeID, 1, "CONFIRM_DANGER", "Check live evidence", "staff", "STAFF_VERIFICATION", verification); !errors.Is(err, ErrInvalidDecision) {
		t.Fatalf("stale cached candidate accepted: %v", err)
	}
	memMu.Lock()
	for i := 0; i < 5; i++ {
		memSpamReports[phone] = append(memSpamReports[phone], model.SpamReport{ID: primitive.NewObjectID(), ReporterUserID: primitive.NewObjectID().Hex(), PhoneE164: phone, CategoryCode: model.CategoryAPKSniffing, Status: "VALIDATED", CreatedAt: now})
	}
	memMu.Unlock()
	if _, err := DecideAdminCaseWithVerification(ctx, c.DisputeID, 1, "CONFIRM_DANGER", "Check live evidence", "staff", "STAFF_VERIFICATION", verification); err != nil {
		t.Fatal(err)
	}
	p, _, _ := GetAdminPhone(ctx, phone)
	if p.ReputationLevel != model.ReputationDangerScam {
		t.Fatalf("level %+v", p)
	}
}
func TestModerationSummarySLAAndRequiredReason(t *testing.T) {
	ResetMemoryForTest()
	ctx := context.Background()
	now := time.Now().UTC()
	memMu.Lock()
	memModerationCases = map[string]model.ModerationCase{"d": {DisputeID: "d", Type: "DISPUTE", Status: "UNDER_REVIEW", Version: 1, SubmittedAt: now.Add(-8 * 24 * time.Hour)}, "r": {DisputeID: "r", Type: "REPORT_REVIEW", Status: "OPEN", Version: 1, SubmittedAt: now.Add(-4 * 24 * time.Hour)}}
	memMu.Unlock()
	q, err := ListAdminCases(ctx, "OPEN", "REPORT_REVIEW", "", 1)
	if err != nil || len(q.Items) != 1 || q.Summary.QueueCount != 2 || q.Summary.OverdueDisputes != 1 || q.Summary.OverdueReports != 1 {
		t.Fatalf("queue %+v %v", q, err)
	}
	memMu.Lock()
	memModerationCases["closed"] = model.ModerationCase{DisputeID: "closed", Status: "ACCEPTED", SubmittedAt: now.Add(-10 * 24 * time.Hour)}
	memMu.Unlock()
	active, err := ListAdminCases(ctx, "ACTIVE", "", "", 1)
	if err != nil || len(active.Items) != 1 || active.Items[0].DisputeID != "d" || active.Summary.QueueCount != 2 {
		t.Fatalf("active queue %+v %v", active, err)
	}
	if _, err = DecideAdminCase(ctx, "d", 1, "ACCEPT", " ", "staff"); !errors.Is(err, ErrInvalidDecision) {
		t.Fatal(err)
	}
}

func TestAdminCasesOrderByDeadlineAcrossTypes(t *testing.T) {
	ResetMemoryForTest()
	now := time.Now().UTC()
	memMu.Lock()
	memModerationCases = map[string]model.ModerationCase{
		"d": {DisputeID: "d", Type: "DISPUTE", Status: "OPEN", SubmittedAt: now.Add(-6 * 24 * time.Hour)},
		"b": {DisputeID: "b", Type: "REPORT_REVIEW", Status: "OPEN", SubmittedAt: now.Add(-4 * 24 * time.Hour)},
		"a": {DisputeID: "a", Type: "REPORT_REVIEW", Status: "OPEN", SubmittedAt: now.Add(-4 * 24 * time.Hour)},
	}
	memMu.Unlock()
	queue, err := ListAdminCases(context.Background(), "ACTIVE", "", "", 3)
	if err != nil || len(queue.Items) != 3 {
		t.Fatalf("queue = %+v, err = %v", queue, err)
	}
	for i, id := range []string{"a", "b", "d"} {
		if queue.Items[i].DisputeID != id {
			t.Errorf("case %d = %s, want %s", i, queue.Items[i].DisputeID, id)
		}
	}
}

func TestAdminCasesPageFiltersBeforeOffset(t *testing.T) {
	ResetMemoryForTest()
	now := time.Now().UTC()
	memMu.Lock()
	memModerationCases = map[string]model.ModerationCase{
		"closed":  {DisputeID: "closed", Type: "REPORT_REVIEW", Status: "ACCEPTED", PhoneE164: "+628111222333", SubmittedAt: now.AddDate(0, 0, -12)},
		"dispute": {DisputeID: "dispute", Type: "DISPUTE", Status: "OPEN", PhoneE164: "+628111222333", SubmittedAt: now.AddDate(0, 0, -10)},
		"other":   {DisputeID: "other", Type: "REPORT_REVIEW", Status: "OPEN", PhoneE164: "+628999999999", SubmittedAt: now.AddDate(0, 0, -9)},
		"first":   {DisputeID: "first", Type: "REPORT_REVIEW", Status: "UNDER_REVIEW", PhoneE164: "+628111222333", SubmittedAt: now.AddDate(0, 0, -8)},
		"second":  {DisputeID: "second", Type: "REPORT_REVIEW", Status: "PROCESSING", PhoneE164: "+628111222333", SubmittedAt: now.AddDate(0, 0, -5)},
		"fresh":   {DisputeID: "fresh", Type: "REPORT_REVIEW", Status: "OPEN", PhoneE164: "+628111222333", SubmittedAt: now},
	}
	memMu.Unlock()

	filter := AdminCaseFilter{Type: "REPORT_REVIEW", Query: "08111222333", Overdue: true, Offset: 1, Limit: 1}
	page, err := ListAdminCasesPage(context.Background(), filter)
	if err != nil || len(page.Items) != 1 || page.Items[0].DisputeID != "second" {
		t.Fatalf("second page = %+v, err = %v", page, err)
	}
	if page.Total != 2 || page.Offset != 1 || page.Limit != 1 {
		t.Fatalf("pagination metadata = %+v", page)
	}
	if page.Summary.QueueCount != 5 || page.Summary.OverdueDisputes != 1 || page.Summary.OverdueReports != 3 {
		t.Fatalf("global summary = %+v", page.Summary)
	}
	if deadline := page.Items[0].DeadlineAt; deadline == nil || !deadline.Equal(now.AddDate(0, 0, -2)) {
		t.Fatalf("second case deadline = %v", deadline)
	}
}

func TestReportReviewTargetsOnlyItsOwnReport(t *testing.T) {
	ResetMemoryForTest()
	ctx := context.Background()
	phone := "+6287771122399"
	first, _, _, err := CreateReportWithIdempotency(ctx, model.SpamReport{PhoneE164: phone, ReporterUserID: "review-one", CategoryCode: model.CategoryAPKSniffing, CustomTag: "APK", ReporterTrustSnapshot: 1}, "one")
	if err != nil {
		t.Fatal(err)
	}
	second, _, _, err := CreateReportWithIdempotency(ctx, model.SpamReport{PhoneE164: phone, ReporterUserID: "review-two", CategoryCode: model.CategoryAPKSniffing, CustomTag: "APK", ReporterTrustSnapshot: 1}, "two")
	if err != nil {
		t.Fatal(err)
	}
	q, err := ListAdminCases(ctx, "ACTIVE", "REPORT_REVIEW", phone, 100)
	if err != nil || len(q.Items) != 2 {
		t.Fatalf("each risk report needs a review case: cases=%d err=%v", len(q.Items), err)
	}
	id := "RPT_" + first.ID.Hex()
	if _, err := DecideAdminCase(ctx, id, 1, "REJECT", "Laporan tidak terbukti", "staff"); err != nil {
		t.Fatal(err)
	}
	_, reports, err := GetAdminPhone(ctx, phone)
	if err != nil {
		t.Fatal(err)
	}
	for _, report := range reports {
		if report.ID == first.ID && report.Status != "REJECTED" {
			t.Fatal("target report not rejected")
		}
		if report.ID == second.ID && report.Status != "VALIDATED" {
			t.Fatal("unrelated report changed")
		}
	}
	if _, err := DecideAdminCase(ctx, "RPT_"+second.ID.Hex(), 1, "ACCEPT", "Bukti cukup", "staff"); err != nil {
		t.Fatal(err)
	}
	if _, err := DecideAdminCase(ctx, id, 1, "REJECT", "Laporan tidak terbukti", "staff"); err != nil {
		t.Fatal("retry failed", err)
	}
	info, _, _, err := CreateReportWithIdempotency(ctx, model.SpamReport{PhoneE164: "+6287771122300", ReporterUserID: "info-one", CategoryCode: model.CategoryInfoTag, CustomTag: "Kurir"}, "info")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := GetAdminCase(ctx, "RPT_"+info.ID.Hex()); !errors.Is(err, ErrNotFound) {
		t.Fatal("neutral tag should not create a risk review", err)
	}
}

func TestReportReviewCanCloseAfterAcceptedDispute(t *testing.T) {
	ResetMemoryForTest()
	ctx := context.Background()
	phone := "+6287771122398"
	report, _, _, err := CreateReportWithIdempotency(ctx, model.SpamReport{PhoneE164: phone, ReporterUserID: "test-one", CategoryCode: model.CategoryAPKSniffing, CustomTag: "APK", ReporterTrustSnapshot: 1}, "disputed")
	if err != nil {
		t.Fatal(err)
	}
	dispute, _, err := CreateDisputeCase(ctx, model.DisputeRequest{Phone: phone, OwnerName: "Pemilik", Reason: "Keliru"}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = DecideAdminCase(ctx, dispute.DisputeID, 1, "ACCEPT", "Sanggahan terbukti", "staff"); err != nil {
		t.Fatal(err)
	}
	if _, err = DecideAdminCase(ctx, "RPT_"+report.ID.Hex(), 1, "ACCEPT", "Coba validasi ulang", "staff"); !errors.Is(err, ErrInvalidDecision) {
		t.Fatal("accepted dispute must not be overridden", err)
	}
	if _, err = DecideAdminCase(ctx, "RPT_"+report.ID.Hex(), 1, "REJECT", "Ditutup sesuai sanggahan pemilik", "staff"); err != nil {
		t.Fatal("stale review cannot be closed", err)
	}
}
