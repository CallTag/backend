package config

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/CallTag/backend/model"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func TestAdminRecentReportsWithoutModerationCases(t *testing.T) {
	for _, storage := range []string{"memory", "mongo"} {
		t.Run(storage, func(t *testing.T) {
			ResetMemoryForTest()
			t.Cleanup(ResetMemoryForTest)
			memSpamReports = map[string][]model.SpamReport{}
			ctx := context.Background()
			if storage == "mongo" {
				uri := os.Getenv("CALLTAG_TEST_MONGO_URI")
				if uri == "" {
					t.Skip("requires isolated MongoDB")
				}
				client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
				if err != nil {
					t.Fatal(err)
				}
				MongoDB = client.Database("admin_reports_" + primitive.NewObjectID().Hex())
				MongoConnected = true
				db := MongoDB
				t.Cleanup(func() { _ = db.Drop(ctx); _ = client.Disconnect(ctx) })
			}
			now := time.Now().UTC()
			add := func(report model.SpamReport) {
				if storage == "mongo" {
					if _, err := MongoDB.Collection(ColSpamReports).InsertOne(ctx, report); err != nil {
						t.Fatal(err)
					}
				} else {
					memSpamReports[report.PhoneE164] = append(memSpamReports[report.PhoneE164], report)
				}
			}
			read := func() (int, []map[string]any) {
				// Case filters must not hide reports counted by the global 24-hour card.
				queue, err := ListAdminCases(ctx, "ACTIVE", "DISPUTE", "no-matching-case", 1)
				if err != nil {
					t.Fatal(err)
				}
				if len(queue.Items) != 0 || queue.Summary.QueueCount != 0 {
					t.Fatal("ordinary report created a moderation case")
				}
				raw, err := json.Marshal(queue)
				if err != nil {
					t.Fatal(err)
				}
				var payload struct {
					RecentReports []map[string]any `json:"recent_reports"`
				}
				if err := json.Unmarshal(raw, &payload); err != nil {
					t.Fatal(err)
				}
				if payload.RecentReports == nil {
					t.Fatal("recent_reports missing from queue response")
				}
				if strings.Contains(string(raw), "private-") || strings.Contains(string(raw), "reporter_user_id") || strings.Contains(string(raw), "idempotency_key") {
					t.Fatal("private report fields leaked")
				}
				return queue.Summary.Reports24h, payload.RecentReports
			}
			count, reports := read()
			if count != 0 || len(reports) != 0 {
				t.Fatal("empty report list must be an array")
			}
			add(model.SpamReport{ID: primitive.NewObjectID(), PhoneE164: "+628123456789", CategoryCode: model.CategoryTelemarketing, CustomTag: "Penawaran", Status: "VALIDATED", CreatedAt: now.Add(-time.Minute), ReporterUserID: "private-reporter", IdempotencyKey: "private-key"})
			count, reports = read()
			if count != 1 || len(reports) != 1 || reports[0]["phone_e164"] != "+628123456789" || reports[0]["status"] != "VALIDATED" {
				t.Fatalf("missing stored report: count=%d rows=%v", count, reports)
			}
			add(model.SpamReport{ID: primitive.NewObjectID(), PhoneE164: "+628000000000", Status: "VALIDATED", CreatedAt: now.Add(-25 * time.Hour)})
			count, reports = read()
			if count != 1 || len(reports) != 1 {
				t.Fatal("expired report included")
			}
			for i := 0; i < 101; i++ {
				add(model.SpamReport{ID: primitive.NewObjectID(), PhoneE164: fmt.Sprintf("+628%09d", i), Status: "REJECTED", CreatedAt: now.Add(time.Duration(i-200) * time.Minute)})
			}
			count, reports = read()
			if count != 102 || len(reports) != 100 || reports[0]["phone_e164"] != "+628123456789" || reports[1]["phone_e164"] != "+628000000100" {
				t.Fatalf("wrong report order/limit: total=%d rows=%d", count, len(reports))
			}
		})
	}
}
