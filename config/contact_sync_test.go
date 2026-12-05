package config

import (
	"context"
	"testing"
	"time"

	"github.com/CallTag/backend/model"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

func seedTestUser(id primitive.ObjectID) {
	memMu.Lock()
	defer memMu.Unlock()
	now := time.Now().UTC()
	memUsers["user:"+id.Hex()] = model.User{
		ID:          id,
		DisplayName: "Mahasiswa Uji",
		Role:        "USER",
		Status:      "ACTIVE",
		TrustWeight: 1.0,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
}

func TestContactSyncDeduplicationPruningAndSuppressionMemory(t *testing.T) {
	ResetMemoryForTest()
	ctx := context.Background()

	u1 := primitive.NewObjectID()
	u2 := primitive.NewObjectID()
	seedTestUser(u1)
	seedTestUser(u2)

	// 1. Sync berulang oleh contributor yang sama (plus duplikat nomor dalam batch & beda format 08xx/+62)
	res1, err := SyncUserContacts(ctx, u1.Hex(), model.ContactSyncRequest{
		SyncSessionID: "sess-1",
		IsFinalBatch:  true,
		PruneRemoved:  true,
		Contacts: []model.ContactSyncItem{
			{Phone: "0812-3456-7890", Label: "Budi TI 5A"},
			{Phone: "+6281234567890", Label: "Budi TI  5A"},
			{Phone: "112", Label: "Darurat"},
			{Phone: "081399887766", Label: "Siti Bendahara"},
		},
	})
	if err != nil {
		t.Fatalf("sync u1 failed: %v", err)
	}
	if res1.Accepted != 2 || res1.TotalContributed != 2 {
		t.Fatalf("unexpected sync result: %+v", res1)
	}

	// Re-sync dengan nama diperbarui untuk nomor yang sama
	res2, err := SyncUserContacts(ctx, u1.Hex(), model.ContactSyncRequest{
		SyncSessionID: "sess-2",
		IsFinalBatch:  true,
		PruneRemoved:  true,
		Contacts: []model.ContactSyncItem{
			{Phone: "081234567890", Label: "Budi Ketua Kelas"},
		},
	})
	if err != nil {
		t.Fatalf("resync u1 failed: %v", err)
	}
	if res2.Pruned != 1 || res2.TotalContributed != 1 {
		t.Fatalf("expected 081399887766 pruned and total 1, got %+v", res2)
	}

	// 2. Contributor kedua menyimpan dengan kapitalisasi berbeda -> teragregasi jadi 1 tag
	_, err = SyncUserContacts(ctx, u2.Hex(), model.ContactSyncRequest{
		SyncSessionID: "sess-u2",
		IsFinalBatch:  true,
		PruneRemoved:  true,
		Contacts: []model.ContactSyncItem{
			{Phone: "+6281234567890", Label: "budi  ketua kelas"},
		},
	})
	if err != nil {
		t.Fatalf("sync u2 failed: %v", err)
	}

	tags, contributors, suppressed, err := AggregateContactTags(ctx, "+6281234567890", 1)
	if err != nil || suppressed {
		t.Fatalf("aggregate failed: err=%v suppressed=%v", err, suppressed)
	}
	if contributors != 2 || len(tags) != 1 || tags[0].Count != 2 {
		t.Fatalf("expected 1 deduplicated tag with count 2 and 2 contributors, got tags=%+v contributors=%d", tags, contributors)
	}

	// 3. Suppression (DISPUTE -> ACCEPT atau CLEAR_CONTACT_TAGS) menutup seluruh tag dan mencegah sync baru muncul lagi
	if _, err := SuppressPhoneContactTags(ctx, "+6281234567890", "admin:1", "pemilik keberatan"); err != nil {
		t.Fatalf("suppress failed: %v", err)
	}
	u3 := primitive.NewObjectID()
	seedTestUser(u3)
	_, err = SyncUserContacts(ctx, u3.Hex(), model.ContactSyncRequest{
		SyncSessionID: "sess-u3",
		IsFinalBatch:  true,
		PruneRemoved:  true,
		Contacts: []model.ContactSyncItem{
			{Phone: "+6281234567890", Label: "Nama Baru Setelah Sanggah"},
		},
	})
	if err != nil {
		t.Fatalf("sync u3 failed: %v", err)
	}
	tagsAfterSup, _, supFlag, err := AggregateContactTags(ctx, "+6281234567890", 1)
	if err != nil || !supFlag || len(tagsAfterSup) != 0 {
		t.Fatalf("expected suppressed number to expose 0 tags, got sup=%v tags=%+v", supFlag, tagsAfterSup)
	}

	// 3b. UnsuppressPhoneContactTags membuka kunci dan memulihkan tag aktif (termasuk sinkronisasi terbaru)
	if _, err := UnsuppressPhoneContactTags(ctx, "+6281234567890"); err != nil {
		t.Fatalf("unsuppress failed: %v", err)
	}
	tagsAfterUnsup, contributorsUnsup, supFlagAfter, err := AggregateContactTags(ctx, "+6281234567890", 1)
	if err != nil || supFlagAfter || contributorsUnsup == 0 || len(tagsAfterUnsup) == 0 {
		t.Fatalf("expected unsuppressed number to expose tags again, got sup=%v contributors=%d tags=%+v err=%v", supFlagAfter, contributorsUnsup, tagsAfterUnsup, err)
	}

	// 3c. Admin summary metrics dan export contact_tags_summary bebas PII
	qMetrics, err := ListAdminCasesPage(ctx, AdminCaseFilter{Status: "ACTIVE", Limit: 25})
	if err != nil {
		t.Fatalf("ListAdminCasesPage failed: %v", err)
	}
	if qMetrics.Summary.TotalUsers != 3 || qMetrics.Summary.ContactSyncUsers != 3 || qMetrics.Summary.UniqueContactPhones != 1 {
		t.Fatalf("unexpected admin community summary metrics: %+v", qMetrics.Summary)
	}
	exported, err := ExportAdminDataset(ctx, "contact_tags_summary")
	if err != nil || len(exported) != 1 || exported[0]["phone_e164"] != "+6281234567890" {
		t.Fatalf("unexpected contact_tags_summary export: %+v err=%v", exported, err)
	}
	if _, leaksContributor := exported[0]["contributor_id"]; leaksContributor {
		t.Fatalf("export leaked contributor_id: %+v", exported[0])
	}

	// 4. DeleteUserContacts & RequestAccountDeletion menghapus kontribusi user
	deleted, err := DeleteUserContacts(ctx, u2.Hex())
	if err != nil || deleted != 1 {
		t.Fatalf("expected DeleteUserContacts to delete 1 doc for u2, got deleted=%d err=%v", deleted, err)
	}
	if err := RequestAccountDeletion(ctx, u1.Hex(), 0); err != nil {
		t.Fatalf("RequestAccountDeletion u1 failed: %v", err)
	}
	status1, _ := GetContactSyncStatus(ctx, u1.Hex())
	if status1.TotalContributed != 0 || status1.Enabled {
		t.Fatalf("expected u1 contact sync cleared on account deletion, got %+v", status1)
	}
}

