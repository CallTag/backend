package config

import (
	"context"
	"errors"
	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/model"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var ErrCaseConflict = errors.New("case version conflict")
var ErrInvalidDecision = errors.New("invalid moderation decision")
var ErrInvalidVerification = errors.New("invalid danger verification")
var moderationMu sync.Mutex

func ResetModerationMemoryLocked() { memAdminAudit = map[primitive.ObjectID]model.AuditLog{} }
func EnsureModerationIndexes(ctx context.Context) error {
	if !MongoConnected || MongoDB == nil {
		return nil
	}
	_, err := MongoDB.Collection(ColModerationCases).Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "status", Value: 1}, {Key: "type", Value: 1}, {Key: "submitted_at", Value: 1}}})
	return err
}
func adminCase(ctx context.Context, id string) (*model.ModerationCase, error) {
	if MongoConnected && MongoDB != nil {
		var c model.ModerationCase
		f := bson.M{"dispute_id": id}
		if oid, e := primitive.ObjectIDFromHex(id); e == nil {
			f = bson.M{"$or": bson.A{f, bson.M{"_id": oid}}}
		}
		err := MongoDB.Collection(ColModerationCases).FindOne(ctx, f).Decode(&c)
		if errors.Is(err, mongo.ErrNoDocuments) {
			err = ErrNotFound
		}
		c.DangerReview = c.SubmitterID == "system:scoring_gate"
		return &c, err
	}
	memMu.RLock()
	defer memMu.RUnlock()
	for _, c := range memModerationCases {
		if c.DisputeID == id || c.ID.Hex() == id {
			c.DangerReview = c.SubmitterID == "system:scoring_gate"
			return &c, nil
		}
	}
	return nil, ErrNotFound
}
func GetAdminCase(ctx context.Context, id string) (model.AdminCaseDetail, error) {
	c, err := adminCase(ctx, id)
	if err != nil {
		return model.AdminCaseDetail{}, err
	}
	c.DeadlineAt = caseDeadline(*c)
	p, reps, err := GetAdminPhone(ctx, c.PhoneE164)
	return model.AdminCaseDetail{Case: *c, Phone: p, Reports: staffCaseReports(reps)}, err
}
func openCase(s string) bool {
	return s == "OPEN" || s == "UNDER_REVIEW" || s == "NEEDS_INFO" || s == "PROCESSING"
}
func caseDeadline(c model.ModerationCase) *time.Time {
	if c.SubmittedAt.IsZero() {
		return nil
	}
	var target time.Duration
	switch c.Type {
	case "DISPUTE":
		target = 7 * 24 * time.Hour
	case "REPORT_REVIEW":
		target = 3 * 24 * time.Hour
	default:
		return nil
	}
	deadline := c.SubmittedAt.Add(target)
	return &deadline
}

type AdminCaseFilter struct {
	Status, Type, Query string
	Limit, Offset       int
	Overdue             bool
}

func ListAdminCases(ctx context.Context, status, kind, query string, limit int) (model.AdminCaseQueue, error) {
	return ListAdminCasesPage(ctx, AdminCaseFilter{Status: status, Type: kind, Query: query, Limit: limit})
}

func ListAdminCasesPage(ctx context.Context, filter AdminCaseFilter) (model.AdminCaseQueue, error) {
	out := model.AdminCaseQueue{
		Items:         []model.ModerationCase{},
		RecentReports: []model.AdminRecentReport{},
		Offset:        max(0, filter.Offset),
		Limit:         min(500, filter.Limit),
	}
	if out.Limit < 1 {
		out.Limit = 100
	}
	all := []model.ModerationCase{}
	now := time.Now().UTC()
	cutoff := now.Add(-24 * time.Hour)
	const recentReportLimit = 100
	if MongoConnected && MongoDB != nil {
		cur, err := MongoDB.Collection(ColModerationCases).Find(ctx, bson.M{})
		if err != nil {
			return out, err
		}
		defer cur.Close(ctx)
		if err = cur.All(ctx, &all); err != nil {
			return out, err
		}
		recentFilter := bson.M{"created_at": bson.M{"$gte": cutoff}}
		n, err := MongoDB.Collection(ColSpamReports).CountDocuments(ctx, recentFilter)
		if err != nil {
			return out, err
		}
		out.Summary.Reports24h = int(n)
		reports, err := MongoDB.Collection(ColSpamReports).Find(ctx, recentFilter, options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}).SetLimit(recentReportLimit).SetProjection(reportWithoutEvidenceJPEG))
		if err != nil {
			return out, err
		}
		defer reports.Close(ctx)
		if err = reports.All(ctx, &out.RecentReports); err != nil {
			return out, err
		}
	} else {
		memMu.RLock()
		for _, c := range memModerationCases {
			all = append(all, c)
		}
		for _, reps := range memSpamReports {
			for _, r := range reps {
				if !r.CreatedAt.Before(cutoff) {
					out.Summary.Reports24h++
					out.RecentReports = append(out.RecentReports, model.AdminRecentReport{ID: r.ID, PhoneE164: r.PhoneE164, CategoryCode: r.CategoryCode, CustomTag: r.CustomTag, Status: r.Status, CreatedAt: r.CreatedAt})
				}
			}
		}
		memMu.RUnlock()
		sort.Slice(out.RecentReports, func(i, j int) bool {
			if out.RecentReports[i].CreatedAt.Equal(out.RecentReports[j].CreatedAt) {
				return out.RecentReports[i].ID.Hex() > out.RecentReports[j].ID.Hex()
			}
			return out.RecentReports[i].CreatedAt.After(out.RecentReports[j].CreatedAt)
		})
		if len(out.RecentReports) > recentReportLimit {
			out.RecentReports = out.RecentReports[:recentReportLimit]
		}
	}
	reviewCases := map[primitive.ObjectID]string{}
	for _, c := range all {
		if !c.ReportID.IsZero() {
			reviewCases[c.ReportID] = c.DisputeID
		}
	}
	for i := range out.RecentReports {
		out.RecentReports[i].ReviewCaseID = reviewCases[out.RecentReports[i].ID]
	}
	populateCommunityMetrics(ctx, &out.Summary, now)
	query := strings.ToLower(strings.TrimSpace(filter.Query))
	normalized := normalizeAdminPhoneSearch(query)
	matches := all[:0]
	for _, c := range all {
		c.DeadlineAt = caseDeadline(c)
		active := openCase(c.Status)
		overdue := active && c.DeadlineAt != nil && c.DeadlineAt.Before(now)
		if active {
			out.Summary.QueueCount++
		}
		if overdue {
			switch c.Type {
			case "DISPUTE":
				out.Summary.OverdueDisputes++
			case "REPORT_REVIEW":
				out.Summary.OverdueReports++
			}
		}
		matchesStatus := filter.Status == "" || c.Status == filter.Status || (filter.Status == "ACTIVE" && active)
		matchesQuery := strings.Contains(c.PhoneE164, query) || strings.Contains(strings.ToLower(c.DisputeID), query) ||
			(normalized != "" && strings.Contains(c.PhoneE164, normalized))
		matchesType := filter.Type == "" || c.Type == filter.Type ||
			(filter.Type == "DANGER_REVIEW" && c.Type == "REPORT_REVIEW" && c.SubmitterID == "system:scoring_gate")
		if matchesStatus && matchesQuery && matchesType && (!filter.Overdue || overdue) {
			c.DangerReview = c.SubmitterID == "system:scoring_gate"
			matches = append(matches, c)
		}
	}
	out.Total = len(matches)
	if out.Offset >= out.Total {
		return out, nil
	}
	sort.Slice(matches, func(i, j int) bool {
		a, b := matches[i], matches[j]
		if (a.DeadlineAt == nil) != (b.DeadlineAt == nil) {
			return a.DeadlineAt != nil
		}
		if a.DeadlineAt != nil && !a.DeadlineAt.Equal(*b.DeadlineAt) {
			return a.DeadlineAt.Before(*b.DeadlineAt)
		}
		if !a.SubmittedAt.Equal(b.SubmittedAt) {
			return a.SubmittedAt.Before(b.SubmittedAt)
		}
		if a.DisputeID != b.DisputeID {
			return a.DisputeID < b.DisputeID
		}
		return a.ID.Hex() < b.ID.Hex()
	})
	end := out.Offset + min(out.Limit, out.Total-out.Offset)
	out.Items = matches[out.Offset:end]
	return out, nil
}

func populateCommunityMetrics(ctx context.Context, summary *model.AdminCaseSummary, now time.Time) {
	if MongoConnected && MongoDB != nil {
		if n, err := MongoDB.Collection(ColUsers).CountDocuments(ctx, bson.M{"status": bson.M{"$ne": "DELETED"}}); err == nil {
			summary.TotalUsers = int(n)
		}
		if n, err := MongoDB.Collection(ColUsers).CountDocuments(ctx, bson.M{"status": bson.M{"$ne": "DELETED"}, "contact_sync_enabled": true}); err == nil {
			summary.ContactSyncUsers = int(n)
		}
		if vals, err := MongoDB.Collection(ColContactTags).Distinct(ctx, "phone_e164", bson.M{"hidden_by_moderation": bson.M{"$ne": true}}); err == nil {
			supSet := map[string]bool{}
			if supVals, serr := MongoDB.Collection(ColContactTagSuppressions).Distinct(ctx, "phone_e164", bson.M{}); serr == nil {
				for _, sv := range supVals {
					if s, ok := sv.(string); ok {
						supSet[s] = true
					}
				}
			}
			count := 0
			for _, v := range vals {
				if p, ok := v.(string); ok && p != "" && !supSet[p] {
					count++
				}
			}
			summary.UniqueContactPhones = count
		}
		if n, err := MongoDB.Collection(ColVerifiedNumbers).CountDocuments(ctx, bson.M{"status": "ACTIVE", "expires_at": bson.M{"$gt": now}}); err == nil {
			summary.ActiveVerifiedCount = int(n)
		}
		return
	}

	memMu.RLock()
	defer memMu.RUnlock()
	seenUsers := make(map[string]bool)
	for key, u := range memUsers {
		uid := u.ID.Hex()
		if u.ID.IsZero() {
			uid = key
		}
		if seenUsers[uid] || u.Status == "DELETED" {
			continue
		}
		seenUsers[uid] = true
		summary.TotalUsers++
		if u.ContactSyncEnabled {
			summary.ContactSyncUsers++
		}
	}
	uniquePhones := make(map[string]bool)
	for _, userMap := range memContactTags {
		for phone, doc := range userMap {
			if doc.HiddenByModeration {
				continue
			}
			if _, sup := memContactSuppressions[phone]; !sup {
				uniquePhones[phone] = true
			}
		}
	}
	summary.UniqueContactPhones = len(uniquePhones)
	for _, v := range memVerifiedNumbers {
		if isVerifiedActive(v, now) {
			summary.ActiveVerifiedCount++
		}
	}
}

func DecideAdminCase(ctx context.Context, id string, version int, action, reason, actor string) (*model.ModerationCase, error) {
	return DecideAdminCaseWithVerification(ctx, id, version, action, reason, actor, "", "")
}

// DecideAdminCaseWithVerification reserves a CAS and its recovery journal in the SAME document.
// Side effects are idempotent sets; a failed response can be retried with the
// original version and identical payload, including after process restart.
func DecideAdminCaseWithVerification(ctx context.Context, id string, version int, action, reason, actor, source, notes string) (*model.ModerationCase, error) {
	moderationMu.Lock()
	defer moderationMu.Unlock()
	action = strings.ToUpper(strings.TrimSpace(action))
	reason = strings.TrimSpace(reason)
	if action == "CONFIRM_DANGER" {
		source = strings.ToUpper(strings.TrimSpace(source))
		notes = strings.TrimSpace(notes)
	} else {
		source, notes = "", ""
	}
	if reason == "" || len(reason) > 2000 || version < 1 {
		return nil, ErrInvalidDecision
	}
	c, err := adminCase(ctx, id)
	if err != nil {
		return nil, err
	}
	if d := c.Decision; d != nil && d.Version == version && d.Actor == actor && d.Action == action &&
		d.Reason == reason && d.VerificationSource == source && d.VerificationNotes == notes {
		if !d.Done {
			if err = applyDecision(ctx, c); err != nil {
				return nil, err
			}
		}
		return c, nil
	}
	if c.Version != version || !openCase(c.Status) || c.Status == "PROCESSING" {
		return nil, ErrCaseConflict
	}
	if action != "ACCEPT" && action != "REJECT" && action != "NEEDS_INFO" && action != "CONFIRM_DANGER" {
		return nil, ErrInvalidDecision
	}
	if c.Type != "DISPUTE" && c.Type != "REPORT_REVIEW" {
		return nil, ErrInvalidDecision
	}
	if action == "CONFIRM_DANGER" && !validDangerVerification(source, notes, reason) {
		return nil, ErrInvalidVerification
	}
	p, reps, err := GetAdminPhone(ctx, c.PhoneE164)
	if err != nil {
		return nil, err
	}
	d := &model.AdminDecision{
		Actor: actor, Action: action, Reason: reason, VerificationSource: source, VerificationNotes: notes,
		Version: version, At: time.Now().UTC(), BeforeHash: auditHash(c),
	}
	dangerCase := c.SubmitterID == "system:scoring_gate"
	if action == "CONFIRM_DANGER" {
		if c.Type != "REPORT_REVIEW" || !dangerCase || p == nil {
			return nil, ErrInvalidDecision
		}
		if activeVerified, err := GetActiveVerifiedNumber(ctx, c.PhoneE164, time.Now().UTC()); err != nil {
			return nil, err
		} else if activeVerified != nil {
			return nil, ErrInvalidDecision
		}
		fresh := helper.AggregatePhoneTag(p, reps, p.SyncVersion+1)
		if fresh.RiskScore < 70 || fresh.UniqueReporters < 5 || fresh.IsWhitelistedVerified {
			return nil, ErrInvalidDecision
		}
	}
	if dangerCase && action == "ACCEPT" {
		return nil, ErrInvalidDecision
	}
	for _, r := range reps {
		if c.Type == "DISPUTE" && action == "ACCEPT" && !r.CreatedAt.After(c.SubmittedAt) {
			d.ReportIDs = append(d.ReportIDs, r.ID)
		}
		if c.Type == "REPORT_REVIEW" && !dangerCase && (action == "ACCEPT" || action == "REJECT") && ((c.ReportID.IsZero() && r.Status == "PENDING_MOD") || (r.ID == c.ReportID && (r.Status == "VALIDATED" || r.Status == "PENDING_MOD" || (action == "REJECT" && r.Status == "REJECTED")))) {
			d.ReportIDs = append(d.ReportIDs, r.ID)
		}
	}
	if c.Type == "REPORT_REVIEW" && !dangerCase && (action == "ACCEPT" || action == "REJECT") && len(d.ReportIDs) == 0 {
		return nil, ErrInvalidDecision
	}
	if MongoConnected && MongoDB != nil {
		res, err := MongoDB.Collection(ColModerationCases).UpdateOne(ctx, bson.M{"_id": c.ID, "version": version, "status": c.Status}, bson.M{"$set": bson.M{"admin_decision": d, "status": "PROCESSING", "updated_at": d.At}, "$inc": bson.M{"version": 1}})
		if err != nil {
			return nil, err
		}
		if res.MatchedCount == 0 {
			return nil, ErrCaseConflict
		}
	}
	c.Decision = d
	c.Version++
	c.Status = "PROCESSING"
	c.UpdatedAt = d.At
	if !MongoConnected || MongoDB == nil {
		memMu.Lock()
		memModerationCases[c.DisputeID] = *c
		memMu.Unlock()
	}
	if err = applyDecision(ctx, c); err != nil {
		return nil, err
	}
	return c, nil
}

func validDangerVerification(source, notes, reason string) bool {
	switch source {
	case "REPORT_EVIDENCE", "INDEPENDENT_SOURCE", "STAFF_VERIFICATION":
	default:
		return false
	}
	if utf8.RuneCountInString(notes) > 1000 {
		return false
	}
	summary := strings.Join(strings.Fields(notes), " ")
	return utf8.RuneCountInString(summary) >= 30 && !strings.EqualFold(summary, strings.Join(strings.Fields(reason), " "))
}

func decisionAudit(c *model.ModerationCase) model.AuditLog {
	d := c.Decision
	raw := auditHash([]interface{}{c.DisputeID, d.Version})
	oid, _ := primitive.ObjectIDFromHex(raw[:24])
	return model.AuditLog{
		ID: oid, Actor: d.Actor, Action: d.Action, Target: c.DisputeID, Reason: d.Reason,
		VerificationSource: d.VerificationSource, VerificationNotes: d.VerificationNotes,
		BeforeHash: d.BeforeHash, AfterHash: auditHash(map[string]interface{}{"case_id": c.DisputeID, "status": decisionStatus(d.Action), "version": c.Version, "report_ids": d.ReportIDs}),
		CreatedAt: d.At,
	}
}
func decisionStatus(action string) string {
	switch action {
	case "ACCEPT", "CONFIRM_DANGER":
		return "ACCEPTED"
	case "REJECT":
		return "REJECTED"
	default:
		return "NEEDS_INFO"
	}
}
func applyDecision(ctx context.Context, c *model.ModerationCase) error {
	d := c.Decision
	// Append-only intent audit precedes writes to evidence/reputation.
	if err := recordAudit(ctx, decisionAudit(c)); err != nil {
		return err
	}
	var confirmedAt *time.Time
	if d.Action == "CONFIRM_DANGER" && !d.At.IsZero() {
		confirmedAt = &d.At
	}
	status := "REJECTED"
	if c.Type == "REPORT_REVIEW" && d.Action == "ACCEPT" {
		status = "VALIDATED"
	}
	if MongoConnected && MongoDB != nil {
		if len(d.ReportIDs) > 0 {
			if _, err := MongoDB.Collection(ColSpamReports).UpdateMany(ctx, bson.M{"_id": bson.M{"$in": d.ReportIDs}, "phone_e164": c.PhoneE164}, bson.M{"$set": bson.M{"status": status}}); err != nil {
				return err
			}
			if decisionStatus(d.Action) == "ACCEPTED" || decisionStatus(d.Action) == "REJECTED" {
				if err := shortenReportEvidenceRetentionMongo(ctx, d.ReportIDs, c.PhoneE164, d.At); err != nil {
					return err
				}
			}
		}
		if d.Action == "CONFIRM_DANGER" || (c.Type == "DISPUTE" && d.Action == "ACCEPT") {
			if _, err := MongoDB.Collection(ColPhoneTags).UpdateOne(ctx, bson.M{"phone_e164": c.PhoneE164}, bson.M{"$set": bson.M{"moderator_confirmed_danger": d.Action == "CONFIRM_DANGER", "moderator_confirmed_at": confirmedAt}}); err != nil {
				return err
			}
		}
		if c.Type == "DISPUTE" && d.Action == "ACCEPT" {
			if _, err := SuppressPhoneContactTags(ctx, c.PhoneE164, d.Actor, "sanggahan disetujui: "+d.Reason); err != nil {
				return err
			}
		}
		// Always re-read current reports: a restart never replays a stale score snapshot.
		if _, err := recomputePhoneTagMongo(ctx, MongoDB.Collection(ColSpamReports), MongoDB.Collection(ColPhoneTags), c.PhoneE164); err != nil {
			return err
		}
		// Acknowledgement follows durable audit + sync. Replayed UPSERT/DELETE events
		// are intentionally permitted: Android cursor processing is idempotent.
		_, err := MongoDB.Collection(ColModerationCases).UpdateOne(ctx, bson.M{"_id": c.ID, "version": c.Version}, bson.M{"$set": bson.M{"status": decisionStatus(d.Action), "resolution_notes": d.Reason, "admin_decision.done": true}})
		if err != nil {
			return err
		}
	} else {
		memMu.Lock()
		ids := map[primitive.ObjectID]bool{}
		for _, id := range d.ReportIDs {
			ids[id] = true
		}
		reps := memSpamReports[c.PhoneE164]
		for i := range reps {
			if ids[reps[i].ID] {
				reps[i].Status = status
			}
		}
		memSpamReports[c.PhoneE164] = reps
		if len(d.ReportIDs) > 0 && (decisionStatus(d.Action) == "ACCEPTED" || decisionStatus(d.Action) == "REJECTED") {
			shortenReportEvidenceRetentionMemLocked(d.ReportIDs, c.PhoneE164, d.At)
		}
		p := memPhoneTags[c.PhoneE164]
		p.PhoneE164 = c.PhoneE164
		if d.Action == "CONFIRM_DANGER" || (c.Type == "DISPUTE" && d.Action == "ACCEPT") {
			p.ModeratorConfirmedDanger = d.Action == "CONFIRM_DANGER"
			p.ModeratorConfirmedAt = confirmedAt
		}
		memSyncCounter++
		p = helper.AggregatePhoneTag(&p, reps, memSyncCounter)
		memPhoneTags[c.PhoneE164] = p
		op := "UPSERT"
		if p.TotalReports == 0 && !p.IsOfficialBlacklisted {
			op = "DELETE"
		}
		appendSyncChangeMemoryLocked(op, "PHONE_TAG", c.PhoneE164, buildPhoneTagSyncPayload(p))
		memMu.Unlock()
		if c.Type == "DISPUTE" && d.Action == "ACCEPT" {
			if _, err := SuppressPhoneContactTags(ctx, c.PhoneE164, d.Actor, "sanggahan disetujui: "+d.Reason); err != nil {
				return err
			}
		}
	}
	c.Status = decisionStatus(d.Action)
	c.ResolutionNotes = d.Reason
	d.Done = true
	if !MongoConnected || MongoDB == nil {
		memMu.Lock()
		memModerationCases[c.DisputeID] = *c
		memMu.Unlock()
	}
	return nil
}
func OverrideAdminPhone(ctx context.Context, phoneE164, action, reason, actor string) (model.PhoneTag, error) {
	moderationMu.Lock()
	defer moderationMu.Unlock()
	phoneE164 = helper.NormalizePhoneID(phoneE164)
	action = strings.ToUpper(strings.TrimSpace(action))
	reason = strings.TrimSpace(reason)
	if phoneE164 == "" || reason == "" || utf8.RuneCountInString(reason) > 1000 {
		return model.PhoneTag{}, ErrInvalidDecision
	}
	if action != "SET_BLACKLIST" && action != "CLEAR_BLACKLIST" && action != "REVOKE_DANGER" && action != "RECOMPUTE" && action != "CLEAR_CONTACT_TAGS" && action != "UNSUPPRESS_CONTACT_TAGS" {
		return model.PhoneTag{}, ErrInvalidDecision
	}
	now := time.Now().UTC()
	before, _, _ := GetAdminPhone(ctx, phoneE164)
	if action == "CLEAR_CONTACT_TAGS" || action == "UNSUPPRESS_CONTACT_TAGS" {
		if action == "CLEAR_CONTACT_TAGS" {
			if _, err := SuppressPhoneContactTags(ctx, phoneE164, actor, reason); err != nil {
				return model.PhoneTag{}, err
			}
		} else {
			if _, err := UnsuppressPhoneContactTags(ctx, phoneE164); err != nil {
				return model.PhoneTag{}, err
			}
		}
		var current model.PhoneTag
		if before != nil {
			current = *before
		} else {
			current = model.PhoneTag{
				PhoneE164:       phoneE164,
				CountryCode:     "ID",
				Carrier:         helper.DetectIndonesianCarrier(phoneE164),
				ReputationLevel: model.ReputationClean,
			}
		}
		_ = RecordAdminAudit(ctx, actor, "PHONE_OVERRIDE", helper.HashIdentity(phoneE164), action+": "+reason, before, current)
		return current, nil
	}
	if action == "SET_BLACKLIST" {
		if activeVerified, err := GetActiveVerifiedNumber(ctx, phoneE164, now); err != nil {
			return model.PhoneTag{}, err
		} else if activeVerified != nil {
			return model.PhoneTag{}, ErrInvalidDecision
		}
	}

	var updated model.PhoneTag
	var err error
	if MongoConnected && MongoDB != nil {
		ptCol := MongoDB.Collection(ColPhoneTags)
		repCol := MongoDB.Collection(ColSpamReports)
		setFields := bson.M{"phone_e164": phoneE164, "updated_at": now}
		switch action {
		case "SET_BLACKLIST":
			setFields["is_official_blacklisted"] = true
		case "CLEAR_BLACKLIST":
			setFields["is_official_blacklisted"] = false
		case "REVOKE_DANGER":
			setFields["moderator_confirmed_danger"] = false
			setFields["moderator_confirmed_at"] = nil
		}
		if len(setFields) > 2 {
			if _, err = ptCol.UpdateOne(ctx, bson.M{"phone_e164": phoneE164}, bson.M{"$set": setFields}, options.Update().SetUpsert(true)); err != nil {
				return model.PhoneTag{}, err
			}
		}
		updated, err = recomputePhoneTagMongo(ctx, repCol, ptCol, phoneE164)
		if err != nil {
			return model.PhoneTag{}, err
		}
	} else {
		memMu.Lock()
		p := memPhoneTags[phoneE164]
		p.PhoneE164 = phoneE164
		if v, ok := memVerifiedNumbers[phoneE164]; ok && isVerifiedActive(v, now) {
			p.IsWhitelistedVerified = true
		} else {
			p.IsWhitelistedVerified = false
		}
		switch action {
		case "SET_BLACKLIST":
			p.IsOfficialBlacklisted = true
		case "CLEAR_BLACKLIST":
			p.IsOfficialBlacklisted = false
		case "REVOKE_DANGER":
			p.ModeratorConfirmedDanger = false
			p.ModeratorConfirmedAt = nil
		}
		reps := memSpamReports[phoneE164]
		memSyncCounter++
		updated = helper.AggregatePhoneTag(&p, reps, memSyncCounter)
		if updated.ID.IsZero() {
			updated.ID = primitive.NewObjectID()
		}
		memPhoneTags[phoneE164] = updated
		op := "UPSERT"
		if updated.TotalReports == 0 && updated.RiskScore == 0 && !updated.IsOfficialBlacklisted {
			op = "DELETE"
		}
		appendSyncChangeMemoryLocked(op, "PHONE_TAG", phoneE164, buildPhoneTagSyncPayload(updated))
		memMu.Unlock()
	}

	_ = RecordAdminAudit(ctx, actor, "PHONE_OVERRIDE", helper.HashIdentity(phoneE164), action+": "+reason, before, updated)
	return updated, nil
}

func RecoverModerationDecisions(ctx context.Context) error {
	if !MongoConnected || MongoDB == nil {
		return nil
	}
	moderationMu.Lock()
	defer moderationMu.Unlock()
	cur, err := MongoDB.Collection(ColModerationCases).Find(ctx, bson.M{"admin_decision.done": false})
	if err != nil {
		return err
	}
	var cases []model.ModerationCase
	if err = cur.All(ctx, &cases); err != nil {
		return err
	}
	for i := range cases {
		if err = applyDecision(ctx, &cases[i]); err != nil {
			return err
		}
	}
	return nil
}

// GetAdminPhone reads the complete evidence set, including held reports and
// reporter identities needed for unique-reporter thresholds. Never use the
// public ten-report/redacted preview for moderation decisions.
func GetAdminPhone(ctx context.Context, phone string) (*model.PhoneTag, []model.SpamReport, error) {
	if MongoConnected && MongoDB != nil {
		var p model.PhoneTag
		err := MongoDB.Collection(ColPhoneTags).FindOne(ctx, bson.M{"phone_e164": phone}).Decode(&p)
		if err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
			return nil, nil, err
		}
		var ptr *model.PhoneTag
		if err == nil {
			ptr = &p
		}
		cur, err := MongoDB.Collection(ColSpamReports).Find(ctx, bson.M{"phone_e164": phone}, options.Find().SetProjection(reportWithoutEvidenceJPEG))
		if err != nil {
			return nil, nil, err
		}
		reports := []model.SpamReport{}
		err = cur.All(ctx, &reports)
		return ptr, reports, err
	}
	memMu.RLock()
	defer memMu.RUnlock()
	p, ok := memPhoneTags[phone]
	var ptr *model.PhoneTag
	if ok {
		ptr = &p
	}
	reps := append([]model.SpamReport{}, memSpamReports[phone]...)
	return ptr, reps, nil
}

func GetAdminPhoneHistory(ctx context.Context, phone string) ([]model.ModerationCase, []model.AuditLog, error) {
	cases := []model.ModerationCase{}
	audits := []model.AuditLog{}
	if MongoConnected && MongoDB != nil {
		cur, err := MongoDB.Collection(ColModerationCases).Find(ctx, bson.M{"phone_e164": phone})
		if err != nil {
			return nil, nil, err
		}
		if err = cur.All(ctx, &cases); err != nil {
			return nil, nil, err
		}
		targets := []string{helper.HashIdentity(phone)}
		for _, c := range cases {
			targets = append(targets, c.DisputeID)
		}
		cur, err = MongoDB.Collection(ColAuditLogs).Find(ctx, bson.M{"target": bson.M{"$in": targets}})
		if err != nil {
			return nil, nil, err
		}
		err = cur.All(ctx, &audits)
		sortAudit(audits)
		return cases, audits, err
	}
	memMu.RLock()
	defer memMu.RUnlock()
	targets := map[string]bool{helper.HashIdentity(phone): true}
	for _, c := range memModerationCases {
		if c.PhoneE164 == phone {
			cases = append(cases, c)
			targets[c.DisputeID] = true
		}
	}
	for _, a := range memAdminAudit {
		if targets[a.Target] {
			audits = append(audits, a)
		}
	}
	sortAudit(audits)
	return cases, audits, nil
}
