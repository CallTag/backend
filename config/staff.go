package config

import (
	"context"
	"errors"
	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/model"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"golang.org/x/crypto/bcrypt"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

const ColStaff = "staff_accounts"
const ColStaffSessions = "staff_sessions"

var ErrStaffAuth = errors.New("staff authentication rejected")
var staffMu sync.Mutex
var staffAccounts = map[string]model.Staff{}
var staffSessions = map[string]model.StaffSession{}

func ResetStaffForTest() {
	staffMu.Lock()
	defer staffMu.Unlock()
	staffAccounts = map[string]model.Staff{}
	staffSessions = map[string]model.StaffSession{}
}
func ResetStaffMemoryForTest() { ResetStaffForTest() }
func staffMemoryAllowed() bool { return !IsProdEnv() && os.Getenv("STAFF_ALLOW_MEMORY") == "true" }
func staffStorageReady() error {
	if MongoConnected && MongoDB != nil {
		return nil
	}
	if staffMemoryAllowed() {
		return nil
	}
	return errors.New("staff storage unavailable; development memory requires STAFF_ALLOW_MEMORY=true")
}
func EnsureStaffIndexes(ctx context.Context) error {
	if !MongoConnected || MongoDB == nil {
		return nil
	}
	indexes := MongoDB.Collection(ColStaff).Indexes()
	if _, err := indexes.CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "username", Value: 1}},
		Options: options.Index().SetUnique(true).SetPartialFilterExpression(
			bson.M{"username": bson.M{"$exists": true}},
		),
	}); err != nil {
		return err
	}
	// The old non-sparse index treated a missing email as a unique value.
	if _, err := indexes.DropOne(ctx, "email_1"); err != nil {
		var commandErr mongo.CommandError
		if !errors.As(err, &commandErr) || !commandErr.HasErrorCode(27) {
			return err
		}
	}
	_, err := MongoDB.Collection(ColStaffSessions).Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "expires_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)},
		{Keys: bson.D{{Key: "staff_id", Value: 1}}, Options: options.Index().SetName("idx_staff_sessions_staff_id")},
	})
	return err
}

var staffUsernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,31}$`)

func NormalizeStaffUsername(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
}

// SetLegacyStaffUsername attaches a username to a legacy account in place.
func SetLegacyStaffUsername(ctx context.Context, email, username string) error {
	username = NormalizeStaffUsername(username)
	if !staffUsernamePattern.MatchString(username) {
		return errors.New("invalid username")
	}
	if !MongoConnected || MongoDB == nil {
		return errors.New("MongoDB required")
	}
	result, err := MongoDB.Collection(ColStaff).UpdateOne(ctx,
		bson.M{"email": strings.ToLower(strings.TrimSpace(email)), "username": bson.M{"$exists": false}},
		bson.M{"$set": bson.M{"username": username}},
	)
	if err != nil {
		return err
	}
	if result.ModifiedCount != 1 {
		return errors.New("legacy account not found or already assigned a username")
	}
	return nil
}

func CreateStaff(ctx context.Context, username, password, role, secret string) error {
	if err := staffStorageReady(); err != nil {
		return err
	}
	username = NormalizeStaffUsername(username)
	if !staffUsernamePattern.MatchString(username) {
		return errors.New("invalid username")
	}
	role = helper.NormalizeStaffRole(role)
	if role != "ADMIN" && role != "MOD" {
		return errors.New("invalid role")
	}
	if len(password) < 8 || len(password) > 72 {
		return errors.New("password must contain 8 to 72 bytes")
	}
	if _, err := helper.StaffTOTPCode(secret, time.Now()); err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return err
	}
	id, err := helper.StaffRandomToken()
	if err != nil {
		return err
	}
	staff := model.Staff{ID: id, Username: username, Role: role, PasswordHash: string(hash), TOTPSecret: strings.ToUpper(strings.TrimSpace(secret)), LastTOTPStep: -1, Active: true}
	if MongoConnected && MongoDB != nil {
		_, err := MongoDB.Collection(ColStaff).InsertOne(ctx, staff)
		return err
	}
	staffMu.Lock()
	defer staffMu.Unlock()
	if _, ok := staffAccounts[username]; ok {
		return errors.New("staff already exists")
	}
	staffAccounts[username] = staff
	return nil
}
func FindStaffByUsername(ctx context.Context, username string) (model.Staff, error) {
	if err := staffStorageReady(); err != nil {
		return model.Staff{}, err
	}
	username = NormalizeStaffUsername(username)
	if MongoConnected && MongoDB != nil {
		var s model.Staff
		err := MongoDB.Collection(ColStaff).FindOne(ctx, bson.M{"username": username, "active": true}).Decode(&s)
		return s, err
	}
	staffMu.Lock()
	defer staffMu.Unlock()
	s, ok := staffAccounts[username]
	if !ok || !s.Active {
		return model.Staff{}, ErrStaffAuth
	}
	return s, nil
}

var staffDummyHash, _ = bcrypt.GenerateFromPassword([]byte("dummy-password-for-timing-only"), 12)

func AuthenticateStaff(ctx context.Context, username, password, code string, now time.Time) (model.Staff, error) {
	s, err := FindStaffByUsername(ctx, username)
	hash := s.PasswordHash
	if err != nil {
		hash = string(staffDummyHash)
	}
	passwordErr := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	if err != nil || passwordErr != nil {
		return model.Staff{}, ErrStaffAuth
	}
	step, ok := helper.VerifyStaffTOTP(s.TOTPSecret, code, now, s.LastTOTPStep)
	if !ok {
		return model.Staff{}, ErrStaffAuth
	}
	if MongoConnected && MongoDB != nil {
		res, err := MongoDB.Collection(ColStaff).UpdateOne(ctx, bson.M{"_id": s.ID, "active": true, "last_totp_step": bson.M{"$lt": step}}, bson.M{"$set": bson.M{"last_totp_step": step}})
		if err != nil {
			return model.Staff{}, err
		}
		if res.ModifiedCount != 1 {
			return model.Staff{}, ErrStaffAuth
		}
	} else {
		staffMu.Lock()
		current, ok := staffAccounts[s.Username]
		if !ok || !current.Active || current.LastTOTPStep >= step {
			staffMu.Unlock()
			return model.Staff{}, ErrStaffAuth
		}
		current.LastTOTPStep = step
		staffAccounts[s.Username] = current
		staffMu.Unlock()
	}
	s.LastTOTPStep = step
	return s, nil
}
func IssueStaffSession(ctx context.Context, staff model.Staff, now time.Time) (string, model.StaffSession, error) {
	if err := staffStorageReady(); err != nil {
		return "", model.StaffSession{}, err
	}
	raw, err := helper.StaffRandomToken()
	if err != nil {
		return "", model.StaffSession{}, err
	}
	csrf, err := helper.StaffRandomToken()
	if err != nil {
		return "", model.StaffSession{}, err
	}
	s := model.StaffSession{TokenHash: helper.StaffTokenHash(raw), StaffID: staff.ID, CSRFToken: csrf, ExpiresAt: now.Add(8 * time.Hour)}
	if MongoConnected && MongoDB != nil {
		_, err = MongoDB.Collection(ColStaffSessions).InsertOne(ctx, s)
	} else {
		staffMu.Lock()
		staffSessions[s.TokenHash] = s
		staffMu.Unlock()
	}
	return raw, s, err
}
func ResolveStaffSession(ctx context.Context, raw string, now time.Time) (model.StaffPrincipal, error) {
	if err := staffStorageReady(); err != nil {
		return model.StaffPrincipal{}, err
	}
	if len(raw) != 43 {
		return model.StaffPrincipal{}, ErrStaffAuth
	}
	hash := helper.StaffTokenHash(raw)
	var s model.StaffSession
	var staff model.Staff
	if MongoConnected && MongoDB != nil {
		if err := MongoDB.Collection(ColStaffSessions).FindOne(ctx, bson.M{"_id": hash, "expires_at": bson.M{"$gt": now}}).Decode(&s); err != nil {
			return model.StaffPrincipal{}, ErrStaffAuth
		}
		if err := MongoDB.Collection(ColStaff).FindOne(ctx, bson.M{"_id": s.StaffID, "active": true}).Decode(&staff); err != nil {
			return model.StaffPrincipal{}, ErrStaffAuth
		}
	} else {
		staffMu.Lock()
		defer staffMu.Unlock()
		var ok bool
		s, ok = staffSessions[hash]
		if !ok || !now.Before(s.ExpiresAt) {
			delete(staffSessions, hash)
			return model.StaffPrincipal{}, ErrStaffAuth
		}
		for _, candidate := range staffAccounts {
			if candidate.ID == s.StaffID && candidate.Active {
				staff = candidate
				break
			}
		}
		if staff.ID == "" {
			return model.StaffPrincipal{}, ErrStaffAuth
		}
	}
	return model.StaffPrincipal{ID: staff.ID, Username: staff.Username, Role: staff.Role, CSRFToken: s.CSRFToken}, nil
}
func RevokeStaffSession(ctx context.Context, raw string) error {
	if err := staffStorageReady(); err != nil {
		return err
	}
	hash := helper.StaffTokenHash(raw)
	if MongoConnected && MongoDB != nil {
		_, err := MongoDB.Collection(ColStaffSessions).DeleteOne(ctx, bson.M{"_id": hash})
		return err
	}
	staffMu.Lock()
	defer staffMu.Unlock()
	delete(staffSessions, hash)
	return nil
}

var (
	ErrStaffNotFound   = errors.New("akun staf tidak ditemukan")
	ErrStaffExists     = errors.New("username staf sudah terdaftar")
	ErrLastActiveAdmin = errors.New("minimal harus ada satu akun ADMIN aktif")
	ErrStaffSelfLock   = errors.New("tidak dapat menonaktifkan akun sendiri")
	ErrStaffBadInput   = errors.New("data akun staf tidak valid")
)

func RevokeAllStaffSessions(ctx context.Context, staffID string) error {
	if err := staffStorageReady(); err != nil {
		return err
	}
	if MongoConnected && MongoDB != nil {
		_, err := MongoDB.Collection(ColStaffSessions).DeleteMany(ctx, bson.M{"staff_id": staffID})
		return err
	}
	staffMu.Lock()
	defer staffMu.Unlock()
	for hash, sess := range staffSessions {
		if sess.StaffID == staffID {
			delete(staffSessions, hash)
		}
	}
	return nil
}

func ListStaff(ctx context.Context) ([]model.StaffSummary, error) {
	if err := staffStorageReady(); err != nil {
		return nil, err
	}
	out := make([]model.StaffSummary, 0)
	if MongoConnected && MongoDB != nil {
		cur, err := MongoDB.Collection(ColStaff).Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{Key: "username", Value: 1}}))
		if err != nil {
			return nil, err
		}
		defer cur.Close(ctx)
		for cur.Next(ctx) {
			var s model.Staff
			if err := cur.Decode(&s); err != nil {
				return nil, err
			}
			out = append(out, model.StaffSummary{ID: s.ID, Username: s.Username, Role: s.Role, Active: s.Active})
		}
		return out, cur.Err()
	}
	staffMu.Lock()
	defer staffMu.Unlock()
	for _, s := range staffAccounts {
		out = append(out, model.StaffSummary{ID: s.ID, Username: s.Username, Role: s.Role, Active: s.Active})
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].Username < out[i].Username {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out, nil
}

func CreateStaffWithGeneratedTOTP(ctx context.Context, username, password, role string) (model.StaffProvisionResponse, error) {
	if err := staffStorageReady(); err != nil {
		return model.StaffProvisionResponse{}, err
	}
	username = NormalizeStaffUsername(username)
	if !staffUsernamePattern.MatchString(username) {
		return model.StaffProvisionResponse{}, ErrStaffBadInput
	}
	role = helper.NormalizeStaffRole(role)
	if role != "ADMIN" && role != "MOD" {
		return model.StaffProvisionResponse{}, ErrStaffBadInput
	}
	if len(password) < 12 || len(password) > 72 {
		return model.StaffProvisionResponse{}, ErrStaffBadInput
	}
	secret, err := helper.GenerateStaffTOTPSecret()
	if err != nil {
		return model.StaffProvisionResponse{}, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return model.StaffProvisionResponse{}, err
	}
	id, err := helper.StaffRandomToken()
	if err != nil {
		return model.StaffProvisionResponse{}, err
	}
	staff := model.Staff{ID: id, Username: username, Role: role, PasswordHash: string(hash), TOTPSecret: secret, LastTOTPStep: -1, Active: true}
	if MongoConnected && MongoDB != nil {
		if _, err := MongoDB.Collection(ColStaff).InsertOne(ctx, staff); err != nil {
			if mongo.IsDuplicateKeyError(err) {
				return model.StaffProvisionResponse{}, ErrStaffExists
			}
			return model.StaffProvisionResponse{}, err
		}
	} else {
		staffMu.Lock()
		if _, ok := staffAccounts[username]; ok {
			staffMu.Unlock()
			return model.StaffProvisionResponse{}, ErrStaffExists
		}
		staffAccounts[username] = staff
		staffMu.Unlock()
	}
	return model.StaffProvisionResponse{
		StaffSummary: model.StaffSummary{ID: staff.ID, Username: staff.Username, Role: staff.Role, Active: staff.Active},
		TOTPSecret:   secret,
		OTPAuthURI:   helper.StaffTOTPAuthURI(staff.Username, secret),
	}, nil
}

func UpdateStaffAccount(ctx context.Context, targetID, actorID string, newRole *string, newActive *bool) (model.StaffSummary, error) {
	if err := staffStorageReady(); err != nil {
		return model.StaffSummary{}, err
	}
	if newRole == nil && newActive == nil {
		return model.StaffSummary{}, ErrStaffBadInput
	}
	var desiredRole string
	if newRole != nil {
		desiredRole = helper.NormalizeStaffRole(*newRole)
		if desiredRole != "ADMIN" && desiredRole != "MOD" {
			return model.StaffSummary{}, ErrStaffBadInput
		}
	}
	if newActive != nil && !*newActive && targetID == actorID {
		return model.StaffSummary{}, ErrStaffSelfLock
	}

	if MongoConnected && MongoDB != nil {
		col := MongoDB.Collection(ColStaff)
		var target model.Staff
		if err := col.FindOne(ctx, bson.M{"_id": targetID}).Decode(&target); err != nil {
			if errors.Is(err, mongo.ErrNoDocuments) {
				return model.StaffSummary{}, ErrStaffNotFound
			}
			return model.StaffSummary{}, err
		}
		nextRole := target.Role
		if newRole != nil {
			nextRole = desiredRole
		}
		nextActive := target.Active
		if newActive != nil {
			nextActive = *newActive
		}
		// Penjaga last-admin: jangan biarkan jumlah ADMIN aktif turun menjadi 0.
		if target.Role == "ADMIN" && target.Active && (nextRole != "ADMIN" || !nextActive) {
			activeAdmins, err := col.CountDocuments(ctx, bson.M{"role": "ADMIN", "active": true})
			if err != nil {
				return model.StaffSummary{}, err
			}
			if activeAdmins <= 1 {
				return model.StaffSummary{}, ErrLastActiveAdmin
			}
		}
		if _, err := col.UpdateOne(ctx, bson.M{"_id": targetID}, bson.M{"$set": bson.M{"role": nextRole, "active": nextActive}}); err != nil {
			return model.StaffSummary{}, err
		}
		if !nextActive || nextRole != target.Role {
			_ = RevokeAllStaffSessions(ctx, targetID)
		}
		return model.StaffSummary{ID: target.ID, Username: target.Username, Role: nextRole, Active: nextActive}, nil
	}

	staffMu.Lock()
	var targetKey string
	var target model.Staff
	activeAdmins := 0
	for k, s := range staffAccounts {
		if s.Role == "ADMIN" && s.Active {
			activeAdmins++
		}
		if s.ID == targetID {
			targetKey = k
			target = s
		}
	}
	if targetKey == "" {
		staffMu.Unlock()
		return model.StaffSummary{}, ErrStaffNotFound
	}
	nextRole := target.Role
	if newRole != nil {
		nextRole = desiredRole
	}
	nextActive := target.Active
	if newActive != nil {
		nextActive = *newActive
	}
	if target.Role == "ADMIN" && target.Active && (nextRole != "ADMIN" || !nextActive) && activeAdmins <= 1 {
		staffMu.Unlock()
		return model.StaffSummary{}, ErrLastActiveAdmin
	}
	target.Role = nextRole
	target.Active = nextActive
	staffAccounts[targetKey] = target
	if !nextActive || nextRole != target.Role {
		for hash, sess := range staffSessions {
			if sess.StaffID == targetID {
				delete(staffSessions, hash)
			}
		}
	}
	staffMu.Unlock()
	return model.StaffSummary{ID: target.ID, Username: target.Username, Role: target.Role, Active: target.Active}, nil
}

func ResetStaffTOTP(ctx context.Context, targetID string) (model.StaffProvisionResponse, error) {
	if err := staffStorageReady(); err != nil {
		return model.StaffProvisionResponse{}, err
	}
	secret, err := helper.GenerateStaffTOTPSecret()
	if err != nil {
		return model.StaffProvisionResponse{}, err
	}
	if MongoConnected && MongoDB != nil {
		col := MongoDB.Collection(ColStaff)
		var target model.Staff
		if err := col.FindOne(ctx, bson.M{"_id": targetID}).Decode(&target); err != nil {
			if errors.Is(err, mongo.ErrNoDocuments) {
				return model.StaffProvisionResponse{}, ErrStaffNotFound
			}
			return model.StaffProvisionResponse{}, err
		}
		if _, err := col.UpdateOne(ctx, bson.M{"_id": targetID}, bson.M{"$set": bson.M{"totp_secret": secret, "last_totp_step": int64(-1)}}); err != nil {
			return model.StaffProvisionResponse{}, err
		}
		_ = RevokeAllStaffSessions(ctx, targetID)
		return model.StaffProvisionResponse{
			StaffSummary: model.StaffSummary{ID: target.ID, Username: target.Username, Role: target.Role, Active: target.Active},
			TOTPSecret:   secret,
			OTPAuthURI:   helper.StaffTOTPAuthURI(target.Username, secret),
		}, nil
	}
	staffMu.Lock()
	var targetKey string
	var target model.Staff
	for k, s := range staffAccounts {
		if s.ID == targetID {
			targetKey = k
			target = s
			break
		}
	}
	if targetKey == "" {
		staffMu.Unlock()
		return model.StaffProvisionResponse{}, ErrStaffNotFound
	}
	target.TOTPSecret = secret
	target.LastTOTPStep = -1
	staffAccounts[targetKey] = target
	for hash, sess := range staffSessions {
		if sess.StaffID == targetID {
			delete(staffSessions, hash)
		}
	}
	staffMu.Unlock()
	return model.StaffProvisionResponse{
		StaffSummary: model.StaffSummary{ID: target.ID, Username: target.Username, Role: target.Role, Active: target.Active},
		TOTPSecret:   secret,
		OTPAuthURI:   helper.StaffTOTPAuthURI(target.Username, secret),
	}, nil
}

func ChangeStaffPassword(ctx context.Context, staffID, oldPassword, newPassword string) error {
	if err := staffStorageReady(); err != nil {
		return err
	}
	if len(newPassword) < 12 || len(newPassword) > 72 {
		return ErrStaffBadInput
	}
	if MongoConnected && MongoDB != nil {
		col := MongoDB.Collection(ColStaff)
		var target model.Staff
		if err := col.FindOne(ctx, bson.M{"_id": staffID, "active": true}).Decode(&target); err != nil {
			return ErrStaffAuth
		}
		if err := bcrypt.CompareHashAndPassword([]byte(target.PasswordHash), []byte(oldPassword)); err != nil {
			return ErrStaffAuth
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), 12)
		if err != nil {
			return err
		}
		_, err = col.UpdateOne(ctx, bson.M{"_id": staffID}, bson.M{"$set": bson.M{"password_hash": string(hash)}})
		return err
	}
	staffMu.Lock()
	defer staffMu.Unlock()
	var targetKey string
	var target model.Staff
	for k, s := range staffAccounts {
		if s.ID == staffID && s.Active {
			targetKey = k
			target = s
			break
		}
	}
	if targetKey == "" {
		return ErrStaffAuth
	}
	if err := bcrypt.CompareHashAndPassword([]byte(target.PasswordHash), []byte(oldPassword)); err != nil {
		return ErrStaffAuth
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), 12)
	if err != nil {
		return err
	}
	target.PasswordHash = string(hash)
	staffAccounts[targetKey] = target
	return nil
}
