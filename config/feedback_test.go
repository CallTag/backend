package config

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/CallTag/backend/model"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

func TestFeedbackValidationSanitizationAndSummary(t *testing.T) {
	ResetMemoryForTest()
	ctx := context.Background()

	// 1. Validasi input tidak valid ditolak dengan ErrInvalidFeedback
	invalidCases := []model.FeedbackRequest{
		{Category: "UNKNOWN", Rating: 5, Comment: "Aplikasi bagus sekali"},
		{Category: "EVALUATION", Rating: 6, Comment: "Aplikasi bagus sekali"},
		{Category: "EVALUATION", Rating: 4, EaseOfUseScore: 9, Comment: "Aplikasi bagus sekali"},
		{Category: "EVALUATION", Rating: 4, FavoriteFeatures: []string{"INVALID_FEAT"}, Comment: "Aplikasi bagus sekali"},
		{Category: "EVALUATION", Rating: 4, Comment: strings.Repeat("a", 1501)},
	}
	for i, tc := range invalidCases {
		if _, err := CreateUserFeedback(ctx, tc, "user:1", "Tester"); !errors.Is(err, ErrInvalidFeedback) {
			t.Fatalf("case %d: expected ErrInvalidFeedback, got %v", i, err)
		}
	}

	// 2. PII dalam komentar otomatis disensor & fitur favorit dideduplikasi
	f1, err := CreateUserFeedback(ctx, model.FeedbackRequest{
		Category:             " evaluation ",
		Rating:               5,
		EaseOfUseScore:       5,
		TagUsefulnessScore:   4,
		GuardUsefulnessScore: 5,
		FavoriteFeatures:     []string{"contact_tags", "ANTI_UNSAVED_CALL", "CONTACT_TAGS"},
		Comment:              "Hubungi 081234567890 atau test@example.com jika ada kendala OTP 123456.",
		IsAnonymous:          false,
		AppVersion:           "2.0.0",
		DeviceModel:          "Pixel 7",
		AndroidVersion:       "14",
	}, "user:u1", "Budi Kelas A")
	if err != nil {
		t.Fatalf("create f1 failed: %v", err)
	}
	if f1.Category != model.FeedbackCategoryEvaluation {
		t.Fatalf("expected EVALUATION, got %s", f1.Category)
	}
	if len(f1.FavoriteFeatures) != 2 {
		t.Fatalf("expected 2 deduped features, got %v", f1.FavoriteFeatures)
	}
	if strings.Contains(f1.Comment, "081234567890") || strings.Contains(f1.Comment, "test@example.com") {
		t.Fatalf("expected PII redacted in comment, got %q", f1.Comment)
	}

	// 3. Feedback anonim memaksa AuthorLabel = "Anonim"
	f2, err := CreateUserFeedback(ctx, model.FeedbackRequest{
		Category:         "FEATURE_REQUEST",
		Rating:           3,
		EaseOfUseScore:   3,
		FavoriteFeatures: []string{"CONTACT_TAGS", "FOCUS_MODE"},
		Comment:          "Tambahkan filter jadwal fokus per hari kuliah.",
		IsAnonymous:      true,
	}, "user:u2", "Siti Rahasia")
	if err != nil {
		t.Fatalf("create f2 failed: %v", err)
	}
	if f2.AuthorLabel != "Anonim" || !f2.IsAnonymous {
		t.Fatalf("expected Anonim with is_anonymous=true, got label=%q anon=%v", f2.AuthorLabel, f2.IsAnonymous)
	}

	// 4. Ringkasan statistik, filter & status update
	if _, err := UpdateAdminFeedbackStatus(ctx, f1.FeedbackID, model.FeedbackStatusReviewed, "Siap dimasukkan ke bab evaluasi", "admin1"); err != nil {
		t.Fatalf("update status failed: %v", err)
	}
	if _, err := UpdateAdminFeedbackStatus(ctx, f2.FeedbackID, model.FeedbackStatusFollowedUp, "Masuk backlog iterasi berikutnya", "mod1"); err != nil {
		t.Fatalf("update status f2 failed: %v", err)
	}

	res, err := ListAdminFeedback(ctx, FeedbackAdminFilter{})
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	if res.Total != 2 || res.Summary.TotalCount != 2 {
		t.Fatalf("expected total 2, got total=%d summary=%d", res.Total, res.Summary.TotalCount)
	}
	if res.Summary.AverageRating != 4.0 {
		t.Fatalf("expected average rating 4.0, got %.2f", res.Summary.AverageRating)
	}
	if res.Summary.AvgEaseOfUse != 4.0 || res.Summary.AvgTagUsefulness != 4.0 || res.Summary.AvgGuardUsefulness != 5.0 {
		t.Fatalf("unexpected sub-scores: %+v", res.Summary)
	}
	if res.Summary.ReviewedCount != 1 || res.Summary.FollowedUpCount != 1 || res.Summary.NewCount != 0 {
		t.Fatalf("unexpected status counts: %+v", res.Summary)
	}
	if len(res.Summary.TopFeatures) == 0 || res.Summary.TopFeatures[0].Feature != "CONTACT_TAGS" || res.Summary.TopFeatures[0].Count != 2 {
		t.Fatalf("unexpected top features: %+v", res.Summary.TopFeatures)
	}

	// 5. Export flat dataset & Markdown report
	exported, err := ExportAdminDataset(ctx, "user_feedback")
	if err != nil || len(exported) != 2 {
		t.Fatalf("export user_feedback failed: rows=%d err=%v", len(exported), err)
	}
	md, err := BuildFeedbackMarkdownReport(ctx, FeedbackAdminFilter{})
	if err != nil {
		t.Fatalf("BuildFeedbackMarkdownReport failed: %v", err)
	}
	for _, want := range []string{
		"# Laporan Evaluasi & Feedback Pengguna CallTag",
		"4.00 / 5.00",
		"CONTACT_TAGS",
		"Siap dimasukkan ke bab evaluasi",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown report missing %q:\n%s", want, md)
		}
	}

	// 6. Komentar esai bersifat opsional (tetap diterima bila kosong) dan terformat rapi di Markdown
	f3, err := CreateUserFeedback(ctx, model.FeedbackRequest{
		Category:         "EVALUATION",
		Rating:           5,
		FavoriteFeatures: []string{"CALLER_ID"},
	}, "user:u3", "Dewi")
	if err != nil {
		t.Fatalf("expected optional comment feedback to succeed, got %v", err)
	}
	if f3.Comment != "" {
		t.Fatalf("expected empty comment stored as empty string, got %q", f3.Comment)
	}
	md2, err := BuildFeedbackMarkdownReport(ctx, FeedbackAdminFilter{})
	if err != nil {
		t.Fatalf("BuildFeedbackMarkdownReport after optional comment failed: %v", err)
	}
	if !strings.Contains(md2, "_Tidak ada komentar tambahan (hanya penilaian terstruktur)._") {
		t.Fatalf("markdown report missing optional comment placeholder:\n%s", md2)
	}
}

func TestRequestAccountDeletionAnonymizesFeedback(t *testing.T) {
	ResetMemoryForTest()
	ctx := context.Background()

	uid := primitive.NewObjectID()
	seedTestUser(uid)

	created, err := CreateUserFeedback(ctx, model.FeedbackRequest{
		Category:    "UI_UX",
		Rating:      5,
		Comment:     "Tampilan daftar tag kontak sangat jelas dan mudah dibaca.",
		IsAnonymous: false,
	}, "user:"+uid.Hex(), "Mahasiswa Uji")
	if err != nil {
		t.Fatalf("create feedback failed: %v", err)
	}
	if created.AuthorLabel != "Mahasiswa Uji" {
		t.Fatalf("expected named author, got %q", created.AuthorLabel)
	}

	if err := RequestAccountDeletion(ctx, uid.Hex(), 0); err != nil {
		t.Fatalf("RequestAccountDeletion failed: %v", err)
	}

	list, err := ListAdminFeedback(ctx, FeedbackAdminFilter{})
	if err != nil {
		t.Fatalf("list after deletion failed: %v", err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("expected feedback retained anonymously, got %d items", len(list.Items))
	}
	if list.Items[0].AuthorLabel != "Anonim" || !list.Items[0].IsAnonymous {
		t.Fatalf("expected anonymized author, got label=%q anon=%v", list.Items[0].AuthorLabel, list.Items[0].IsAnonymous)
	}
}

