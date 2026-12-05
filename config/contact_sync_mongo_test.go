package config

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/CallTag/backend/model"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func TestContactSyncMongoLifecycleAndUniqueIndex(t *testing.T) {
	uri := os.Getenv("CALLTAG_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("set CALLTAG_TEST_MONGO_URI to isolated MongoDB")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Disconnect(context.Background())

	ResetMemoryForTest()
	MongoClient = client
	MongoDB = client.Database("calltag_v2_contact_sync_test")
	MongoConnected = true
	defer func() { _ = MongoDB.Drop(context.Background()); ResetMemoryForTest() }()

	if err := EnsureIndexesAndSeed(ctx); err != nil {
		t.Fatalf("EnsureIndexesAndSeed failed: %v", err)
	}

	u1 := primitive.NewObjectID()
	u2 := primitive.NewObjectID()
	now := time.Now().UTC()
	_, err = MongoDB.Collection(ColUsers).InsertMany(ctx, []interface{}{
		model.User{ID: u1, DisplayName: "User 1", Role: "USER", Status: "ACTIVE", CreatedAt: now, UpdatedAt: now},
		model.User{ID: u2, DisplayName: "User 2", Role: "USER", Status: "ACTIVE", CreatedAt: now, UpdatedAt: now},
	})
	if err != nil {
		t.Fatal(err)
	}

	res1, err := SyncUserContacts(ctx, u1.Hex(), model.ContactSyncRequest{
		SyncSessionID: "m-sess-1",
		IsFinalBatch:  true,
		PruneRemoved:  true,
		Contacts: []model.ContactSyncItem{
			{Phone: "081200001122", Label: "Warung Pak Joko"},
			{Phone: "081200003344", Label: "Kontak Lama"},
		},
	})
	if err != nil || res1.TotalContributed != 2 {
		t.Fatalf("mongo sync u1 failed: %+v err=%v", res1, err)
	}

	// Pastikan unique index (contributor_id, phone_e164) aktif di MongoDB
	_, dupErr := MongoDB.Collection(ColContactTags).InsertOne(ctx, model.ContactTag{
		ContributorID: u1.Hex(),
		PhoneE164:     "+6281200001122",
		DisplayTag:    "Duplikat",
		NormalizedTag: "duplikat",
		CreatedAt:     now,
		UpdatedAt:     now,
	})
	if dupErr == nil {
		t.Fatal("expected Mongo unique index error on duplicate (contributor_id, phone_e164)")
	}

	// Re-sync tanpa 081200003344 harus meng-prune dokumen lama
	resPrune, err := SyncUserContacts(ctx, u1.Hex(), model.ContactSyncRequest{
		SyncSessionID: "m-sess-2",
		IsFinalBatch:  true,
		PruneRemoved:  true,
		Contacts: []model.ContactSyncItem{
			{Phone: "+6281200001122", Label: "Warung  Pak Joko"},
		},
	})
	if err != nil || resPrune.Pruned != 1 || resPrune.TotalContributed != 1 {
		t.Fatalf("expected prune=1 total=1, got %+v err=%v", resPrune, err)
	}

	// User 2 menyimpan nomor yang sama dengan huruf kecil -> teragregasi Count=2
	if _, err := SyncUserContacts(ctx, u2.Hex(), model.ContactSyncRequest{
		SyncSessionID: "m-u2-1",
		IsFinalBatch:  true,
		PruneRemoved:  true,
		Contacts: []model.ContactSyncItem{
			{Phone: "081200001122", Label: "warung pak joko"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	tags, contributors, suppressed, err := AggregateContactTags(ctx, "+6281200001122", 1)
	if err != nil || suppressed || contributors != 2 || len(tags) != 1 || tags[0].Count != 2 {
		t.Fatalf("unexpected aggregate result: tags=%+v contributors=%d sup=%v err=%v", tags, contributors, suppressed, err)
	}

	// Suppress lalu Unsuppress di MongoDB harus konsisten + muncul di ListAdminNumbersFiltered
	if _, err := SuppressPhoneContactTags(ctx, "+6281200001122", "admin:test", "uji kunci"); err != nil {
		t.Fatalf("SuppressPhoneContactTags mongo failed: %v", err)
	}
	supPage, err := ListAdminNumbersFiltered(ctx, "", "", "SUPPRESSED", 0)
	if err != nil || len(supPage.Items) != 1 || supPage.Items[0].Phone != "+6281200001122" || !supPage.Items[0].ContactTagsSuppressed {
		t.Fatalf("expected suppressed number in ListAdminNumbersFiltered, got %+v err=%v", supPage, err)
	}
	if _, err := UnsuppressPhoneContactTags(ctx, "+6281200001122"); err != nil {
		t.Fatalf("UnsuppressPhoneContactTags mongo failed: %v", err)
	}
	hasPage, err := ListAdminNumbersFiltered(ctx, "", "", "HAS_CONTACT_TAGS", 0)
	if err != nil || len(hasPage.Items) != 1 || hasPage.Items[0].ContactTagCount != 2 {
		t.Fatalf("expected unsuppressed number with count 2 in HAS_CONTACT_TAGS filter, got %+v err=%v", hasPage, err)
	}

	// Summary & Export MongoDB harus menghitung metrik komunitas & ekspor anonim
	qMongo, err := ListAdminCasesPage(ctx, AdminCaseFilter{Status: "ACTIVE", Limit: 25})
	if err != nil {
		t.Fatalf("ListAdminCasesPage mongo failed: %v", err)
	}
	if qMongo.Summary.TotalUsers != 2 || qMongo.Summary.ContactSyncUsers != 2 || qMongo.Summary.UniqueContactPhones != 1 || qMongo.Summary.ActiveVerifiedCount == 0 {
		t.Fatalf("unexpected mongo community metrics: %+v", qMongo.Summary)
	}
	expMongo, err := ExportAdminDataset(ctx, "contact_tags_summary")
	if err != nil || len(expMongo) != 1 || expMongo[0]["phone_e164"] != "+6281200001122" {
		t.Fatalf("unexpected mongo contact_tags_summary export: %+v err=%v", expMongo, err)
	}

	// Hapus akun u1 via UU PDP -> dokumen contact_tags milik u1 langsung terhapus
	if err := RequestAccountDeletion(ctx, u1.Hex(), 0); err != nil {
		t.Fatalf("RequestAccountDeletion failed: %v", err)
	}
	cntU1, err := MongoDB.Collection(ColContactTags).CountDocuments(ctx, bson.M{"contributor_id": u1.Hex()})
	if err != nil || cntU1 != 0 {
		t.Fatalf("expected u1 contact_tags removed on RequestAccountDeletion, got %d err=%v", cntU1, err)
	}
}

