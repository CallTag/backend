package config

import (
	"context"
	"regexp"
	"sort"
	"strings"

	"github.com/CallTag/backend/helper"
	"github.com/CallTag/backend/model"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo/options"
)

type AdminNumberRow struct {
	Phone                 string                `json:"phone_e164" bson:"phone_e164"`
	Reputation            model.ReputationLevel `json:"reputation_level" bson:"reputation_level"`
	Category              string                `json:"primary_category_label" bson:"primary_category_label"`
	Label                 string                `json:"top_community_label" bson:"top_community_label"`
	Tags                  []model.TagCount      `json:"tags" bson:"tags"`
	ReportCount           int                   `json:"total_reports" bson:"total_reports"`
	ContactTagCount       int                   `json:"contact_tag_count,omitempty" bson:"-"`
	ContactTagsSuppressed bool                  `json:"contact_tags_suppressed,omitempty" bson:"-"`
}

type AdminNumberPage struct {
	Items []AdminNumberRow `json:"items"`
	More  bool             `json:"more"`
}

var phoneSearch = regexp.MustCompile(`^[+0-9() -]+$`)
var phoneSearchSeparators = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "")

func normalizeAdminPhoneSearch(query string) string {
	if !phoneSearch.MatchString(query) {
		return ""
	}
	phone := phoneSearchSeparators.Replace(query)
	if strings.HasPrefix(phone, "0") && len(phone) > 1 {
		return "+62" + phone[1:]
	}
	return helper.NormalizePhoneID(phone)
}

func ListAdminNumbers(ctx context.Context, query, reputation string, offset int) (AdminNumberPage, error) {
	return ListAdminNumbersFiltered(ctx, query, reputation, "", offset)
}

func ListAdminNumbersFiltered(ctx context.Context, query, reputation, contactFilter string, offset int) (AdminNumberPage, error) {
	const pageSize = 50
	result := AdminNumberPage{Items: []AdminNumberRow{}}
	query = strings.TrimSpace(query)
	contactFilter = strings.ToUpper(strings.TrimSpace(contactFilter))
	normalized := normalizeAdminPhoneSearch(query)
	if MongoConnected && MongoDB != nil {
		filter := bson.M{}
		if reputation != "" {
			filter["reputation_level"] = reputation
		}
		if query != "" {
			literal := primitive.Regex{Pattern: regexp.QuoteMeta(query), Options: "i"}
			alternatives := bson.A{bson.M{"phone_e164": literal}, bson.M{"top_community_label": literal},
				bson.M{"primary_category_label": literal}, bson.M{"primary_category": literal}, bson.M{"tags.tag": literal}}
			if normalized != "" && normalized != query {
				alternatives = append(alternatives, bson.M{"phone_e164": primitive.Regex{Pattern: regexp.QuoteMeta(normalized)}})
			}
			filter["$or"] = alternatives
		}
		mongoSkip := int64(offset)
		mongoLimit := int64(pageSize + 1)
		if contactFilter != "" {
			mongoSkip = 0
			mongoLimit = 1000
		}
		opts := options.Find().SetSort(bson.D{{Key: "phone_e164", Value: 1}}).SetSkip(mongoSkip).SetLimit(mongoLimit).
			SetProjection(bson.M{"_id": 0, "phone_e164": 1, "reputation_level": 1, "primary_category_label": 1,
				"top_community_label": 1, "tags": 1, "total_reports": 1})
		cursor, err := MongoDB.Collection(ColPhoneTags).Find(ctx, filter, opts)
		if err != nil {
			return result, err
		}
		if err := cursor.All(ctx, &result.Items); err != nil {
			return result, err
		}
	} else {
		memMu.RLock()
		term := strings.ToLower(query)
		for _, item := range memPhoneTags {
			if reputation != "" && string(item.ReputationLevel) != reputation {
				continue
			}
			fields := []string{item.PhoneE164, item.TopCommunityLabel, item.PrimaryCategoryLabel, string(item.PrimaryCategory)}
			for _, tag := range item.Tags {
				fields = append(fields, tag.Tag)
			}
			match := normalized != "" && strings.Contains(item.PhoneE164, normalized)
			for _, field := range fields {
				match = match || strings.Contains(strings.ToLower(field), term)
			}
			if match {
				result.Items = append(result.Items, AdminNumberRow{
					Phone:       item.PhoneE164,
					Reputation:  item.ReputationLevel,
					Category:    item.PrimaryCategoryLabel,
					Label:       item.TopCommunityLabel,
					Tags:        item.Tags,
					ReportCount: item.TotalReports,
				})
			}
		}
		memMu.RUnlock()
		sort.Slice(result.Items, func(i, j int) bool { return result.Items[i].Phone < result.Items[j].Phone })
	}

	seen := make(map[string]bool, len(result.Items))
	for i := range result.Items {
		seen[result.Items[i].Phone] = true
		if _, cnt, sup, err := AggregateContactTags(ctx, result.Items[i].Phone, 1); err == nil {
			result.Items[i].ContactTagCount = cnt
			result.Items[i].ContactTagsSuppressed = sup
		}
	}

	// Sertakan nomor yang hanya memiliki tag kontak komunitas saat filter reputasi kosong atau CLEAN.
	if reputation == "" || reputation == string(model.ReputationClean) {
		if contactFilter != "" || offset == 0 || len(result.Items) <= pageSize {
			if extra, err := ListAdminContactOnlyNumbers(ctx, query, normalized, seen); err == nil && len(extra) > 0 {
				result.Items = append(result.Items, extra...)
				sort.Slice(result.Items, func(i, j int) bool { return result.Items[i].Phone < result.Items[j].Phone })
			}
		}
	}

	if contactFilter != "" {
		filtered := result.Items[:0]
		for _, item := range result.Items {
			switch contactFilter {
			case "HAS_CONTACT_TAGS":
				if item.ContactTagCount > 0 && !item.ContactTagsSuppressed {
					filtered = append(filtered, item)
				}
			case "SUPPRESSED":
				if item.ContactTagsSuppressed {
					filtered = append(filtered, item)
				}
			}
		}
		result.Items = filtered
	}

	if contactFilter != "" || !MongoConnected || MongoDB == nil {
		result.Items = result.Items[min(offset, len(result.Items)):]
	}
	result.More = len(result.Items) > pageSize
	if result.More {
		result.Items = result.Items[:pageSize]
	}
	return result, nil
}
