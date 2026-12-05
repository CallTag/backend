package helper

import (
	"testing"

	"github.com/CallTag/backend/model"
)

func TestNormalizeContactTag(t *testing.T) {
	tests := []struct {
		name     string
		phone    string
		label    string
		wantOK   bool
		wantE164 string
		wantTag  string
		wantNorm string
	}{
		{
			name:     "valid indonesian mobile collapses spaces",
			phone:    "0812-3456-7890",
			label:    "  Budi   TI  5A ",
			wantOK:   true,
			wantE164: "+6281234567890",
			wantTag:  "Budi TI 5A",
			wantNorm: "budi ti 5a",
		},
		{
			name:   "rejects emergency short code",
			phone:  "112",
			label:  "Darurat Nasional",
			wantOK: false,
		},
		{
			name:   "rejects digits-only or single letter label",
			phone:  "081234567890",
			label:  "A",
			wantOK: false,
		},
		{
			name:   "rejects phone digits used as contact name",
			phone:  "081234567890",
			label:  "No 081234567890",
			wantOK: false,
		},
		{
			name:   "rejects email PII inside label",
			phone:  "081234567890",
			label:  "Budi budi@kampus.ac.id",
			wantOK: false,
		},
		{
			name:   "rejects 16-digit NIK inside label",
			phone:  "081234567890",
			label:  "Budi 3201234567890001",
			wantOK: false,
		},
		{
			name:     "truncates over 40 runes cleanly",
			phone:    "+6281311223344",
			label:    "Pak Dosen Pembimbing Skripsi Teknik Informatika Unpas",
			wantOK:   true,
			wantE164: "+6281311223344",
			wantTag:  "Pak Dosen Pembimbing Skripsi Teknik Info",
			wantNorm: "pak dosen pembimbing skripsi teknik info",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e164, display, norm, ok := NormalizeContactTag(tc.phone, tc.label)
			if ok != tc.wantOK {
				t.Fatalf("ok=%v want=%v (e164=%q display=%q)", ok, tc.wantOK, e164, display)
			}
			if !ok {
				return
			}
			if e164 != tc.wantE164 || display != tc.wantTag || norm != tc.wantNorm {
				t.Fatalf("got (%q, %q, %q) want (%q, %q, %q)", e164, display, norm, tc.wantE164, tc.wantTag, tc.wantNorm)
			}
		})
	}
}

func TestMergeTagCountsDeduplicatesCaseInsensitively(t *testing.T) {
	primary := []model.TagCount{
		{Tag: "Budi TI", Count: 2},
		{Tag: "Kurir Paket", Count: 1},
	}
	secondary := []model.TagCount{
		{Tag: "budi  ti", Count: 3},
		{Tag: "Mas Budi", Count: 4},
	}
	merged := MergeTagCounts(primary, secondary, 50)
	if len(merged) != 3 {
		t.Fatalf("expected 3 deduplicated tags, got %+v", merged)
	}
	if merged[0].Tag != "budi ti" || merged[0].Count != 5 {
		t.Fatalf("expected budi ti with combined count 5, got %+v", merged[0])
	}
	if merged[1].Tag != "Mas Budi" || merged[1].Count != 4 {
		t.Fatalf("expected Mas Budi count 4 second, got %+v", merged[1])
	}
}
