package config

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/model"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

const (
	reportBackfillBatchSize      = 500
	reportBackfillStartupTimeout = 2 * time.Minute
)

var (
	reportReviewProjection = bson.M{
		"_id":           1,
		"phone_e164":    1,
		"category_code": 1,
		"custom_tag":    1,
		"source":        1,
		"status":        1,
		"created_at":    1,
	}

	reportBackfillMu     sync.Mutex
	reportBackfillCancel context.CancelFunc
	reportBackfillDone   chan struct{}
	reportBackfillErr    error
)

// Satu kasus terikat ke satu laporan; keputusan tidak mengubah laporan pengguna lain.
func reportReviewCase(report model.SpamReport) *model.ModerationCase {
	if report.CategoryCode == model.CategoryInfoTag || report.ID.IsZero() || (report.Source != "" && report.Source != "APP") || (report.Status != "VALIDATED" && report.Status != "PENDING_MOD") {
		return nil
	}
	if _, ok := helper.GetCategoryInfo(report.CategoryCode); !ok {
		return nil
	}
	return &model.ModerationCase{ID: report.ID, DisputeID: "RPT_" + report.ID.Hex(), ReportID: report.ID, PhoneE164: report.PhoneE164, Type: "REPORT_REVIEW", Reason: "Tinjau laporan gangguan/penipuan: " + report.CustomTag, SubmitterID: "system:report_intake", Status: "OPEN", Version: 1, SubmittedAt: report.CreatedAt, UpdatedAt: time.Now().UTC()}
}
func ensureReportReviewCaseMemLocked(report model.SpamReport) {
	c := reportReviewCase(report)
	if c == nil {
		return
	}
	if _, exists := memModerationCases[c.DisputeID]; !exists {
		memModerationCases[c.DisputeID] = *c
	}
}
func ensureReportReviewCaseMongo(ctx context.Context, report model.SpamReport) error {
	c := reportReviewCase(report)
	if c == nil {
		return nil
	}
	_, err := MongoDB.Collection(ColModerationCases).UpdateOne(ctx, bson.M{"_id": c.ID}, bson.M{"$setOnInsert": c}, options.Update().SetUpsert(true))
	return err
}

func eligibleReportReviewFilter(extra bson.M) bson.M {
	filter := bson.M{
		"status":        bson.M{"$in": []string{"VALIDATED", "PENDING_MOD"}},
		"category_code": bson.M{"$ne": model.CategoryInfoTag},
		"$or": []bson.M{
			{"source": ""},
			{"source": "APP"},
			{"source": bson.M{"$exists": false}},
		},
	}
	for k, v := range extra {
		filter[k] = v
	}
	return filter
}

func flushReportReviewBatch(ctx context.Context, col *mongo.Collection, ops []mongo.WriteModel) error {
	if len(ops) == 0 {
		return nil
	}
	_, err := col.BulkWrite(ctx, ops, options.BulkWrite().SetOrdered(false))
	if err == nil {
		return nil
	}
	var bulkErr mongo.BulkWriteException
	if errors.As(err, &bulkErr) && bulkErr.WriteConcernError == nil && len(bulkErr.WriteErrors) > 0 {
		allDup := true
		for _, we := range bulkErr.WriteErrors {
			if we.Code != 11000 {
				allDup = false
				break
			}
		}
		if allDup {
			return nil
		}
	}
	return err
}

func backfillPhoneReportCases(ctx context.Context, phone string) error {
	return backfillReportCasesOnDB(ctx, MongoDB, bson.M{"phone_e164": phone})
}

func backfillReportCasesOnDB(ctx context.Context, db *mongo.Database, extraFilter bson.M) error {
	if db == nil {
		return nil
	}
	cur, err := db.Collection(ColSpamReports).Find(ctx, eligibleReportReviewFilter(extraFilter), options.Find().SetProjection(reportReviewProjection))
	if err != nil {
		return err
	}
	defer cur.Close(ctx)

	caseCol := db.Collection(ColModerationCases)
	ops := make([]mongo.WriteModel, 0, reportBackfillBatchSize)
	for cur.Next(ctx) {
		var report model.SpamReport
		if err := cur.Decode(&report); err != nil {
			return err
		}
		c := reportReviewCase(report)
		if c == nil {
			continue
		}
		ops = append(ops, mongo.NewUpdateOneModel().
			SetFilter(bson.M{"_id": c.ID}).
			SetUpdate(bson.M{"$setOnInsert": c}).
			SetUpsert(true))
		if len(ops) >= reportBackfillBatchSize {
			if err := flushReportReviewBatch(ctx, caseCol, ops); err != nil {
				return err
			}
			ops = ops[:0]
		}
	}
	if err := cur.Err(); err != nil {
		return err
	}
	return flushReportReviewBatch(ctx, caseCol, ops)
}

// StartReportReviewBackfill menjalankan backfill laporan historis di latar belakang dengan konteks terpisah dari tenggat startup.
func StartReportReviewBackfill(db *mongo.Database, timeout time.Duration) {
	stopReportReviewBackfill()
	if db == nil {
		return
	}
	if timeout <= 0 {
		timeout = reportBackfillStartupTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	done := make(chan struct{})

	reportBackfillMu.Lock()
	reportBackfillCancel = cancel
	reportBackfillDone = done
	reportBackfillErr = nil
	reportBackfillMu.Unlock()

	go func() {
		defer close(done)
		defer cancel()
		err := backfillReportCasesOnDB(ctx, db, nil)
		reportBackfillMu.Lock()
		reportBackfillErr = err
		reportBackfillMu.Unlock()
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, mongo.ErrClientDisconnected) {
			log.Printf("[config/report_review] Backfill latar belakang laporan historis selesai dengan peringatan: %v", err)
		}
	}()
}

// WaitReportReviewBackfill menunggu backfill latar belakang yang sedang berjalan selesai.
func WaitReportReviewBackfill(ctx context.Context) error {
	reportBackfillMu.Lock()
	done := reportBackfillDone
	reportBackfillMu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		reportBackfillMu.Lock()
		err := reportBackfillErr
		reportBackfillMu.Unlock()
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// StopReportReviewBackfill menghentikan backfill latar belakang secara aman saat shutdown server.
func StopReportReviewBackfill() {
	stopReportReviewBackfill()
}

func stopReportReviewBackfill() {
	reportBackfillMu.Lock()
	cancel := reportBackfillCancel
	done := reportBackfillDone
	reportBackfillCancel = nil
	reportBackfillDone = nil
	reportBackfillErr = nil
	reportBackfillMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// Pulihkan juga laporan yang tersimpan sebelum alur antrean tersedia.
func BackfillReportReviewCases(ctx context.Context) error {
	if MongoConnected && MongoDB != nil {
		return backfillReportCasesOnDB(ctx, MongoDB, nil)
	}
	memMu.Lock()
	defer memMu.Unlock()
	for _, reports := range memSpamReports {
		for _, report := range reports {
			ensureReportReviewCaseMemLocked(report)
		}
	}
	return nil
}
