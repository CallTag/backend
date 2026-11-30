package config

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/CallTag/backend/model"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func TestAdminAuditMongoFiltersAndPagesTimestampTies(t *testing.T) {
	uri := os.Getenv("CALLTAG_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("set CALLTAG_TEST_MONGO_URI to isolated MongoDB")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	ResetMemoryForTest()
	MongoClient = client
	MongoDB = client.Database("admin_audit_" + primitive.NewObjectID().Hex())
	MongoConnected = true
	t.Cleanup(func() {
		_ = MongoDB.Drop(context.Background())
		_ = client.Disconnect(context.Background())
		ResetMemoryForTest()
	})
	if err := EnsureAuditIndexes(ctx); err != nil {
		t.Fatal(err)
	}

	at := time.Date(2026, time.November, 28, 12, 0, 0, 0, time.UTC)
	oldest := primitive.NewObjectID()
	newest := primitive.NewObjectID()
	for _, record := range []model.AuditLog{
		{ID: oldest, Actor: "reviewer", Target: "case", Action: "NEEDS_INFO", CreatedAt: at},
		{ID: newest, Actor: "reviewer", Target: "case", Action: "REJECT", CreatedAt: at},
		{ID: primitive.NewObjectID(), Actor: "another", Target: "case", CreatedAt: at},
		{ID: primitive.NewObjectID(), Actor: "reviewer", Target: "case-other", CreatedAt: at},
		{ID: primitive.NewObjectID(), Actor: "reviewer", Target: "case", CreatedAt: at.Add(-time.Millisecond)},
		{ID: primitive.NewObjectID(), Actor: "reviewer", Target: "case", CreatedAt: at.Add(time.Millisecond)},
	} {
		if err := recordAudit(ctx, record); err != nil {
			t.Fatal(err)
		}
	}
	filter := AdminAuditFilter{Actor: "reviewer", Target: "case", From: at, To: at}
	page, next, err := ListAdminAuditPage(ctx, filter, 1)
	if err != nil || len(page) != 1 || page[0].ID != newest || next == "" {
		t.Fatalf("first page: %+v, next=%q, err=%v", page, next, err)
	}
	filter.Cursor = next
	page, next, err = ListAdminAuditPage(ctx, filter, 1)
	if err != nil || len(page) != 1 || page[0].ID != oldest || next != "" {
		t.Fatalf("second page: %+v, next=%q, err=%v", page, next, err)
	}
}
