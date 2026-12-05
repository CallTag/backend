package config

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/model"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// MaxSyncedContactsPerUser membatasi jumlah kontak aktif maksimal per akun kontributor.
const MaxSyncedContactsPerUser = 5000

var (
	memContactTags         = make(map[string]map[string]model.ContactTag) // contributor_id -> phone_e164 -> ContactTag
	memContactSuppressions = make(map[string]model.ContactTagSuppression)   // phone_e164 -> suppression
)

type preparedContactEntry struct {
	PhoneE164     string
	DisplayTag    string
	NormalizedTag string
}

func regexpQuoteMeta(s string) string {
	return regexp.QuoteMeta(strings.TrimSpace(s))
}

func ensureContactSyncIndexes(ctx context.Context) error {
	ctCol := MongoDB.Collection(ColContactTags)
	if _, err := ctCol.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "contributor_id", Value: 1}, {Key: "phone_e164", Value: 1}},
			Options: options.Index().SetUnique(true).SetName("idx_contact_tags_contrib_phone"),
		},
		{
			Keys:    bson.D{{Key: "phone_e164", Value: 1}, {Key: "hidden_by_moderation", Value: 1}, {Key: "normalized_tag", Value: 1}},
			Options: options.Index().SetName("idx_contact_tags_phone_active"),
		},
		{
			Keys:    bson.D{{Key: "contributor_id", Value: 1}, {Key: "sync_session_id", Value: 1}},
			Options: options.Index().SetName("idx_contact_tags_contrib_session"),
		},
	}); err != nil {
		return err
	}

	if _, err := MongoDB.Collection(ColContactTagSuppressions).Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "phone_e164", Value: 1}},
		Options: options.Index().SetUnique(true).SetName("idx_contact_tag_suppressions_phone"),
	}); err != nil {
		return err
	}
	return nil
}

// SyncUserContacts menyimpan batch tag kontak milik user secara idempoten tanpa duplikasi.
func SyncUserContacts(ctx context.Context, userID string, req model.ContactSyncRequest) (model.ContactSyncResponse, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return model.ContactSyncResponse{}, ErrUserInactive
	}
	sessionID := strings.TrimSpace(req.SyncSessionID)
	if sessionID == "" {
		sessionID = "default"
	}

	now := time.Now().UTC()
	deduped := make([]preparedContactEntry, 0, len(req.Contacts))
	indexByPhone := make(map[string]int, len(req.Contacts))
	skipped := 0

	for _, item := range req.Contacts {
		e164, display, norm, ok := helper.NormalizeContactTag(item.Phone, item.Label)
		if !ok {
			skipped++
			continue
		}
		if prevIdx, exists := indexByPhone[e164]; exists {
			deduped[prevIdx] = preparedContactEntry{PhoneE164: e164, DisplayTag: display, NormalizedTag: norm}
			// Intra-batch duplicate replaced; not counted as accepted twice.
			skipped++
			continue
		}
		indexByPhone[e164] = len(deduped)
		deduped = append(deduped, preparedContactEntry{PhoneE164: e164, DisplayTag: display, NormalizedTag: norm})
	}

	if MongoConnected && MongoDB != nil {
		ctCol := MongoDB.Collection(ColContactTags)
		uCol := MongoDB.Collection(ColUsers)

		existingSessionCount, err := ctCol.CountDocuments(ctx, bson.M{
			"contributor_id":  userID,
			"sync_session_id": sessionID,
		})
		if err != nil {
			return model.ContactSyncResponse{}, err
		}

		// Cek nomor yang sudah masuk pada sesi ini agar re-send idempoten tidak terhitung melebihi kuota sesi.
		existingInSession := make(map[string]bool)
		if len(deduped) > 0 {
			phones := make([]string, 0, len(deduped))
			for _, entry := range deduped {
				phones = append(phones, entry.PhoneE164)
			}
			cur, err := ctCol.Find(ctx, bson.M{
				"contributor_id":  userID,
				"phone_e164":      bson.M{"$in": phones},
			}, options.Find().SetProjection(bson.M{"phone_e164": 1, "normalized_tag": 1, "hidden_by_moderation": 1, "sync_session_id": 1}))
			if err != nil {
				return model.ContactSyncResponse{}, err
			}
			var existingDocs []model.ContactTag
			if err := cur.All(ctx, &existingDocs); err != nil {
				return model.ContactSyncResponse{}, err
			}
			existingMap := make(map[string]model.ContactTag, len(existingDocs))
			for _, doc := range existingDocs {
				existingMap[doc.PhoneE164] = doc
				if doc.SyncSessionID == sessionID {
					existingInSession[doc.PhoneE164] = true
				}
			}

			// Cek nomor yang sedang disuppress secara global agar dokumen baru ikut ditandai hidden.
			suppressedPhones := make(map[string]bool)
			sCur, err := MongoDB.Collection(ColContactTagSuppressions).Find(ctx, bson.M{"phone_e164": bson.M{"$in": phones}})
			if err == nil {
				var supDocs []model.ContactTagSuppression
				if sCur.All(ctx, &supDocs) == nil {
					for _, sd := range supDocs {
						suppressedPhones[sd.PhoneE164] = true
					}
				}
			}

			newInSessionCount := int(existingSessionCount)
			models := make([]mongo.WriteModel, 0, len(deduped))
			accepted := 0
			for _, entry := range deduped {
				if !existingInSession[entry.PhoneE164] && newInSessionCount >= MaxSyncedContactsPerUser {
					skipped++
					continue
				}
				if !existingInSession[entry.PhoneE164] {
					existingInSession[entry.PhoneE164] = true
					newInSessionCount++
				}
				prev, hasPrev := existingMap[entry.PhoneE164]
				hidden := suppressedPhones[entry.PhoneE164]
				if !hidden && hasPrev && prev.HiddenByModeration && prev.NormalizedTag == entry.NormalizedTag {
					hidden = true
				}
				filter := bson.M{"contributor_id": userID, "phone_e164": entry.PhoneE164}
				update := bson.M{
					"$set": bson.M{
						"display_tag":          entry.DisplayTag,
						"normalized_tag":       entry.NormalizedTag,
						"sync_session_id":      sessionID,
						"hidden_by_moderation": hidden,
						"updated_at":           now,
					},
					"$setOnInsert": bson.M{
						"contributor_id": userID,
						"phone_e164":     entry.PhoneE164,
						"created_at":     now,
					},
				}
				models = append(models, mongo.NewUpdateOneModel().SetFilter(filter).SetUpdate(update).SetUpsert(true))
				accepted++
			}
			if len(models) > 0 {
				if _, err := ctCol.BulkWrite(ctx, models, options.BulkWrite().SetOrdered(false)); err != nil {
					return model.ContactSyncResponse{}, err
				}
			}

			pruned := 0
			if req.IsFinalBatch && req.PruneRemoved && req.SyncSessionID != "" {
				delRes, err := ctCol.DeleteMany(ctx, bson.M{
					"contributor_id":  userID,
					"sync_session_id": bson.M{"$ne": sessionID},
				})
				if err != nil {
					return model.ContactSyncResponse{}, err
				}
				pruned = int(delRes.DeletedCount)
			}

			totalCount, err := ctCol.CountDocuments(ctx, bson.M{"contributor_id": userID})
			if err != nil {
				return model.ContactSyncResponse{}, err
			}
			if objID, err := primitive.ObjectIDFromHex(userID); err == nil {
				_, _ = uCol.UpdateOne(ctx, bson.M{"_id": objID}, bson.M{"$set": bson.M{
					"contact_sync_enabled": true,
					"contact_sync_count":   int(totalCount),
					"last_contact_sync_at": now,
					"updated_at":           now,
				}})
			}
			return model.ContactSyncResponse{
				Accepted:         accepted,
				Skipped:          skipped,
				Pruned:           pruned,
				TotalContributed: int(totalCount),
				LastSyncedAt:     now,
			}, nil
		}

		// Semua item di batch ter-skip (tetap lakukan prune jika batch final).
		pruned := 0
		if req.IsFinalBatch && req.PruneRemoved && req.SyncSessionID != "" {
			if delRes, err := ctCol.DeleteMany(ctx, bson.M{
				"contributor_id":  userID,
				"sync_session_id": bson.M{"$ne": sessionID},
			}); err == nil {
				pruned = int(delRes.DeletedCount)
			}
		}
		totalCount, err := ctCol.CountDocuments(ctx, bson.M{"contributor_id": userID})
		if err != nil {
			return model.ContactSyncResponse{}, err
		}
		if objID, err := primitive.ObjectIDFromHex(userID); err == nil {
			_, _ = uCol.UpdateOne(ctx, bson.M{"_id": objID}, bson.M{"$set": bson.M{
				"contact_sync_enabled": true,
				"contact_sync_count":   int(totalCount),
				"last_contact_sync_at": now,
				"updated_at":           now,
			}})
		}
		return model.ContactSyncResponse{
			Accepted:         0,
			Skipped:          skipped,
			Pruned:           pruned,
			TotalContributed: int(totalCount),
			LastSyncedAt:     now,
		}, nil
	}

	memMu.Lock()
	defer memMu.Unlock()

	userMap := memContactTags[userID]
	if userMap == nil {
		userMap = make(map[string]model.ContactTag)
		memContactTags[userID] = userMap
	}

	sessionCount := 0
	for _, doc := range userMap {
		if doc.SyncSessionID == sessionID {
			sessionCount++
		}
	}

	accepted := 0
	for _, entry := range deduped {
		prev, exists := userMap[entry.PhoneE164]
		inCurrentSession := exists && prev.SyncSessionID == sessionID
		if !inCurrentSession && sessionCount >= MaxSyncedContactsPerUser {
			skipped++
			continue
		}
		if !inCurrentSession {
			sessionCount++
		}
		hidden := false
		if _, suppressed := memContactSuppressions[entry.PhoneE164]; suppressed {
			hidden = true
		} else if exists && prev.HiddenByModeration && prev.NormalizedTag == entry.NormalizedTag {
			hidden = true
		}
		createdAt := now
		id := primitive.NewObjectID()
		if exists {
			createdAt = prev.CreatedAt
			if !prev.ID.IsZero() {
				id = prev.ID
			}
		}
		userMap[entry.PhoneE164] = model.ContactTag{
			ID:                 id,
			ContributorID:      userID,
			PhoneE164:          entry.PhoneE164,
			DisplayTag:         entry.DisplayTag,
			NormalizedTag:      entry.NormalizedTag,
			SyncSessionID:      sessionID,
			HiddenByModeration: hidden,
			CreatedAt:          createdAt,
			UpdatedAt:          now,
		}
		accepted++
	}

	pruned := 0
	if req.IsFinalBatch && req.PruneRemoved && req.SyncSessionID != "" {
		for phone, doc := range userMap {
			if doc.SyncSessionID != sessionID {
				delete(userMap, phone)
				pruned++
			}
		}
	}

	totalCount := len(userMap)
	tCopy := now
	for k, u := range memUsers {
		if u.ID.Hex() == userID {
			u.ContactSyncEnabled = true
			u.ContactSyncCount = totalCount
			u.LastContactSyncAt = &tCopy
			u.UpdatedAt = now
			memUsers[k] = u
			break
		}
	}

	return model.ContactSyncResponse{
		Accepted:         accepted,
		Skipped:          skipped,
		Pruned:           pruned,
		TotalContributed: totalCount,
		LastSyncedAt:     now,
	}, nil
}

// GetContactSyncStatus mengembalikan status sinkronisasi kontak milik user terautentikasi.
func GetContactSyncStatus(ctx context.Context, userID string) (model.ContactSyncStatusResponse, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return model.ContactSyncStatusResponse{}, ErrUserInactive
	}
	if MongoConnected && MongoDB != nil {
		objID, err := primitive.ObjectIDFromHex(userID)
		if err != nil {
			return model.ContactSyncStatusResponse{}, ErrNotFound
		}
		var u model.User
		if err := MongoDB.Collection(ColUsers).FindOne(ctx, bson.M{"_id": objID}).Decode(&u); err != nil {
			if errors.Is(err, mongo.ErrNoDocuments) {
				return model.ContactSyncStatusResponse{}, ErrNotFound
			}
			return model.ContactSyncStatusResponse{}, err
		}
		cnt, err := MongoDB.Collection(ColContactTags).CountDocuments(ctx, bson.M{"contributor_id": userID})
		if err != nil {
			return model.ContactSyncStatusResponse{}, err
		}
		return model.ContactSyncStatusResponse{
			Enabled:          u.ContactSyncEnabled,
			TotalContributed: int(cnt),
			LastSyncedAt:     u.LastContactSyncAt,
		}, nil
	}

	memMu.RLock()
	defer memMu.RUnlock()
	cnt := len(memContactTags[userID])
	for _, u := range memUsers {
		if u.ID.Hex() == userID {
			return model.ContactSyncStatusResponse{
				Enabled:          u.ContactSyncEnabled,
				TotalContributed: cnt,
				LastSyncedAt:     u.LastContactSyncAt,
			}, nil
		}
	}
	return model.ContactSyncStatusResponse{TotalContributed: cnt}, nil
}

// DeleteUserContacts menghapus seluruh kontribusi tag kontak milik user dan mereset status sinkronisasinya.
func DeleteUserContacts(ctx context.Context, userID string) (int64, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return 0, ErrUserInactive
	}
	now := time.Now().UTC()
	if MongoConnected && MongoDB != nil {
		res, err := MongoDB.Collection(ColContactTags).DeleteMany(ctx, bson.M{"contributor_id": userID})
		if err != nil {
			return 0, err
		}
		if objID, err := primitive.ObjectIDFromHex(userID); err == nil {
			_, _ = MongoDB.Collection(ColUsers).UpdateOne(ctx, bson.M{"_id": objID}, bson.M{
				"$set": bson.M{
					"contact_sync_enabled": false,
					"contact_sync_count":   0,
					"updated_at":           now,
				},
				"$unset": bson.M{"last_contact_sync_at": ""},
			})
		}
		return res.DeletedCount, nil
	}

	memMu.Lock()
	defer memMu.Unlock()
	return deleteUserContactsMemLocked(userID, now), nil
}

func deleteUserContactsMemLocked(userID string, now time.Time) int64 {
	deleted := int64(len(memContactTags[userID]))
	delete(memContactTags, userID)
	for k, u := range memUsers {
		if u.ID.Hex() == userID {
			u.ContactSyncEnabled = false
			u.ContactSyncCount = 0
			u.LastContactSyncAt = nil
			u.UpdatedAt = now
			memUsers[k] = u
			break
		}
	}
	return deleted
}

// AggregateContactTags mengagregasi tag kontak aktif (bukan yang disuppress/disembunyikan) per nomor telepon.
func AggregateContactTags(ctx context.Context, phoneE164 string, minSavers int) (tags []model.TagCount, activeContributors int, suppressed bool, err error) {
	phoneE164 = helper.NormalizePhoneID(phoneE164)
	if phoneE164 == "" {
		return []model.TagCount{}, 0, false, nil
	}
	if minSavers < 1 {
		minSavers = 1
	}

	var docs []model.ContactTag
	if MongoConnected && MongoDB != nil {
		err := MongoDB.Collection(ColContactTagSuppressions).FindOne(ctx, bson.M{"phone_e164": phoneE164}).Err()
		if err == nil {
			return []model.TagCount{}, 0, true, nil
		}
		if err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
			return nil, 0, false, err
		}

		cur, err := MongoDB.Collection(ColContactTags).Find(ctx, bson.M{
			"phone_e164":           phoneE164,
			"hidden_by_moderation": bson.M{"$ne": true},
		}, options.Find().SetProjection(bson.M{"display_tag": 1, "normalized_tag": 1}))
		if err != nil {
			return nil, 0, false, err
		}
		if err := cur.All(ctx, &docs); err != nil {
			return nil, 0, false, err
		}
	} else {
		memMu.RLock()
		if _, isSup := memContactSuppressions[phoneE164]; isSup {
			memMu.RUnlock()
			return []model.TagCount{}, 0, true, nil
		}
		for _, userMap := range memContactTags {
			if doc, ok := userMap[phoneE164]; ok && !doc.HiddenByModeration {
				docs = append(docs, doc)
			}
		}
		memMu.RUnlock()
	}

	if len(docs) == 0 {
		return []model.TagCount{}, 0, false, nil
	}

	type variantBucket struct {
		total  int
		casing map[string]int
	}
	grouped := make(map[string]*variantBucket)
	for _, doc := range docs {
		key := strings.TrimSpace(doc.NormalizedTag)
		display := strings.Join(strings.Fields(strings.TrimSpace(doc.DisplayTag)), " ")
		if key == "" {
			key = strings.ToLower(display)
		}
		if key == "" || display == "" {
			continue
		}
		b, exists := grouped[key]
		if !exists {
			b = &variantBucket{casing: make(map[string]int)}
			grouped[key] = b
		}
		b.total++
		b.casing[display]++
		activeContributors++
	}

	out := make([]model.TagCount, 0, len(grouped))
	for _, b := range grouped {
		if b.total < minSavers {
			continue
		}
		bestDisplay := ""
		bestFreq := -1
		for variant, freq := range b.casing {
			if freq > bestFreq || (freq == bestFreq && variant < bestDisplay) {
				bestDisplay = variant
				bestFreq = freq
			}
		}
		out = append(out, model.TagCount{Tag: bestDisplay, Count: b.total})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		li, lj := strings.ToLower(out[i].Tag), strings.ToLower(out[j].Tag)
		if li != lj {
			return li < lj
		}
		return out[i].Tag < out[j].Tag
	})
	if len(out) > 50 {
		out = out[:50]
	}
	return out, activeContributors, false, nil
}

// SuppressPhoneContactTags menyembunyikan seluruh tag kontak pada nomor dan mencegah pemunculan ulang saat sync berikutnya.
func SuppressPhoneContactTags(ctx context.Context, phoneE164, actorID, reason string) (int64, error) {
	phoneE164 = helper.NormalizePhoneID(phoneE164)
	if phoneE164 == "" {
		return 0, nil
	}
	now := time.Now().UTC()
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "moderasi kontak komunitas"
	}
	if MongoConnected && MongoDB != nil {
		res, err := MongoDB.Collection(ColContactTags).UpdateMany(
			ctx,
			bson.M{"phone_e164": phoneE164, "hidden_by_moderation": bson.M{"$ne": true}},
			bson.M{"$set": bson.M{"hidden_by_moderation": true, "updated_at": now}},
		)
		if err != nil {
			return 0, err
		}
		_, err = MongoDB.Collection(ColContactTagSuppressions).UpdateOne(
			ctx,
			bson.M{"phone_e164": phoneE164},
			bson.M{"$set": bson.M{"phone_e164": phoneE164, "reason": reason, "actor_id": actorID, "suppressed_at": now}},
			options.Update().SetUpsert(true),
		)
		if err != nil {
			return 0, err
		}
		return res.ModifiedCount, nil
	}

	memMu.Lock()
	defer memMu.Unlock()
	var modified int64
	for uid, userMap := range memContactTags {
		if doc, ok := userMap[phoneE164]; ok && !doc.HiddenByModeration {
			doc.HiddenByModeration = true
			doc.UpdatedAt = now
			userMap[phoneE164] = doc
			memContactTags[uid] = userMap
			modified++
		}
	}
	memContactSuppressions[phoneE164] = model.ContactTagSuppression{
		PhoneE164:    phoneE164,
		Reason:       reason,
		ActorID:      actorID,
		SuppressedAt: now,
	}
	return modified, nil
}

// UnsuppressPhoneContactTags membuka kembali kunci tag kontak komunitas pada nomor telepon.
func UnsuppressPhoneContactTags(ctx context.Context, phoneE164 string) (int64, error) {
	phoneE164 = helper.NormalizePhoneID(phoneE164)
	if phoneE164 == "" {
		return 0, nil
	}
	now := time.Now().UTC()
	if MongoConnected && MongoDB != nil {
		if _, err := MongoDB.Collection(ColContactTagSuppressions).DeleteOne(ctx, bson.M{"phone_e164": phoneE164}); err != nil {
			return 0, err
		}
		res, err := MongoDB.Collection(ColContactTags).UpdateMany(
			ctx,
			bson.M{"phone_e164": phoneE164, "hidden_by_moderation": true},
			bson.M{"$set": bson.M{"hidden_by_moderation": false, "updated_at": now}},
		)
		if err != nil {
			return 0, err
		}
		return res.ModifiedCount, nil
	}

	memMu.Lock()
	defer memMu.Unlock()
	delete(memContactSuppressions, phoneE164)
	var modified int64
	for uid, userMap := range memContactTags {
		if doc, ok := userMap[phoneE164]; ok && doc.HiddenByModeration {
			doc.HiddenByModeration = false
			doc.UpdatedAt = now
			userMap[phoneE164] = doc
			memContactTags[uid] = userMap
			modified++
		}
	}
	return modified, nil
}

// ListAdminContactOnlyNumbers mengembalikan daftar nomor yang memiliki tag kontak tanpa dokumen phone_tags.
func ListAdminContactOnlyNumbers(ctx context.Context, query, normalized string, existingPhones map[string]bool) ([]AdminNumberRow, error) {
	qLower := strings.ToLower(strings.TrimSpace(query))
	type phoneSummary struct {
		count      int
		suppressed bool
	}
	byPhone := make(map[string]*phoneSummary)

	if MongoConnected && MongoDB != nil {
		// Kumpulkan semua phone_e164 unik dari contact_tags dan contact_tag_suppressions (terbatas untuk tabel admin).
		filter := bson.M{}
		supFilter := bson.M{}
		if qLower != "" {
			alt := bson.A{
				bson.M{"phone_e164": primitive.Regex{Pattern: regexpQuoteMeta(query), Options: "i"}},
				bson.M{"display_tag": primitive.Regex{Pattern: regexpQuoteMeta(query), Options: "i"}},
			}
			supAlt := bson.A{
				bson.M{"phone_e164": primitive.Regex{Pattern: regexpQuoteMeta(query), Options: "i"}},
			}
			if normalized != "" && normalized != query {
				alt = append(alt, bson.M{"phone_e164": primitive.Regex{Pattern: regexpQuoteMeta(normalized)}})
				supAlt = append(supAlt, bson.M{"phone_e164": primitive.Regex{Pattern: regexpQuoteMeta(normalized)}})
			}
			filter["$or"] = alt
			supFilter["$or"] = supAlt
		}
		cur, err := MongoDB.Collection(ColContactTags).Find(ctx, filter, options.Find().SetLimit(500).SetProjection(bson.M{"phone_e164": 1}))
		if err != nil {
			return nil, err
		}
		var rows []struct {
			PhoneE164 string `bson:"phone_e164"`
		}
		if err := cur.All(ctx, &rows); err != nil {
			return nil, err
		}
		for _, r := range rows {
			if existingPhones[r.PhoneE164] {
				continue
			}
			if _, ok := byPhone[r.PhoneE164]; !ok {
				byPhone[r.PhoneE164] = &phoneSummary{}
			}
		}

		supCur, err := MongoDB.Collection(ColContactTagSuppressions).Find(ctx, supFilter, options.Find().SetLimit(500).SetProjection(bson.M{"phone_e164": 1}))
		if err != nil {
			return nil, err
		}
		var supRows []struct {
			PhoneE164 string `bson:"phone_e164"`
		}
		if err := supCur.All(ctx, &supRows); err != nil {
			return nil, err
		}
		for _, r := range supRows {
			if existingPhones[r.PhoneE164] {
				continue
			}
			if _, ok := byPhone[r.PhoneE164]; !ok {
				byPhone[r.PhoneE164] = &phoneSummary{suppressed: true}
			}
		}
	} else {
		memMu.RLock()
		for _, userMap := range memContactTags {
			for phone, doc := range userMap {
				if existingPhones[phone] {
					continue
				}
				if qLower != "" {
					match := strings.Contains(strings.ToLower(phone), qLower) ||
						strings.Contains(strings.ToLower(doc.DisplayTag), qLower) ||
						(normalized != "" && strings.Contains(phone, normalized))
					if !match {
						continue
					}
				}
				if _, ok := byPhone[phone]; !ok {
					byPhone[phone] = &phoneSummary{}
				}
			}
		}
		for phone := range memContactSuppressions {
			if existingPhones[phone] {
				continue
			}
			if qLower != "" {
				match := strings.Contains(strings.ToLower(phone), qLower) ||
					(normalized != "" && strings.Contains(phone, normalized))
				if !match {
					continue
				}
			}
			if _, ok := byPhone[phone]; !ok {
				byPhone[phone] = &phoneSummary{suppressed: true}
			}
		}
		memMu.RUnlock()
	}

	if len(byPhone) == 0 {
		return nil, nil
	}

	out := make([]AdminNumberRow, 0, len(byPhone))
	for phone := range byPhone {
		tags, cnt, sup, err := AggregateContactTags(ctx, phone, 1)
		if err != nil {
			continue
		}
		top := ""
		if len(tags) > 0 {
			top = tags[0].Tag
		} else if sup {
			top = "Tag kontak disembunyikan"
		}
		out = append(out, AdminNumberRow{
			Phone:                 phone,
			Reputation:            model.ReputationClean,
			Category:              "Tag Kontak Komunitas",
			Label:                 top,
			Tags:                  tags,
			ReportCount:           0,
			ContactTagCount:       cnt,
			ContactTagsSuppressed: sup,
		})
	}
	return out, nil
}

// exportContactTagsSummary membangun rekap tag kontak komunitas anonim per nomor (tanpa contributor_id atau PII pengguna).
func exportContactTagsSummary(ctx context.Context) ([]map[string]interface{}, error) {
	phoneSet := make(map[string]bool)
	if MongoConnected && MongoDB != nil {
		if vals, err := MongoDB.Collection(ColContactTags).Distinct(ctx, "phone_e164", bson.M{}); err != nil {
			return nil, err
		} else {
			for _, v := range vals {
				if p, ok := v.(string); ok && p != "" {
					phoneSet[p] = true
				}
			}
		}
		if supVals, err := MongoDB.Collection(ColContactTagSuppressions).Distinct(ctx, "phone_e164", bson.M{}); err == nil {
			for _, v := range supVals {
				if p, ok := v.(string); ok && p != "" {
					phoneSet[p] = true
				}
			}
		}
	} else {
		if IsProdEnv() {
			return nil, errors.New("MongoDB required")
		}
		memMu.RLock()
		for _, userMap := range memContactTags {
			for phone := range userMap {
				if phone != "" {
					phoneSet[phone] = true
				}
			}
		}
		for phone := range memContactSuppressions {
			if phone != "" {
				phoneSet[phone] = true
			}
		}
		memMu.RUnlock()
	}

	phones := make([]string, 0, len(phoneSet))
	for p := range phoneSet {
		phones = append(phones, p)
	}
	sort.Strings(phones)
	if len(phones) > 10000 {
		phones = phones[:10000]
	}

	out := make([]map[string]interface{}, 0, len(phones))
	for _, phone := range phones {
		tags, cnt, sup, err := AggregateContactTags(ctx, phone, 1)
		if err != nil {
			return nil, err
		}
		topTag := ""
		var topList []string
		if !sup && len(tags) > 0 {
			topTag = tags[0].Tag
			limit := min(5, len(tags))
			for _, t := range tags[:limit] {
				topList = append(topList, fmt.Sprintf("%s (%d)", t.Tag, t.Count))
			}
		}
		if sup {
			cnt = 0
		}
		out = append(out, map[string]interface{}{
			"phone_e164":  phone,
			"saver_count": cnt,
			"suppressed":  sup,
			"top_tag":     topTag,
			"top_tags":    strings.Join(topList, "; "),
		})
	}
	return out, nil
}

