package config

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/model"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// ErrInvalidFeedback dikembalikan saat input feedback pengguna atau pembaruan status tidak valid.
var ErrInvalidFeedback = errors.New("data feedback tidak valid")

var (
	memUserFeedback []model.UserFeedback

	allowedFeedbackCategories = map[string]string{
		model.FeedbackCategoryEvaluation:     "Evaluasi Umum",
		model.FeedbackCategoryFeatureRequest: "Permintaan Fitur",
		model.FeedbackCategoryUIUX:           "Masukan UI/UX",
		model.FeedbackCategoryBugReport:      "Laporan Bug",
	}

	allowedFeedbackFeatures = map[string]string{
		"CONTACT_TAGS":     "Identitas Tag Kontak Komunitas",
		"ANTI_UNSAVED_CALL": "Pelindung Nomor Tidak Dikenal",
		"FOCUS_MODE":       "Mode Fokus / Jam Sibuk",
		"PASTE_CHECK":      "Cek Nomor dari Clipboard",
		"EMERGENCY_CAMPUS": "Direktori Darurat & Nomor Resmi",
		"CALLER_ID":        "Overlay Caller ID Realtime",
	}

	allowedFeedbackStatuses = map[string]string{
		model.FeedbackStatusNew:        "Baru",
		model.FeedbackStatusReviewed:   "Sudah Ditinjau",
		model.FeedbackStatusFollowedUp: "Ditindaklanjuti",
	}
)

// FeedbackAdminFilter menyaring daftar feedback di panel admin.
type FeedbackAdminFilter struct {
	Category string
	Status   string
	Rating   int
	Query    string
	Limit    int
	Offset   int
}

func resetFeedbackMemoryLocked() {
	memUserFeedback = nil
}

func ensureFeedbackIndexes(ctx context.Context) error {
	if MongoDB == nil {
		return nil
	}
	_, err := MongoDB.Collection(ColUserFeedback).Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "feedback_id", Value: 1}},
			Options: options.Index().SetUnique(true).SetName("idx_feedback_id"),
		},
		{
			Keys:    bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}},
			Options: options.Index().SetName("idx_feedback_created"),
		},
		{
			Keys:    bson.D{{Key: "status", Value: 1}, {Key: "category", Value: 1}, {Key: "created_at", Value: -1}},
			Options: options.Index().SetName("idx_feedback_status_category"),
		},
		{
			Keys: bson.D{{Key: "submitter_id", Value: 1}},
			Options: options.Index().
				SetName("idx_feedback_submitter").
				SetPartialFilterExpression(bson.M{"submitter_id": bson.M{"$gt": ""}}),
		},
	})
	return err
}

func newFeedbackID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("fb_%d", time.Now().UTC().UnixNano())
	}
	return "fb_" + hex.EncodeToString(buf[:])
}

func truncateRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

// ValidateAndNormalizeFeedbackInput memvalidasi dan membersihkan input feedback hybrid sebelum disimpan.
func ValidateAndNormalizeFeedbackInput(req model.FeedbackRequest) (model.FeedbackRequest, error) {
	req.Category = strings.ToUpper(strings.TrimSpace(req.Category))
	if _, ok := allowedFeedbackCategories[req.Category]; !ok {
		return model.FeedbackRequest{}, fmt.Errorf("%w: kategori harus salah satu dari EVALUATION, FEATURE_REQUEST, UI_UX, atau BUG_REPORT", ErrInvalidFeedback)
	}
	if req.Rating < 1 || req.Rating > 5 {
		return model.FeedbackRequest{}, fmt.Errorf("%w: rating keseluruhan wajib bernilai 1 sampai 5", ErrInvalidFeedback)
	}
	for label, score := range map[string]int{
		"ease_of_use_score":      req.EaseOfUseScore,
		"tag_usefulness_score":   req.TagUsefulnessScore,
		"guard_usefulness_score": req.GuardUsefulnessScore,
	} {
		if score != 0 && (score < 1 || score > 5) {
			return model.FeedbackRequest{}, fmt.Errorf("%w: %s harus bernilai 1 sampai 5", ErrInvalidFeedback, label)
		}
	}

	if len(req.FavoriteFeatures) > 6 {
		return model.FeedbackRequest{}, fmt.Errorf("%w: maksimal 6 fitur favorit dapat dipilih", ErrInvalidFeedback)
	}
	seenFeatures := make(map[string]struct{}, len(req.FavoriteFeatures))
	cleanFeatures := make([]string, 0, len(req.FavoriteFeatures))
	for _, raw := range req.FavoriteFeatures {
		feat := strings.ToUpper(strings.TrimSpace(raw))
		if feat == "" {
			continue
		}
		if _, ok := allowedFeedbackFeatures[feat]; !ok {
			return model.FeedbackRequest{}, fmt.Errorf("%w: fitur favorit tidak dikenal (%s)", ErrInvalidFeedback, feat)
		}
		if _, dup := seenFeatures[feat]; dup {
			continue
		}
		seenFeatures[feat] = struct{}{}
		cleanFeatures = append(cleanFeatures, feat)
	}
	req.FavoriteFeatures = cleanFeatures

	trimmedComment := strings.TrimSpace(req.Comment)
	cleanComment := ""
	if trimmedComment != "" {
		cleanComment = helper.SanitizeCommentPII(trimmedComment)
	}
	if utf8.RuneCountInString(cleanComment) > 1500 {
		return model.FeedbackRequest{}, fmt.Errorf("%w: komentar feedback maksimal 1500 karakter", ErrInvalidFeedback)
	}
	req.Comment = cleanComment
	req.AppVersion = truncateRunes(req.AppVersion, 64)
	req.DeviceModel = truncateRunes(req.DeviceModel, 80)
	req.AndroidVersion = truncateRunes(req.AndroidVersion, 32)
	return req, nil
}

// CreateUserFeedback menyimpan entri feedback baru ke MongoDB atau penyimpanan memori.
func CreateUserFeedback(ctx context.Context, req model.FeedbackRequest, submitterID, authorLabel string) (model.UserFeedback, error) {
	norm, err := ValidateAndNormalizeFeedbackInput(req)
	if err != nil {
		return model.UserFeedback{}, err
	}

	label := truncateRunes(authorLabel, 64)
	if norm.IsAnonymous {
		label = "Anonim"
	} else if label == "" {
		label = "Pengguna Tamu"
	}

	now := time.Now().UTC()
	doc := model.UserFeedback{
		ID:                   primitive.NewObjectID(),
		FeedbackID:           newFeedbackID(),
		SubmitterID:          strings.TrimSpace(submitterID),
		AuthorLabel:          label,
		IsAnonymous:          norm.IsAnonymous,
		Category:             norm.Category,
		Rating:               norm.Rating,
		EaseOfUseScore:       norm.EaseOfUseScore,
		TagUsefulnessScore:   norm.TagUsefulnessScore,
		GuardUsefulnessScore: norm.GuardUsefulnessScore,
		FavoriteFeatures:     norm.FavoriteFeatures,
		Comment:              norm.Comment,
		AppVersion:           norm.AppVersion,
		DeviceModel:          norm.DeviceModel,
		AndroidVersion:       norm.AndroidVersion,
		Status:               model.FeedbackStatusNew,
		CreatedAt:            now,
		UpdatedAt:            now,
	}

	if MongoConnected && MongoDB != nil {
		if _, err := MongoDB.Collection(ColUserFeedback).InsertOne(ctx, doc); err != nil {
			return model.UserFeedback{}, err
		}
		return cloneFeedbackDoc(doc), nil
	}

	memMu.Lock()
	memUserFeedback = append(memUserFeedback, cloneFeedbackDoc(doc))
	memMu.Unlock()
	return cloneFeedbackDoc(doc), nil
}

func cloneFeedbackDoc(doc model.UserFeedback) model.UserFeedback {
	if doc.FavoriteFeatures != nil {
		cp := make([]string, len(doc.FavoriteFeatures))
		copy(cp, doc.FavoriteFeatures)
		doc.FavoriteFeatures = cp
	}
	if doc.ReviewedAt != nil {
		t := *doc.ReviewedAt
		doc.ReviewedAt = &t
	}
	return doc
}

func loadAllFeedbackSorted(ctx context.Context) ([]model.UserFeedback, error) {
	if MongoConnected && MongoDB != nil {
		cur, err := MongoDB.Collection(ColUserFeedback).Find(
			ctx,
			bson.M{},
			options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}),
		)
		if err != nil {
			return nil, err
		}
		defer cur.Close(ctx)
		var rows []model.UserFeedback
		if err := cur.All(ctx, &rows); err != nil {
			return nil, err
		}
		return rows, nil
	}

	memMu.Lock()
	rows := make([]model.UserFeedback, 0, len(memUserFeedback))
	for _, item := range memUserFeedback {
		rows = append(rows, cloneFeedbackDoc(item))
	}
	memMu.Unlock()
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].CreatedAt.Equal(rows[j].CreatedAt) {
			return rows[i].CreatedAt.After(rows[j].CreatedAt)
		}
		return rows[i].FeedbackID > rows[j].FeedbackID
	})
	return rows, nil
}

func filterFeedbackRows(rows []model.UserFeedback, filter FeedbackAdminFilter) ([]model.UserFeedback, error) {
	cat := strings.ToUpper(strings.TrimSpace(filter.Category))
	if cat != "" {
		if _, ok := allowedFeedbackCategories[cat]; !ok {
			return nil, fmt.Errorf("%w: filter kategori tidak valid", ErrInvalidFeedback)
		}
	}
	st := strings.ToUpper(strings.TrimSpace(filter.Status))
	if st != "" {
		if _, ok := allowedFeedbackStatuses[st]; !ok {
			return nil, fmt.Errorf("%w: filter status tidak valid", ErrInvalidFeedback)
		}
	}
	if filter.Rating != 0 && (filter.Rating < 1 || filter.Rating > 5) {
		return nil, fmt.Errorf("%w: filter rating harus 1 sampai 5", ErrInvalidFeedback)
	}

	q := strings.ToLower(strings.TrimSpace(filter.Query))
	matched := make([]model.UserFeedback, 0, len(rows))
	for _, row := range rows {
		if cat != "" && row.Category != cat {
			continue
		}
		if st != "" && row.Status != st {
			continue
		}
		if filter.Rating > 0 && row.Rating != filter.Rating {
			continue
		}
		if q != "" {
			haystack := strings.ToLower(strings.Join([]string{
				row.FeedbackID,
				row.AuthorLabel,
				row.Comment,
				row.AdminNote,
				row.DeviceModel,
				row.AppVersion,
			}, " "))
			if !strings.Contains(haystack, q) {
				continue
			}
		}
		matched = append(matched, row)
	}
	return matched, nil
}

func roundTwoDecimals(v float64) float64 {
	return math.Round(v*100) / 100
}

func computeFeedbackSummary(rows []model.UserFeedback) model.FeedbackAdminSummary {
	summary := model.FeedbackAdminSummary{
		CategoryCounts: map[string]int{
			model.FeedbackCategoryEvaluation:     0,
			model.FeedbackCategoryFeatureRequest: 0,
			model.FeedbackCategoryUIUX:           0,
			model.FeedbackCategoryBugReport:      0,
		},
		RatingDistribution: map[string]int{
			"1": 0, "2": 0, "3": 0, "4": 0, "5": 0,
		},
		TopFeatures: []model.FeedbackFeatureCount{},
	}

	var sumRating, sumEase, countEase, sumTag, countTag, sumGuard, countGuard int
	featureCounts := map[string]int{}

	for _, r := range rows {
		summary.TotalCount++
		switch r.Status {
		case model.FeedbackStatusReviewed:
			summary.ReviewedCount++
		case model.FeedbackStatusFollowedUp:
			summary.FollowedUpCount++
		default:
			summary.NewCount++
		}
		if _, ok := summary.CategoryCounts[r.Category]; ok {
			summary.CategoryCounts[r.Category]++
		}
		if r.Rating >= 1 && r.Rating <= 5 {
			sumRating += r.Rating
			summary.RatingDistribution[fmt.Sprintf("%d", r.Rating)]++
		}
		if r.EaseOfUseScore >= 1 && r.EaseOfUseScore <= 5 {
			sumEase += r.EaseOfUseScore
			countEase++
		}
		if r.TagUsefulnessScore >= 1 && r.TagUsefulnessScore <= 5 {
			sumTag += r.TagUsefulnessScore
			countTag++
		}
		if r.GuardUsefulnessScore >= 1 && r.GuardUsefulnessScore <= 5 {
			sumGuard += r.GuardUsefulnessScore
			countGuard++
		}
		for _, feat := range r.FavoriteFeatures {
			featureCounts[feat]++
		}
	}

	if summary.TotalCount > 0 {
		summary.AverageRating = roundTwoDecimals(float64(sumRating) / float64(summary.TotalCount))
	}
	if countEase > 0 {
		summary.AvgEaseOfUse = roundTwoDecimals(float64(sumEase) / float64(countEase))
	}
	if countTag > 0 {
		summary.AvgTagUsefulness = roundTwoDecimals(float64(sumTag) / float64(countTag))
	}
	if countGuard > 0 {
		summary.AvgGuardUsefulness = roundTwoDecimals(float64(sumGuard) / float64(countGuard))
	}

	for feat, count := range featureCounts {
		summary.TopFeatures = append(summary.TopFeatures, model.FeedbackFeatureCount{
			Feature: feat,
			Count:   count,
		})
	}
	sort.Slice(summary.TopFeatures, func(i, j int) bool {
		if summary.TopFeatures[i].Count != summary.TopFeatures[j].Count {
			return summary.TopFeatures[i].Count > summary.TopFeatures[j].Count
		}
		return summary.TopFeatures[i].Feature < summary.TopFeatures[j].Feature
	})
	return summary
}

// ListAdminFeedback mengambil ringkasan keseluruhan serta halaman data feedback yang tersaring.
func ListAdminFeedback(ctx context.Context, filter FeedbackAdminFilter) (model.FeedbackAdminListResponse, error) {
	allRows, err := loadAllFeedbackSorted(ctx)
	if err != nil {
		return model.FeedbackAdminListResponse{}, err
	}
	matched, err := filterFeedbackRows(allRows, filter)
	if err != nil {
		return model.FeedbackAdminListResponse{}, err
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	} else if limit > 200 {
		limit = 200
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	paged := []model.UserFeedback{}
	if offset < len(matched) {
		end := offset + limit
		if end > len(matched) {
			end = len(matched)
		}
		paged = append(paged, matched[offset:end]...)
	}

	return model.FeedbackAdminListResponse{
		Summary: computeFeedbackSummary(allRows),
		Items:   paged,
		Total:   len(matched),
		Limit:   limit,
		Offset:  offset,
	}, nil
}

// UpdateAdminFeedbackStatus memperbarui status tindak lanjut serta catatan moderator/admin.
func UpdateAdminFeedbackStatus(ctx context.Context, feedbackID, status, adminNote, reviewedBy string) (model.UserFeedback, error) {
	id := strings.TrimSpace(feedbackID)
	if id == "" {
		return model.UserFeedback{}, ErrNotFound
	}
	st := strings.ToUpper(strings.TrimSpace(status))
	if _, ok := allowedFeedbackStatuses[st]; !ok {
		return model.UserFeedback{}, fmt.Errorf("%w: status harus NEW, REVIEWED, atau FOLLOWED_UP", ErrInvalidFeedback)
	}
	cleanNote := truncateRunes(helper.SanitizeCommentPII(strings.TrimSpace(adminNote)), 500)
	reviewer := truncateRunes(strings.TrimSpace(reviewedBy), 64)
	now := time.Now().UTC()

	if MongoConnected && MongoDB != nil {
		setFields := bson.M{
			"status":      st,
			"admin_note":  cleanNote,
			"reviewed_by": reviewer,
			"reviewed_at": now,
			"updated_at":  now,
		}
		res, err := MongoDB.Collection(ColUserFeedback).UpdateOne(
			ctx,
			bson.M{"feedback_id": id},
			bson.M{"$set": setFields},
		)
		if err != nil {
			return model.UserFeedback{}, err
		}
		if res.MatchedCount == 0 {
			return model.UserFeedback{}, ErrNotFound
		}
		var out model.UserFeedback
		if err := MongoDB.Collection(ColUserFeedback).FindOne(ctx, bson.M{"feedback_id": id}).Decode(&out); err != nil {
			return model.UserFeedback{}, err
		}
		return cloneFeedbackDoc(out), nil
	}

	memMu.Lock()
	defer memMu.Unlock()
	for i := range memUserFeedback {
		if memUserFeedback[i].FeedbackID == id {
			t := now
			memUserFeedback[i].Status = st
			memUserFeedback[i].AdminNote = cleanNote
			memUserFeedback[i].ReviewedBy = reviewer
			memUserFeedback[i].ReviewedAt = &t
			memUserFeedback[i].UpdatedAt = now
			return cloneFeedbackDoc(memUserFeedback[i]), nil
		}
	}
	return model.UserFeedback{}, ErrNotFound
}

// AnonymizeUserFeedback menganonimkan kepemilikan feedback saat akun pengguna meminta penghapusan (UU PDP).
func AnonymizeUserFeedback(ctx context.Context, userID string) error {
	submitterKey := "user:" + strings.TrimSpace(userID)
	if strings.TrimSpace(userID) == "" {
		return nil
	}
	now := time.Now().UTC()
	anonID := anonymousReporterID(userID)

	if MongoConnected && MongoDB != nil {
		_, err := MongoDB.Collection(ColUserFeedback).UpdateMany(
			ctx,
			bson.M{"submitter_id": submitterKey},
			bson.M{
				"$set": bson.M{
					"submitter_id": anonID,
					"is_anonymous": true,
					"author_label": "Anonim",
					"updated_at":   now,
				},
			},
		)
		return err
	}

	memMu.Lock()
	defer memMu.Unlock()
	anonymizeFeedbackMemLocked(userID, now)
	return nil
}

func anonymizeFeedbackMemLocked(userID string, now time.Time) {
	submitterKey := "user:" + strings.TrimSpace(userID)
	anonID := anonymousReporterID(userID)
	for i := range memUserFeedback {
		if memUserFeedback[i].SubmitterID == submitterKey {
			memUserFeedback[i].SubmitterID = anonID
			memUserFeedback[i].IsAnonymous = true
			memUserFeedback[i].AuthorLabel = "Anonim"
			memUserFeedback[i].UpdatedAt = now
		}
	}
}

func exportUserFeedbackDataset(ctx context.Context) ([]map[string]interface{}, error) {
	rows, err := loadAllFeedbackSorted(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]interface{}, 0, len(rows))
	for _, r := range rows {
		reviewedAt := ""
		if r.ReviewedAt != nil {
			reviewedAt = r.ReviewedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, map[string]interface{}{
			"feedback_id":            r.FeedbackID,
			"created_at":             r.CreatedAt.UTC().Format(time.RFC3339),
			"author_label":           r.AuthorLabel,
			"is_anonymous":           r.IsAnonymous,
			"category":               r.Category,
			"rating":                 r.Rating,
			"ease_of_use_score":      r.EaseOfUseScore,
			"tag_usefulness_score":   r.TagUsefulnessScore,
			"guard_usefulness_score": r.GuardUsefulnessScore,
			"favorite_features":      strings.Join(r.FavoriteFeatures, "; "),
			"comment":                r.Comment,
			"app_version":            r.AppVersion,
			"device_model":           r.DeviceModel,
			"android_version":        r.AndroidVersion,
			"status":                 r.Status,
			"admin_note":             r.AdminNote,
			"reviewed_by":            r.ReviewedBy,
			"reviewed_at":            reviewedAt,
		})
	}
	return out, nil
}

func mdEscapeInline(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.TrimSpace(s)
}

// BuildFeedbackMarkdownReport menyusun dokumen laporan Markdown siap tempel untuk dokumentasi proyek.
func BuildFeedbackMarkdownReport(ctx context.Context, filter FeedbackAdminFilter) (string, error) {
	allRows, err := loadAllFeedbackSorted(ctx)
	if err != nil {
		return "", err
	}
	filtered, err := filterFeedbackRows(allRows, filter)
	if err != nil {
		return "", err
	}
	summary := computeFeedbackSummary(filtered)

	wib := time.FixedZone("WIB", 7*3600)
	nowStr := time.Now().In(wib).Format("2006-01-02 15:04 WIB")

	var b strings.Builder
	b.WriteString("# Laporan Evaluasi & Feedback Pengguna CallTag\n\n")
	fmt.Fprintf(&b, "- **Tanggal Dibuat:** %s\n", nowStr)
	fmt.Fprintf(&b, "- **Jumlah Data Tercakup:** %d masukan (dari total %d masukan tersimpan)\n", len(filtered), len(allRows))
	if filter.Category != "" || filter.Status != "" || filter.Rating > 0 || strings.TrimSpace(filter.Query) != "" {
		fmt.Fprintf(&b, "- **Filter Aktif:** kategori=`%s`, status=`%s`, rating=`%d`, pencarian=`%s`\n",
			strings.ToUpper(strings.TrimSpace(filter.Category)),
			strings.ToUpper(strings.TrimSpace(filter.Status)),
			filter.Rating,
			mdEscapeInline(filter.Query),
		)
	}
	b.WriteString("\n## 1. Ringkasan Kuantitatif (Skala Likert 1-5)\n\n")
	b.WriteString("| Metrik | Nilai |\n")
	b.WriteString("|---|---:|\n")
	fmt.Fprintf(&b, "| Total Responden | %d |\n", summary.TotalCount)
	fmt.Fprintf(&b, "| Rata-rata Kepuasan Umum | %.2f / 5.00 |\n", summary.AverageRating)
	fmt.Fprintf(&b, "| Skor Kemudahan Penggunaan | %.2f / 5.00 |\n", summary.AvgEaseOfUse)
	fmt.Fprintf(&b, "| Skor Kegunaan Tag Kontak | %.2f / 5.00 |\n", summary.AvgTagUsefulness)
	fmt.Fprintf(&b, "| Skor Kegunaan Anti-Spam/Guard | %.2f / 5.00 |\n", summary.AvgGuardUsefulness)
	fmt.Fprintf(&b, "| Status Baru / Ditinjau / Ditindaklanjuti | %d / %d / %d |\n", summary.NewCount, summary.ReviewedCount, summary.FollowedUpCount)

	b.WriteString("\n## 2. Distribusi Rating Bintang\n\n")
	b.WriteString("| Rating | Jumlah | Persentase |\n")
	b.WriteString("|---|---:|---:|\n")
	for star := 5; star >= 1; star-- {
		cnt := summary.RatingDistribution[fmt.Sprintf("%d", star)]
		pct := 0.0
		if summary.TotalCount > 0 {
			pct = float64(cnt) * 100 / float64(summary.TotalCount)
		}
		fmt.Fprintf(&b, "| %d Bintang | %d | %.1f%% |\n", star, cnt, pct)
	}

	b.WriteString("\n## 3. Sebaran Kategori Masukan\n\n")
	b.WriteString("| Kategori | Kode | Jumlah |\n")
	b.WriteString("|---|---|---:|\n")
	for _, code := range []string{
		model.FeedbackCategoryEvaluation,
		model.FeedbackCategoryFeatureRequest,
		model.FeedbackCategoryUIUX,
		model.FeedbackCategoryBugReport,
	} {
		fmt.Fprintf(&b, "| %s | `%s` | %d |\n", allowedFeedbackCategories[code], code, summary.CategoryCounts[code])
	}

	b.WriteString("\n## 4. Fitur Paling Bermanfaat Menurut Responden\n\n")
	if len(summary.TopFeatures) == 0 {
		b.WriteString("_Belum ada fitur favorit yang dipilih pada kumpulan data ini._\n")
	} else {
		b.WriteString("| Fitur | Kode | Pemilih |\n")
		b.WriteString("|---|---|---:|\n")
		for _, item := range summary.TopFeatures {
			label := allowedFeedbackFeatures[item.Feature]
			if label == "" {
				label = item.Feature
			}
			fmt.Fprintf(&b, "| %s | `%s` | %d |\n", label, item.Feature, item.Count)
		}
	}

	b.WriteString("\n## 5. Daftar Masukan Kualitatif (Esai) & Tindak Lanjut\n\n")
	if len(filtered) == 0 {
		b.WriteString("_Belum ada masukan pengguna untuk ditampilkan._\n")
	} else {
		for idx, item := range filtered {
			catLabel := allowedFeedbackCategories[item.Category]
			if catLabel == "" {
				catLabel = item.Category
			}
			stLabel := allowedFeedbackStatuses[item.Status]
			if stLabel == "" {
				stLabel = item.Status
			}
			fmt.Fprintf(&b, "### %d. [%s] %d/5 ★ — %s (%s)\n", idx+1, catLabel, item.Rating, mdEscapeInline(item.AuthorLabel), item.CreatedAt.In(wib).Format("2006-01-02 15:04 WIB"))
			fmt.Fprintf(&b, "- **ID:** `%s` | **Status:** `%s` (%s)\n", item.FeedbackID, item.Status, stLabel)
			if item.EaseOfUseScore > 0 || item.TagUsefulnessScore > 0 || item.GuardUsefulnessScore > 0 {
				fmt.Fprintf(&b, "- **Sub-skor (1-5):** Kemudahan=%d, Tag Kontak=%d, Pelindung Panggilan=%d\n",
					item.EaseOfUseScore, item.TagUsefulnessScore, item.GuardUsefulnessScore)
			}
			if len(item.FavoriteFeatures) > 0 {
				fmt.Fprintf(&b, "- **Fitur Favorit:** %s\n", strings.Join(item.FavoriteFeatures, ", "))
			}
			if item.AppVersion != "" || item.DeviceModel != "" || item.AndroidVersion != "" {
				fmt.Fprintf(&b, "- **Lingkungan Perangkat:** CallTag %s | %s | Android %s\n",
					mdEscapeInline(item.AppVersion), mdEscapeInline(item.DeviceModel), mdEscapeInline(item.AndroidVersion))
			}
			if strings.TrimSpace(item.Comment) == "" {
				b.WriteString("\n_Tidak ada komentar tambahan (hanya penilaian terstruktur)._\n\n")
			} else {
				fmt.Fprintf(&b, "\n> %s\n\n", strings.ReplaceAll(strings.TrimSpace(item.Comment), "\n", "\n> "))
			}
			if strings.TrimSpace(item.AdminNote) != "" {
				fmt.Fprintf(&b, "- **Catatan Tindak Lanjut (%s):** %s\n\n", mdEscapeInline(item.ReviewedBy), mdEscapeInline(item.AdminNote))
			}
		}
	}
	return b.String(), nil
}

