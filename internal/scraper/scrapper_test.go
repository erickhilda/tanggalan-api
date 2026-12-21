package scraper

import (
	"fmt"
	"os"
	"reflect"
	"regexp"
	"testing"
	"time"
)

func TestExpandDateText(t *testing.T) {
	tests := []struct {
		name string
		text string
		year int
		want []string
	}{
		{
			name: "single date",
			text: "1 Januari",
			year: 2025,
			want: []string{"2025-01-01"},
		},
		{
			name: "same month range with spaces",
			text: "10 - 11 April",
			year: 2025,
			want: []string{"2025-04-10", "2025-04-11"},
		},
		{
			name: "same month dan list",
			text: "28 dan 29 Februari",
			year: 2024,
			want: []string{"2024-02-28", "2024-02-29"},
		},
		{
			name: "cross month range",
			text: "31 Maret-1 April",
			year: 2025,
			want: []string{"2025-03-31", "2025-04-01"},
		},
		{
			name: "cross month range with spaces",
			text: "31 Maret - 1 April",
			year: 2025,
			want: []string{"2025-03-31", "2025-04-01"},
		},
		{
			name: "comma and dan list",
			text: "2, 3, 4, dan 7 April",
			year: 2025,
			want: []string{"2025-04-02", "2025-04-03", "2025-04-04", "2025-04-07"},
		},
		{
			name: "compact comma list from OCR",
			text: "2,3,4,dan 7 April",
			year: 2025,
			want: []string{"2025-04-02", "2025-04-03", "2025-04-04", "2025-04-07"},
		},
		{
			name: "invalid leap day skipped",
			text: "28 dan 29 Februari",
			year: 2025,
			want: []string{"2025-02-28"},
		},
		{
			name: "OCR lookalike digit 1 as J",
			text: "J Januari",
			year: 2027,
			want: []string{"2027-01-01"},
		},
		{
			name: "OCR lookalike digit 1 in cross-month range",
			text: "31 Maret-l April",
			year: 2025,
			want: []string{"2025-03-31", "2025-04-01"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := expandDateText(tt.text, tt.year)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("expandDateText(%q, %d) = %v, want %v", tt.text, tt.year, got, tt.want)
			}
		})
	}
}

func TestParseEventsFromFileTestPDF(t *testing.T) {
	start := time.Now()
	events, err := ParseEventsFromFile("../../test.pdf", 2025)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("ParseEventsFromFile returned error: %v", err)
	}
	t.Logf("parsed %d events from test.pdf in %s", len(events), elapsed)

	expected := []struct {
		date     string
		title    string
		national bool
	}{
		{"2025-01-01", "Tahun Baru 2025 Masehi", true},
		{"2025-01-27", "Isra Mikraj Nabi Muhammad S.A.W.", true},
		{"2025-01-29", "Tahun Baru Imlek 2576 Kongzili", true},
		{"2025-03-29", "Hari Suci Nyepi (Tahun Baru Saka 1947)", true},
		{"2025-03-31", "Idul Fitri 1446 Hijriah", true},
		{"2025-04-01", "Idul Fitri 1446 Hijriah", true},
		{"2025-04-18", "Wafat Yesus Kristus", true},
		{"2025-04-20", "Kebangkitan Yesus Kristus (Paskah)", true},
		{"2025-05-01", "Hari Buruh Internasional", true},
		{"2025-05-12", "Hari Raya Waisak 2569 BE", true},
		{"2025-05-29", "Kenaikan Yesus Kristus", true},
		{"2025-06-01", "Hari Lahir Pancasila", true},
		{"2025-06-06", "Idul Adha 1446 Hijriah", true},
		{"2025-06-27", "1 Muharam Tahun Baru Islam 1447 Hijriah", true},
		{"2025-08-17", "Proklamasi Kemerdekaan", true},
		{"2025-09-05", "Maulid Nabi Muhammad S.A.W.", true},
		{"2025-12-25", "Kelahiran Yesus Kristus", true},
		{"2025-01-28", "Tahun Baru Imlek 2576 Kongzili", false},
		{"2025-03-28", "Hari Suci Nyepi (Tahun Baru Saka 1947)", false},
		{"2025-04-02", "Idul Fitri 1446 Hijriah", false},
		{"2025-04-03", "Idul Fitri 1446 Hijriah", false},
		{"2025-04-04", "Idul Fitri 1446 Hijriah", false},
		{"2025-04-07", "Idul Fitri 1446 Hijriah", false},
		{"2025-05-13", "Hari Raya Waisak 2569 BE", false},
		{"2025-05-30", "Kenaikan Yesus Kristus", false},
		{"2025-06-09", "Idul Adha 1446 Hijriah", false},
		{"2025-12-26", "Kelahiran Yesus Kristus", false},
	}

	if len(events) != len(expected) {
		t.Fatalf("expected %d events, got %d: %+v", len(expected), len(events), events)
	}

	gotMap := make(map[string]string, len(events))
	for _, e := range events {
		key := fmt.Sprintf("%s|%t", e.Date, e.IsNationalHoliday)
		if _, exists := gotMap[key]; exists {
			t.Errorf("duplicate event key %s", key)
		}
		gotMap[key] = e.Title

		if regexp.MustCompile(`(?i)\b(senin|selasa|rabu|kamis|jumat|sabtu|minggu)\b`).MatchString(e.Title) {
			t.Errorf("day name leaked into title: %q", e.Title)
		}
	}

	for _, want := range expected {
		key := fmt.Sprintf("%s|%t", want.date, want.national)
		gotTitle, ok := gotMap[key]
		if !ok {
			t.Errorf("missing event %s (%s)", key, want.title)
			continue
		}
		if gotTitle != want.title {
			t.Errorf("event %s title = %q, want %q", key, gotTitle, want.title)
		}
	}
}

func TestParseEventsFromFile2026And2027(t *testing.T) {
	type wantEvent struct {
		date     string
		national bool
	}

	cases := []struct {
		name string
		file string
		year int
		want []wantEvent
	}{
		{
			name: "SKB 2026",
			file: "../../SKB Libur Nasional dan Cuti Bersama Tahun 2026.pdf",
			year: 2026,
			want: []wantEvent{
				{"2026-01-01", true}, {"2026-01-16", true}, {"2026-02-17", true},
				{"2026-03-19", true}, {"2026-03-21", true}, {"2026-03-22", true},
				{"2026-04-03", true}, {"2026-04-05", true}, {"2026-05-01", true},
				{"2026-05-14", true}, {"2026-05-27", true}, {"2026-05-31", true},
				{"2026-06-01", true}, {"2026-06-16", true}, {"2026-08-17", true},
				{"2026-08-25", true}, {"2026-12-25", true},
				{"2026-02-16", false}, {"2026-03-18", false}, {"2026-03-20", false},
				{"2026-03-23", false}, {"2026-03-24", false}, {"2026-05-15", false},
				{"2026-05-28", false}, {"2026-12-24", false},
			},
		},
		{
			name: "SKB 2027",
			file: "../../SKB Libur Nasional dan Cuti Bersama Tahun 2027.pdf",
			year: 2027,
			want: []wantEvent{
				{"2027-01-01", true}, {"2027-01-05", true}, {"2027-02-06", true},
				{"2027-03-08", true}, {"2027-03-10", true}, {"2027-03-11", true},
				{"2027-03-26", true}, {"2027-03-28", true}, {"2027-05-01", true},
				{"2027-05-06", true}, {"2027-05-17", true}, {"2027-05-20", true},
				{"2027-06-01", true}, {"2027-06-06", true}, {"2027-08-15", true},
				{"2027-08-17", true}, {"2027-12-25", true}, {"2027-12-26", true},
				{"2027-02-05", false}, {"2027-03-09", false}, {"2027-03-12", false},
				{"2027-03-15", false}, {"2027-03-25", false}, {"2027-05-18", false},
				{"2027-05-19", false}, {"2027-12-24", false},
			},
		},
	}

	dayLeakRe := regexp.MustCompile(`(?i)\b(senin|selasa|rabu|kamis|jumat|sabtu|minggu)\b`)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := os.Stat(tc.file); os.IsNotExist(err) {
				t.Skipf("optional fixture %s not present", tc.file)
			}
			start := time.Now()
			events, err := ParseEventsFromFile(tc.file, tc.year)
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("ParseEventsFromFile returned error: %v", err)
			}
			t.Logf("parsed %d events from %s in %s", len(events), tc.name, elapsed)

			if len(events) != len(tc.want) {
				t.Fatalf("expected %d events, got %d: %+v", len(tc.want), len(events), events)
			}

			gotSet := make(map[string]string, len(events))
			for _, e := range events {
				key := fmt.Sprintf("%s|%t", e.Date, e.IsNationalHoliday)
				if _, dup := gotSet[key]; dup {
					t.Errorf("duplicate event key %s", key)
				}
				gotSet[key] = e.Title
				if dayLeakRe.MatchString(e.Title) {
					t.Errorf("day name leaked into title: %q", e.Title)
				}
			}

			for _, w := range tc.want {
				key := fmt.Sprintf("%s|%t", w.date, w.national)
				if _, ok := gotSet[key]; !ok {
					t.Errorf("missing expected event %s", key)
				}
			}
		})
	}
}
