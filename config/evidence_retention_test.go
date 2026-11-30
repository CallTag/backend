package config

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"testing"
	"time"

	"github.com/CallTag/backend/model"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func makeRetentionJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{R: 20, G: 120, B: 100, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 75}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestEvidenceAutomaticRetentionPurgeMemoryAndMongo(t *testing.T) {
	runCase := func(t *testing.T, useMongo bool) {
		ResetMemoryForTest()
		defer ResetMemoryForTest()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		if useMongo {
			uri := os.Getenv("CALLTAG_TEST_MONGO_URI")
			if uri == "" {
				t.Skip("set CALLTAG_TEST_MONGO_URI for Mongo retention test")
			}
			client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
			if err != nil {
				t.Fatal(err)
			}
			defer client.Disconnect(context.Background())
			MongoClient = client
			MongoDB = client.Database("evidence_retention_" + primitive.NewObjectID().Hex())
			MongoConnected = true
			defer MongoDB.Drop(context.Background())
			if err := EnsureIndexesAndSeed(ctx); err != nil {
				t.Fatal(err)
			}
		}

		jpegBytes := makeRetentionJPEG(t)

		// 1. Laporan dengan bukti gambar: otomatis mendapat retensi 90 hari.
		rep1, _, created, err := CreateReportWithEvidence(ctx, model.SpamReport{
			PhoneE164:             "+6287771110001",
			ReporterUserID:        "ret-user-1",
			CategoryCode:          model.CategoryAPKSniffing,
			CustomTag:             "Kurir APK",
			Comment:               "Kirim file APK",
			CallType:              "WHATSAPP_CHAT",
			EvidenceHash:          "hash-auto-90d",
			ReporterTrustSnapshot: 1.0,
		}, "idem-ret-1", jpegBytes)
		if err != nil || !created {
			t.Fatalf("CreateReportWithEvidence 1 gagal: created=%v err=%v", created, err)
		}
		if _, err := GetReportEvidence(ctx, rep1.ID); err != nil {
			t.Fatalf("bukti baru seharusnya terbaca: %v", err)
		}

		// Pada hari ke-30, bukti open belum boleh dihapus.
		purgedEarly, err := PurgeExpiredReportEvidence(ctx, rep1.CreatedAt.Add(30*24*time.Hour))
		if err != nil {
			t.Fatalf("PurgeExpiredReportEvidence awal gagal: %v", err)
		}
		if purgedEarly != 0 {
			t.Fatalf("bukti belum kedaluwarsa tidak boleh terhapus: purged=%d", purgedEarly)
		}
		if _, err := GetReportEvidence(ctx, rep1.ID); err != nil {
			t.Fatalf("bukti sebelum 90 hari seharusnya masih terbaca: %v", err)
		}

		// 2. Laporan kedua ditutup kasusnya oleh moderator -> retensi diperpendek menjadi 30 hari pasca keputusan.
		rep2, _, created, err := CreateReportWithEvidence(ctx, model.SpamReport{
			PhoneE164:             "+6287771110002",
			ReporterUserID:        "ret-user-2",
			CategoryCode:          model.CategoryPinjolDC,
			CustomTag:             "Pinjol",
			Comment:               "Tagih paksa",
			CallType:              "CELLULAR_CALL",
			EvidenceHash:          "hash-closed-30d",
			ReporterTrustSnapshot: 1.0,
		}, "idem-ret-2", jpegBytes)
		if err != nil || !created {
			t.Fatalf("CreateReportWithEvidence 2 gagal: created=%v err=%v", created, err)
		}
		if _, err := DecideAdminCase(ctx, "RPT_"+rep2.ID.Hex(), 1, "REJECT", "Tidak cukup bukti", "staff:mod"); err != nil {
			t.Fatalf("DecideAdminCase gagal: %v", err)
		}

		// Pada hari ke-31 setelah keputusan, bukti rep2 wajib terhapus otomatis, sementara rep1 (belum 90 hari) tetap ada.
		purgedClosed, err := PurgeExpiredReportEvidence(ctx, time.Now().UTC().Add(31*24*time.Hour))
		if err != nil {
			t.Fatalf("PurgeExpiredReportEvidence pasca tutup gagal: %v", err)
		}
		if purgedClosed != 1 {
			t.Fatalf("diharapkan 1 bukti kasus selesai terhapus pada hari ke-31, got %d", purgedClosed)
		}
		if _, err := GetReportEvidence(ctx, rep2.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("bukti rep2 seharusnya sudah dihapus otomatis: err=%v", err)
		}
		if _, err := GetReportEvidence(ctx, rep1.ID); err != nil {
			t.Fatalf("bukti rep1 yang masih open seharusnya masih ada pada hari ke-31: err=%v", err)
		}

		// Pada hari ke-91, bukti rep1 wajib terhapus otomatis sementara metadata laporan & hash tetap tersimpan.
		purgedOld, err := PurgeExpiredReportEvidence(ctx, rep1.CreatedAt.Add(91*24*time.Hour))
		if err != nil {
			t.Fatalf("PurgeExpiredReportEvidence 91 hari gagal: %v", err)
		}
		if purgedOld != 1 {
			t.Fatalf("diharapkan 1 bukti >90 hari terhapus, got %d", purgedOld)
		}
		if _, err := GetReportEvidence(ctx, rep1.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("bukti rep1 >90 hari seharusnya sudah terhapus: err=%v", err)
		}
		_, reps, err := GetAdminPhone(ctx, rep1.PhoneE164)
		if err != nil || len(reps) != 1 || reps[0].EvidenceHash == "" || reps[0].EvidenceHash != rep1.EvidenceHash {
			t.Fatalf("metadata laporan/hash audit harus tetap tersimpan setelah blob dibersihkan: reps=%+v wantHash=%s err=%v", reps, rep1.EvidenceHash, err)
		}
	}

	t.Run("memory", func(t *testing.T) { runCase(t, false) })
	t.Run("mongo", func(t *testing.T) { runCase(t, true) })
}
