package model

import (
	"go.mongodb.org/mongo-driver/bson/primitive"
	"time"
)

// AuditLog is append-only. Private document snapshots and authentication material
// are deliberately omitted: hashes permit comparison without exposing evidence.
type AuditLog struct {
	ID                 primitive.ObjectID `json:"id" bson:"_id"`
	Actor              string             `json:"actor" bson:"actor"`
	Action             string             `json:"action" bson:"action"`
	Target             string             `json:"target" bson:"target"`
	Reason             string             `json:"reason" bson:"reason"`
	VerificationSource string             `json:"verification_source,omitempty" bson:"verification_source,omitempty"`
	VerificationNotes  string             `json:"verification_notes,omitempty" bson:"verification_notes,omitempty"`
	BeforeHash         string             `json:"before_hash" bson:"before_hash"`
	AfterHash          string             `json:"after_hash" bson:"after_hash"`
	CreatedAt          time.Time          `json:"created_at" bson:"created_at"`
}

type AdminDecision struct {
	Actor              string               `json:"-" bson:"actor"`
	Action             string               `json:"-" bson:"action"`
	Reason             string               `json:"-" bson:"reason"`
	VerificationSource string               `json:"-" bson:"verification_source,omitempty"`
	VerificationNotes  string               `json:"-" bson:"verification_notes,omitempty"`
	Version            int                  `json:"-" bson:"version"`
	BeforeHash         string               `json:"-" bson:"before_hash"`
	ReportIDs          []primitive.ObjectID `json:"-" bson:"report_ids"`
	At                 time.Time            `json:"-" bson:"at"`
	Done               bool                 `json:"-" bson:"done"`
}

type AdminCaseSummary struct {
	QueueCount          int `json:"queue_count"`
	OverdueDisputes     int `json:"overdue_disputes"`
	OverdueReports      int `json:"overdue_reports"`
	Reports24h          int `json:"reports_24h"`
	TotalUsers          int `json:"total_users"`
	ContactSyncUsers    int `json:"contact_sync_users"`
	UniqueContactPhones int `json:"unique_contact_phones"`
	ActiveVerifiedCount int `json:"active_verified_count"`
}
type AdminCaseQueue struct {
	Items         []ModerationCase    `json:"items"`
	Total         int                 `json:"total"`
	Offset        int                 `json:"offset"`
	Limit         int                 `json:"limit"`
	Summary       AdminCaseSummary    `json:"summary"`
	RecentReports []AdminRecentReport `json:"recent_reports"`
}

// AdminRecentReport exposes only the fields needed by the staff report table.
type AdminRecentReport struct {
	ReviewCaseID string             `json:"review_case_id,omitempty" bson:"-"`
	ID           primitive.ObjectID `json:"id" bson:"_id"`
	PhoneE164    string             `json:"phone_e164" bson:"phone_e164"`
	CategoryCode CategoryCode       `json:"category_code" bson:"category_code"`
	CustomTag    string             `json:"custom_tag" bson:"custom_tag"`
	Status       string             `json:"status" bson:"status"`
	CreatedAt    time.Time          `json:"created_at" bson:"created_at"`
}
type AdminCaseDetail struct {
	Case    ModerationCase        `json:"case"`
	Phone   *PhoneTag             `json:"phone"`
	Reports []StaffReport         `json:"reports"`
	Audit   []AdminCaseAuditEvent `json:"audit"`
}

type AdminCaseAuditEvent struct {
	Action             string    `json:"action"`
	Reason             string    `json:"reason"`
	VerificationSource string    `json:"verification_source,omitempty"`
	VerificationNotes  string    `json:"verification_notes,omitempty"`
	CreatedAt          time.Time `json:"created_at"`
}
