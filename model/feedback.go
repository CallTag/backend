package model

import (
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"
)

// Kategori feedback pengguna pada sistem hybrid (kuantitatif + kualitatif).
const (
	FeedbackCategoryEvaluation     = "EVALUATION"
	FeedbackCategoryFeatureRequest = "FEATURE_REQUEST"
	FeedbackCategoryUIUX           = "UI_UX"
	FeedbackCategoryBugReport      = "BUG_REPORT"
)

// Status tindak lanjut feedback di panel admin.
const (
	FeedbackStatusNew        = "NEW"
	FeedbackStatusReviewed   = "REVIEWED"
	FeedbackStatusFollowedUp = "FOLLOWED_UP"
)

// FeedbackRequest merepresentasikan payload POST /api/v1/feedback dari aplikasi seluler.
type FeedbackRequest struct {
	Category             string   `json:"category"`
	Rating               int      `json:"rating"`
	EaseOfUseScore       int      `json:"ease_of_use_score,omitempty"`
	TagUsefulnessScore   int      `json:"tag_usefulness_score,omitempty"`
	GuardUsefulnessScore int      `json:"guard_usefulness_score,omitempty"`
	FavoriteFeatures     []string `json:"favorite_features,omitempty"`
	Comment              string   `json:"comment,omitempty"`
	IsAnonymous          bool     `json:"is_anonymous,omitempty"`
	AppVersion           string   `json:"app_version,omitempty"`
	DeviceModel          string   `json:"device_model,omitempty"`
	AndroidVersion       string   `json:"android_version,omitempty"`
}

// UserFeedback menyimpan catatan feedback terstruktur & esai pengguna di MongoDB (ColUserFeedback).
type UserFeedback struct {
	ID                   primitive.ObjectID `bson:"_id,omitempty" json:"-"`
	FeedbackID           string             `bson:"feedback_id" json:"feedback_id"`
	SubmitterID          string             `bson:"submitter_id,omitempty" json:"-"`
	AuthorLabel          string             `bson:"author_label" json:"author_label"`
	IsAnonymous          bool               `bson:"is_anonymous" json:"is_anonymous"`
	Category             string             `bson:"category" json:"category"`
	Rating               int                `bson:"rating" json:"rating"`
	EaseOfUseScore       int                `bson:"ease_of_use_score,omitempty" json:"ease_of_use_score,omitempty"`
	TagUsefulnessScore   int                `bson:"tag_usefulness_score,omitempty" json:"tag_usefulness_score,omitempty"`
	GuardUsefulnessScore int                `bson:"guard_usefulness_score,omitempty" json:"guard_usefulness_score,omitempty"`
	FavoriteFeatures     []string           `bson:"favorite_features,omitempty" json:"favorite_features,omitempty"`
	Comment              string             `bson:"comment,omitempty" json:"comment"`
	AppVersion           string             `bson:"app_version,omitempty" json:"app_version,omitempty"`
	DeviceModel          string             `bson:"device_model,omitempty" json:"device_model,omitempty"`
	AndroidVersion       string             `bson:"android_version,omitempty" json:"android_version,omitempty"`
	Status               string             `bson:"status" json:"status"`
	AdminNote            string             `bson:"admin_note,omitempty" json:"admin_note,omitempty"`
	ReviewedBy           string             `bson:"reviewed_by,omitempty" json:"reviewed_by,omitempty"`
	ReviewedAt           *time.Time         `bson:"reviewed_at,omitempty" json:"reviewed_at,omitempty"`
	CreatedAt            time.Time          `bson:"created_at" json:"created_at"`
	UpdatedAt            time.Time          `bson:"updated_at" json:"updated_at"`
}

// FeedbackSubmitResponse adalah respons ringkas setelah pengiriman feedback berhasil.
type FeedbackSubmitResponse struct {
	FeedbackID  string    `json:"feedback_id"`
	Status      string    `json:"status"`
	Category    string    `json:"category"`
	Rating      int       `json:"rating"`
	AuthorLabel string    `json:"author_label"`
	CreatedAt   time.Time `json:"created_at"`
}

// FeedbackFeatureCount menyimpan frekuensi fitur favorit yang dipilih responden.
type FeedbackFeatureCount struct {
	Feature string `json:"feature"`
	Count   int    `json:"count"`
}

// FeedbackAdminSummary merangkum metrik agregat feedback untuk dashboard admin & laporan.
type FeedbackAdminSummary struct {
	TotalCount         int                    `json:"total_count"`
	NewCount           int                    `json:"new_count"`
	ReviewedCount      int                    `json:"reviewed_count"`
	FollowedUpCount    int                    `json:"followed_up_count"`
	AverageRating      float64                `json:"average_rating"`
	AvgEaseOfUse       float64                `json:"avg_ease_of_use"`
	AvgTagUsefulness   float64                `json:"avg_tag_usefulness"`
	AvgGuardUsefulness float64                `json:"avg_guard_usefulness"`
	CategoryCounts     map[string]int         `json:"category_counts"`
	RatingDistribution map[string]int         `json:"rating_distribution"`
	TopFeatures        []FeedbackFeatureCount `json:"top_features"`
}

// FeedbackAdminListResponse memuat ringkasan agregat dan daftar paginasi feedback untuk panel admin.
type FeedbackAdminListResponse struct {
	Summary FeedbackAdminSummary `json:"summary"`
	Items   []UserFeedback       `json:"items"`
	Total   int                  `json:"total"`
	Limit   int                  `json:"limit"`
	Offset  int                  `json:"offset"`
}

// FeedbackStatusUpdateRequest adalah payload PATCH /api/v1/admin/feedback/{id}.
type FeedbackStatusUpdateRequest struct {
	Status    string `json:"status"`
	AdminNote string `json:"admin_note"`
}

