package config

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/CallTag/backend/model"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

const (
	// ReportEvidenceDefaultRetention adalah masa simpan maksimum lampiran bukti sebelum pembersihan otomatis.
	ReportEvidenceDefaultRetention = 90 * 24 * time.Hour
	// ReportEvidenceClosedRetention adalah masa simpan lampiran setelah kasus moderasi diputuskan/ditutup.
	ReportEvidenceClosedRetention = 30 * 24 * time.Hour
)

// Store the image atomically with its report while keeping it outside the report model.
type reportDocument struct {
	model.SpamReport `bson:",inline"`
	EvidenceJPEG     []byte `bson:"evidence_jpeg,omitempty" json:"-"`
}

var (
	memReportEvidence         = make(map[primitive.ObjectID][]byte)    // Protected by memMu.
	memReportEvidenceExpires  = make(map[primitive.ObjectID]time.Time) // Protected by memMu.
	reportWithoutEvidenceJPEG = bson.M{"evidence_jpeg": 0}

	maintenanceMu     sync.Mutex
	maintenanceCancel context.CancelFunc
	maintenanceDone   chan struct{}
)

func GetReportEvidence(ctx context.Context, id primitive.ObjectID) ([]byte, error) {
	now := time.Now().UTC()
	if MongoConnected && MongoDB != nil {
		var stored struct {
			JPEG           []byte     `bson:"evidence_jpeg"`
			ReporterUserID string     `bson:"reporter_user_id"`
			ExpiresAt      *time.Time `bson:"evidence_expires_at"`
		}
		projection := bson.M{"evidence_jpeg": 1, "reporter_user_id": 1, "evidence_expires_at": 1, "_id": 0}
		err := MongoDB.Collection(ColSpamReports).FindOne(ctx, bson.M{"_id": id}, options.FindOne().SetProjection(projection)).Decode(&stored)
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		if len(stored.JPEG) == 0 {
			return nil, ErrNotFound
		}
		if stored.ExpiresAt != nil && !stored.ExpiresAt.After(now) {
			return nil, ErrNotFound
		}
		deletionStarted, err := reportOwnerDeletionStartedMongo(ctx, stored.ReporterUserID)
		if err != nil {
			return nil, err
		}
		if deletionStarted {
			return nil, ErrNotFound
		}
		return stored.JPEG, nil
	}

	memMu.RLock()
	defer memMu.RUnlock()
	jpeg := memReportEvidence[id]
	if len(jpeg) == 0 {
		return nil, ErrNotFound
	}
	if exp, ok := memReportEvidenceExpires[id]; ok && !exp.After(now) {
		return nil, ErrNotFound
	}
	return bytes.Clone(jpeg), nil
}

// PurgeExpiredReportEvidence membersihkan blob evidence_jpeg yang telah melewati batas retensi
// tanpa menghapus laporan maupun hash bukti untuk jejak audit moderasi.
func PurgeExpiredReportEvidence(ctx context.Context, now time.Time) (int64, error) {
	now = now.UTC()
	if MongoConnected && MongoDB != nil {
		return purgeExpiredReportEvidenceOnDB(ctx, MongoDB, now)
	}

	memMu.Lock()
	defer memMu.Unlock()
	var purged int64
	for id, exp := range memReportEvidenceExpires {
		if !exp.After(now) {
			if len(memReportEvidence[id]) > 0 {
				purged++
			}
			delete(memReportEvidence, id)
			delete(memReportEvidenceExpires, id)
		}
	}
	if purged > 0 {
		for phone, list := range memSpamReports {
			changed := false
			for i := range list {
				if list[i].EvidenceExpiresAt != nil && !list[i].EvidenceExpiresAt.After(now) {
					list[i].EvidenceExpiresAt = nil
					changed = true
				}
			}
			if changed {
				memSpamReports[phone] = list
			}
		}
	}
	return purged, nil
}

func purgeExpiredReportEvidenceOnDB(ctx context.Context, db *mongo.Database, now time.Time) (int64, error) {
	if db == nil {
		return 0, nil
	}
	res, err := db.Collection(ColSpamReports).UpdateMany(
		ctx,
		bson.M{
			"evidence_expires_at": bson.M{"$lte": now},
			"evidence_jpeg":       bson.M{"$exists": true},
		},
		bson.M{
			"$unset": bson.M{
				"evidence_jpeg":       "",
				"evidence_expires_at": "",
			},
		},
	)
	if err != nil {
		return 0, err
	}
	return res.ModifiedCount, nil
}

func shortenReportEvidenceRetentionMongo(ctx context.Context, reportIDs []primitive.ObjectID, phone string, decidedAt time.Time) error {
	if len(reportIDs) == 0 || !MongoConnected || MongoDB == nil {
		return nil
	}
	deadline := decidedAt.UTC().Add(ReportEvidenceClosedRetention)
	_, err := MongoDB.Collection(ColSpamReports).UpdateMany(
		ctx,
		bson.M{
			"_id":           bson.M{"$in": reportIDs},
			"phone_e164":    phone,
			"evidence_jpeg": bson.M{"$exists": true},
			"$or": []bson.M{
				{"evidence_expires_at": bson.M{"$exists": false}},
				{"evidence_expires_at": bson.M{"$gt": deadline}},
			},
		},
		bson.M{"$set": bson.M{"evidence_expires_at": deadline}},
	)
	return err
}

func shortenReportEvidenceRetentionMemLocked(reportIDs []primitive.ObjectID, phone string, decidedAt time.Time) {
	if len(reportIDs) == 0 {
		return
	}
	deadline := decidedAt.UTC().Add(ReportEvidenceClosedRetention)
	idSet := make(map[primitive.ObjectID]bool, len(reportIDs))
	for _, id := range reportIDs {
		idSet[id] = true
		if len(memReportEvidence[id]) > 0 {
			if cur, ok := memReportEvidenceExpires[id]; !ok || cur.After(deadline) {
				memReportEvidenceExpires[id] = deadline
			}
		}
	}
	list := memSpamReports[phone]
	changed := false
	for i := range list {
		if idSet[list[i].ID] && len(memReportEvidence[list[i].ID]) > 0 {
			if list[i].EvidenceExpiresAt == nil || list[i].EvidenceExpiresAt.After(deadline) {
				d := deadline
				list[i].EvidenceExpiresAt = &d
				changed = true
			}
		}
	}
	if changed {
		memSpamReports[phone] = list
	}
}

// StartMaintenanceScheduler menjalankan pembersihan otomatis bukti kedaluwarsa dan rekonsiliasi decay skor secara berkala.
func StartMaintenanceScheduler(db *mongo.Database, interval time.Duration) {
	StopMaintenanceScheduler()
	if interval <= 0 {
		interval = 6 * time.Hour
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	maintenanceMu.Lock()
	maintenanceCancel = cancel
	maintenanceDone = done
	maintenanceMu.Unlock()

	go func() {
		defer close(done)
		runPass := func() {
			passCtx, passCancel := context.WithTimeout(ctx, 2*time.Minute)
			defer passCancel()
			now := time.Now().UTC()
			if db != nil {
				if purged, err := purgeExpiredReportEvidenceOnDB(passCtx, db, now); err != nil {
					if !errors.Is(err, context.Canceled) && !errors.Is(err, mongo.ErrClientDisconnected) {
						log.Printf("[config/maintenance] Pembersihan bukti kedaluwarsa gagal: %v", err)
					}
				} else if purged > 0 {
					log.Printf("[config/maintenance] Membersihkan %d lampiran bukti yang melewati batas retensi.", purged)
				}
			}
			if MongoConnected && MongoDB != nil && MongoDB == db {
				if updated, err := ReconcileAllPhoneTags(passCtx, now); err != nil {
					if !errors.Is(err, context.Canceled) && !errors.Is(err, mongo.ErrClientDisconnected) {
						log.Printf("[config/maintenance] Rekonsiliasi decay phone_tags gagal: %v", err)
					}
				} else if updated > 0 {
					log.Printf("[config/maintenance] Rekonsiliasi decay memperbarui %d phone_tags.", updated)
				}
			}
		}

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		runPass()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runPass()
			}
		}
	}()
}

// StopMaintenanceScheduler menghentikan worker pembersihan latar belakang secara rapi saat shutdown/test reset.
func StopMaintenanceScheduler() {
	maintenanceMu.Lock()
	cancel := maintenanceCancel
	done := maintenanceDone
	maintenanceCancel = nil
	maintenanceDone = nil
	maintenanceMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func reportOwnerDeletionStartedMongo(ctx context.Context, reporterID string) (bool, error) {
	id, err := primitive.ObjectIDFromHex(reporterID)
	if err != nil {
		return false, nil
	}
	var owner struct {
		Status string `bson:"status"`
	}
	projection := bson.M{"status": 1, "_id": 0}
	err = MongoDB.Collection(ColUsers).FindOne(ctx, bson.M{"_id": id}, options.FindOne().SetProjection(projection)).Decode(&owner)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}
	return strings.EqualFold(owner.Status, "DELETION_REQUESTED") || strings.EqualFold(owner.Status, "DELETED"), err
}

func staffCaseReports(reports []model.SpamReport) []model.StaffReport {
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
