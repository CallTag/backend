package config

import (
	"context"
	"github.com/CallTag/backend/model"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"os"
	"testing"
	"time"
)

func TestReportReviewMongoBackfillAndDecision(t *testing.T) {
	uri := os.Getenv("CALLTAG_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("requires isolated MongoDB")
	}
	ResetMemoryForTest()
	defer ResetMemoryForTest()
	ctx := context.Background()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Disconnect(ctx)
	MongoDB = client.Database("review_intake_" + primitive.NewObjectID().Hex())
	MongoConnected = true
	defer MongoDB.Drop(ctx)
	// Historical reports predate the new intake path.
	risk := model.SpamReport{ID: primitive.NewObjectID(), PhoneE164: "+6287771234500", ReporterUserID: "one", CategoryCode: model.CategoryAPKSniffing, CustomTag: "APK", Status: "VALIDATED", CreatedAt: time.Now().UTC(), ReporterTrustSnapshot: 1}
	info := risk
	info.ID = primitive.NewObjectID()
	info.CategoryCode = model.CategoryInfoTag
	for _, r := range []model.SpamReport{risk, info} {
		if _, err := MongoDB.Collection(ColSpamReports).InsertOne(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := BackfillReportReviewCases(ctx); err != nil {
			t.Fatal(err)
		}
	}
	q, err := ListAdminCases(ctx, "ACTIVE", "", "", 100)
	if err != nil || len(q.Items) != 1 || q.Items[0].ReportID != risk.ID {
		t.Fatalf("wrong backfill: %+v %v", q.Items, err)
	}
	if _, err = DecideAdminCase(ctx, q.Items[0].DisputeID, 1, "REJECT", "Tidak terbukti", "staff"); err != nil {
		t.Fatal(err)
	}
	if err = BackfillReportReviewCases(ctx); err != nil {
		t.Fatal(err)
	}
	q, err = ListAdminCases(ctx, "ACTIVE", "", "", 100)
	if err != nil || len(q.Items) != 0 {
		t.Fatal("backfill reopened decided case", err)
	}
	var saved model.SpamReport
	if err = MongoDB.Collection(ColSpamReports).FindOne(ctx, bson.M{"_id": risk.ID}).Decode(&saved); err != nil || saved.Status != "REJECTED" {
		t.Fatal("target not rejected", err)
	}
	if err = MongoDB.Collection(ColSpamReports).FindOne(ctx, bson.M{"_id": info.ID}).Decode(&saved); err != nil || saved.Status != "VALIDATED" {
		t.Fatal("neutral tag changed", err)
	}
	// Submission and replay must produce exactly one case.
	report, _, created, err := CreateReportWithIdempotency(ctx, model.SpamReport{PhoneE164: "+6287771234599", ReporterUserID: "new", CategoryCode: model.CategoryTelemarketing, CustomTag: "Spam", ReporterTrustSnapshot: 1}, "new-report")
	if err != nil || !created {
		t.Fatal(err)
	}
	if _, _, created, err = CreateReportWithIdempotency(ctx, *report, "new-report"); err != nil || created {
		t.Fatal("replay", err)
	}
	q, err = ListAdminCases(ctx, "ACTIVE", "REPORT_REVIEW", report.PhoneE164, 100)
	if err != nil || len(q.Items) != 1 {
		t.Fatal("submission/replay queue", err)
	}
}

func TestEnsureIndexesAndSeedDecouplesReportBackfill(t *testing.T) {
	uri := os.Getenv("CALLTAG_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("requires isolated MongoDB")
	}
	ResetMemoryForTest()
	defer ResetMemoryForTest()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Disconnect(context.Background())
	MongoClient = client
	MongoDB = client.Database("startup_decouple_" + primitive.NewObjectID().Hex())
	MongoConnected = true
	defer MongoDB.Drop(context.Background())

	now := time.Now().UTC()
	const eligibleCount = 4000
	const ignoredCount = 1000
	docs := make([]interface{}, 0, eligibleCount+ignoredCount)
	var decidedReportID primitive.ObjectID
	for i := 0; i < eligibleCount; i++ {
		id := primitive.NewObjectID()
		if i == 0 {
			decidedReportID = id
		}
		docs = append(docs, model.SpamReport{
			ID:                    id,
			PhoneE164:             "+6287779000001",
			ReporterUserID:        "hist_user",
			CategoryCode:          model.CategoryAPKSniffing,
			CustomTag:             "Kurir APK",
			Status:                "VALIDATED",
			Source:                "APP",
			CreatedAt:             now.Add(-time.Duration(i) * time.Minute),
			ReporterTrustSnapshot: 1,
		})
	}
	for i := 0; i < ignoredCount; i++ {
		cat := model.CategoryInfoTag
		src := "APP"
		if i%2 == 1 {
			cat = model.CategoryPinjolDC
			src = "SEED_IMPORT"
		}
		docs = append(docs, model.SpamReport{
			ID:                    primitive.NewObjectID(),
			PhoneE164:             "+6287779000002",
			ReporterUserID:        "hist_user",
			CategoryCode:          cat,
			CustomTag:             "Info Umum",
			Status:                "VALIDATED",
			Source:                src,
			CreatedAt:             now.Add(-time.Duration(i) * time.Minute),
			ReporterTrustSnapshot: 1,
		})
	}
	if _, err := MongoDB.Collection(ColSpamReports).InsertMany(ctx, docs); err != nil {
		t.Fatal(err)
	}
	// Satu kasus sudah diputuskan sebelumnya; backfill tidak boleh membukanya kembali.
	decidedCase := model.ModerationCase{
		ID:          decidedReportID,
		DisputeID:   "RPT_" + decidedReportID.Hex(),
		ReportID:    decidedReportID,
		PhoneE164:   "+6287779000001",
		Type:        "REPORT_REVIEW",
		Reason:      "Tinjau laporan gangguan/penipuan: Kurir APK",
		SubmitterID: "system:report_intake",
		Status:      "ACCEPTED",
		Version:     2,
		SubmittedAt: now,
		UpdatedAt:   now,
	}
	if _, err := MongoDB.Collection(ColModerationCases).InsertOne(ctx, decidedCase); err != nil {
		t.Fatal(err)
	}

	startEnsure := time.Now()
	if err := EnsureIndexesAndSeed(ctx); err != nil {
		t.Fatalf("EnsureIndexesAndSeed gagal: %v", err)
	}
	ensureElapsed := time.Since(startEnsure)
	t.Logf("EnsureIndexesAndSeed elapsed on %d historical reports: %v", eligibleCount+ignoredCount, ensureElapsed)

	// Startup index/seed tidak boleh tersandera oleh backfill laporan historis.
	openBeforeBackfill, err := MongoDB.Collection(ColModerationCases).CountDocuments(ctx, bson.M{"type": "REPORT_REVIEW", "status": "OPEN"})
	if err != nil {
		t.Fatal(err)
	}
	if openBeforeBackfill != 0 {
		t.Fatalf("EnsureIndexesAndSeed masih menjalankan backfill laporan historis secara sinkron: %d kasus OPEN terbentuk (durasi %v)", openBeforeBackfill, ensureElapsed)
	}

	// Backfill latar belakang berjalan dengan konteks independen dari tenggat startup.
	startBackfill := time.Now()
	StartReportReviewBackfill(MongoDB, 30*time.Second)
	if err := WaitReportReviewBackfill(ctx); err != nil {
		t.Fatalf("WaitReportReviewBackfill gagal: %v", err)
	}
	backfillElapsed := time.Since(startBackfill)
	t.Logf("StartReportReviewBackfill elapsed on %d historical reports (%d eligible): %v", eligibleCount+ignoredCount, eligibleCount, backfillElapsed)

	openAfterBackfill, err := MongoDB.Collection(ColModerationCases).CountDocuments(ctx, bson.M{"type": "REPORT_REVIEW", "status": "OPEN"})
	if err != nil {
		t.Fatal(err)
	}
	if openAfterBackfill != eligibleCount-1 {
		t.Fatalf("jumlah kasus OPEN setelah backfill salah: got %d want %d", openAfterBackfill, eligibleCount-1)
	}
	// Pastikan INFO_TAG dan non-APP tidak masuk antrean kasus.
	totalReportCases, err := MongoDB.Collection(ColModerationCases).CountDocuments(ctx, bson.M{"type": "REPORT_REVIEW"})
	if err != nil {
		t.Fatal(err)
	}
	if totalReportCases != eligibleCount {
		t.Fatalf("laporan INFO_TAG atau non-APP ikut menjadi kasus: got %d want %d", totalReportCases, eligibleCount)
	}
	var kept model.ModerationCase
	if err := MongoDB.Collection(ColModerationCases).FindOne(ctx, bson.M{"_id": decidedReportID}).Decode(&kept); err != nil {
		t.Fatal(err)
	}
	if kept.Status != "ACCEPTED" || kept.Version != 2 {
		t.Fatalf("kasus yang sudah diputuskan berubah oleh backfill: %+v", kept)
	}

	// Idempoten saat dijalankan ulang.
	if err := BackfillReportReviewCases(ctx); err != nil {
		t.Fatalf("BackfillReportReviewCases ulang gagal: %v", err)
	}
	if err := MongoDB.Collection(ColModerationCases).FindOne(ctx, bson.M{"_id": decidedReportID}).Decode(&kept); err != nil {
		t.Fatal(err)
	}
	if kept.Status != "ACCEPTED" || kept.Version != 2 {
		t.Fatalf("kasus yang sudah diputuskan berubah pada backfill kedua: %+v", kept)
	}
}
