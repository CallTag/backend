package config

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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

const ColAuditLogs = "audit_logs"

var memAdminAudit = map[primitive.ObjectID]model.AuditLog{}
var ErrInvalidAuditCursor = errors.New("invalid audit cursor")

type AdminAuditFilter struct {
	Actor  string
	Target string
	From   time.Time
	To     time.Time
	Cursor string
}

func auditHash(v interface{}) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func RecordAdminAudit(ctx context.Context, actor, action, target, reason string, before, after interface{}) error {
	a := model.AuditLog{ID: primitive.NewObjectID(), Actor: actor, Action: action, Target: target, Reason: helper.SanitizeCommentPII(reason), BeforeHash: auditHash(before), AfterHash: auditHash(after), CreatedAt: time.Now().UTC()}
	return recordAudit(ctx, a)
}
func recordAudit(ctx context.Context, a model.AuditLog) error {
	a.Reason = helper.SanitizeCommentPII(a.Reason)
	a.VerificationNotes = helper.SanitizeCommentPII(a.VerificationNotes)
	if strings.HasPrefix(a.Target, "+") {
		a.Target = helper.HashIdentity(a.Target)
	}
	if MongoConnected && MongoDB != nil {
		_, err := MongoDB.Collection(ColAuditLogs).InsertOne(ctx, a)
		if mongo.IsDuplicateKeyError(err) {
			return nil
		}
		return err
	}
	memMu.Lock()
	defer memMu.Unlock()
	memAdminAudit[a.ID] = a
	return nil
}
func ListAdminAudit(ctx context.Context, limit int) ([]model.AuditLog, error) {
	items, _, err := ListAdminAuditPage(ctx, AdminAuditFilter{}, limit)
	return items, err
}

func ListAdminAuditPage(ctx context.Context, filter AdminAuditFilter, limit int) ([]model.AuditLog, string, error) {
	if limit < 1 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	var cursor model.AuditLog
	if filter.Cursor != "" {
		at, id, _ := strings.Cut(filter.Cursor, ",")
		createdAt, timeErr := time.Parse(time.RFC3339Nano, at)
		oid, idErr := primitive.ObjectIDFromHex(id)
		if timeErr != nil || idErr != nil {
			return nil, "", ErrInvalidAuditCursor
		}
		cursor = model.AuditLog{ID: oid, CreatedAt: createdAt}
	}
	out, err := queryAdminAudit(ctx, filter, cursor, limit+1)
	if err != nil || len(out) <= limit {
		return out, "", err
	}
	last := out[limit-1]
	next := last.CreatedAt.Format(time.RFC3339Nano) + "," + last.ID.Hex()
	return out[:limit], next, nil
}

func ListAdminCaseAudit(ctx context.Context, caseID string) ([]model.AdminCaseAuditEvent, error) {
	out := []model.AdminCaseAuditEvent{}
	if caseID == "" {
		return out, nil
	}
	rows, err := queryAdminAudit(ctx, AdminAuditFilter{Target: caseID}, model.AuditLog{}, 0)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out = append(out, model.AdminCaseAuditEvent{
			Action: row.Action, Reason: row.Reason, CreatedAt: row.CreatedAt,
			VerificationSource: row.VerificationSource, VerificationNotes: row.VerificationNotes,
		})
	}
	return out, nil
}

func queryAdminAudit(ctx context.Context, filter AdminAuditFilter, cursor model.AuditLog, limit int) ([]model.AuditLog, error) {
	out := []model.AuditLog{}
	if MongoConnected && MongoDB != nil {
		query := bson.M{}
		if filter.Actor != "" {
			query["actor"] = filter.Actor
		}
		if filter.Target != "" {
			query["target"] = filter.Target
		}
		dates := bson.M{}
		if !filter.From.IsZero() {
			// BSON dates have millisecond precision. Round the lower bound up
			// so a fractional millisecond does not include an earlier entry.
			from := filter.From.Truncate(time.Millisecond)
			if from.Before(filter.From) {
				from = from.Add(time.Millisecond)
			}
			dates["$gte"] = from
		}
		if !filter.To.IsZero() {
			dates["$lte"] = filter.To
		}
		if len(dates) > 0 {
			query["created_at"] = dates
		}
		if filter.Cursor != "" {
			query["$or"] = bson.A{
				bson.M{"created_at": bson.M{"$lt": cursor.CreatedAt}},
				bson.M{"created_at": cursor.CreatedAt, "_id": bson.M{"$lt": cursor.ID}},
			}
		}
		order := bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}
		cur, err := MongoDB.Collection(ColAuditLogs).Find(ctx, query, options.Find().SetSort(order).SetLimit(int64(limit)))
		if err != nil {
			return nil, err
		}
		err = cur.All(ctx, &out)
		return out, err
	}
	memMu.RLock()
	for _, a := range memAdminAudit {
		if (filter.Actor != "" && a.Actor != filter.Actor) || (filter.Target != "" && a.Target != filter.Target) {
			continue
		}
		if (!filter.From.IsZero() && a.CreatedAt.Before(filter.From)) || (!filter.To.IsZero() && a.CreatedAt.After(filter.To)) {
			continue
		}
		if filter.Cursor != "" && !auditNewer(cursor, a) {
			continue
		}
		out = append(out, a)
	}
	memMu.RUnlock()
	sortAudit(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func auditNewer(a, b model.AuditLog) bool {
	if a.CreatedAt.Equal(b.CreatedAt) {
		return bytes.Compare(a.ID[:], b.ID[:]) > 0
	}
	return a.CreatedAt.After(b.CreatedAt)
}

func sortAudit(out []model.AuditLog) {
	sort.Slice(out, func(i, j int) bool { return auditNewer(out[i], out[j]) })
}

func EnsureAuditIndexes(ctx context.Context) error {
	if !MongoConnected || MongoDB == nil {
		return nil
	}
	_, err := MongoDB.Collection(ColAuditLogs).Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}},
		{Keys: bson.D{{Key: "target", Value: 1}, {Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}},
		{Keys: bson.D{{Key: "actor", Value: 1}, {Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}, Options: options.Index().SetName("idx_audit_actor_created")},
	})
	return err
}
