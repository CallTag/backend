package helper

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/CallTag/backend/model"
)

// MaxContactTagRunes adalah panjang maksimal nama tag hasil sinkronisasi buku kontak.
const MaxContactTagRunes = 40

func extractDigitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func canonicalDigitSuffix(digits string) string {
	if strings.HasPrefix(digits, "62") && len(digits) > 4 {
		return digits[2:]
	}
	if strings.HasPrefix(digits, "0") && len(digits) > 4 {
		return digits[1:]
	}
	return digits
}

// NormalizeContactTag membersihkan dan memvalidasi satu pasangan nomor + nama kontak sebelum disimpan.
func NormalizeContactTag(rawPhone, rawLabel string) (phoneE164, displayTag, normalizedTag string, ok bool) {
	phoneE164 = NormalizePhoneID(rawPhone)
	if !strings.HasPrefix(phoneE164, "+") {
		return "", "", "", false
	}
	phoneDigits := strings.TrimPrefix(phoneE164, "+")
	if len(phoneDigits) < 8 || len(phoneDigits) > 15 {
		return "", "", "", false
	}

	clean := strings.Join(strings.Fields(strings.TrimSpace(rawLabel)), " ")
	if utf8.RuneCountInString(clean) < 2 {
		return "", "", "", false
	}
	if utf8.RuneCountInString(clean) > MaxContactTagRunes {
		runes := []rune(clean)
		clean = strings.TrimSpace(string(runes[:MaxContactTagRunes]))
	}
	if utf8.RuneCountInString(clean) < 2 {
		return "", "", "", false
	}

	letterCount := 0
	for _, r := range clean {
		if unicode.IsLetter(r) {
			letterCount++
		}
	}
	if letterCount < 2 {
		return "", "", "", false
	}

	labelDigits := extractDigitsOnly(clean)
	if labelDigits != "" && len(labelDigits) >= 7 {
		if labelDigits == phoneDigits || canonicalDigitSuffix(labelDigits) == canonicalDigitSuffix(phoneDigits) {
			return "", "", "", false
		}
	}

	// Lewati nama kontak yang memuat PII sensitif (email, NIK, nomor rekening, nomor telepon).
	if SanitizeCommentPII(clean) != clean {
		return "", "", "", false
	}

	return phoneE164, clean, strings.ToLower(clean), true
}

// MergeTagCounts menggabungkan dua daftar TagCount secara case-insensitive & bebas spasi ganda tanpa duplikasi.
func MergeTagCounts(primary, secondary []model.TagCount, maxTags int) []model.TagCount {
	type bucket struct {
		total   int
		bestTag string
		bestCnt int
	}
	grouped := make(map[string]*bucket)

	ingest := func(items []model.TagCount) {
		for _, item := range items {
			clean := strings.Join(strings.Fields(strings.TrimSpace(item.Tag)), " ")
			if clean == "" || item.Count <= 0 {
				continue
			}
			key := strings.ToLower(clean)
			b, exists := grouped[key]
			if !exists {
				grouped[key] = &bucket{total: item.Count, bestTag: clean, bestCnt: item.Count}
				continue
			}
			b.total += item.Count
			if item.Count > b.bestCnt || (item.Count == b.bestCnt && clean < b.bestTag) {
				b.bestTag = clean
				b.bestCnt = item.Count
			}
		}
	}

	ingest(primary)
	ingest(secondary)

	if len(grouped) == 0 {
		return []model.TagCount{}
	}

	out := make([]model.TagCount, 0, len(grouped))
	for _, b := range grouped {
		out = append(out, model.TagCount{Tag: b.bestTag, Count: b.total})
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
	if maxTags > 0 && len(out) > maxTags {
		out = out[:maxTags]
	}
	return out
}

