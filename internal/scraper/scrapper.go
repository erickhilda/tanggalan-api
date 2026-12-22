package scraper

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ledongthuc/pdf"

	db "tanggalan-api/internal/database"
)

type Holiday struct {
	Date              string `json:"date"`
	Title             string `json:"title"`
	IsNationalHoliday bool   `json:"is_national_holiday"`
}

func generateDateList(startDayStr, endDayStr, monthStr, yearStr string) []string {
	var result []string

	inputLayout := "2 January 2006"
	outputLayout := "2006-01-02"

	startDateStr := fmt.Sprintf("%s %s %s", startDayStr, monthStr, yearStr)
	endDateStr := fmt.Sprintf("%s %s %s", endDayStr, monthStr, yearStr)

	startDate, err1 := time.Parse(inputLayout, startDateStr)
	endDate, err2 := time.Parse(inputLayout, endDateStr)
	if err1 != nil || err2 != nil {
		return result
	}

	for d := startDate; !d.After(endDate); d = d.AddDate(0, 0, 1) {
		result = append(result, d.Format(outputLayout))
	}

	return result
}

func expandDateRange(text, currentMonth string, currentYear int) []string {
	if dates := expandDateText(text, currentYear); len(dates) > 0 {
		return dates
	}
	if currentMonth != "" {
		return expandDateText(strings.TrimSpace(text+" "+currentMonth), currentYear)
	}
	return nil
}

func readPdfText(filepath string) (string, error) {
	f, r, err := pdf.Open(filepath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	var buf strings.Builder
	totalPage := r.NumPage()

	for pageIndex := 1; pageIndex <= totalPage; pageIndex++ {
		p := r.Page(pageIndex)
		if p.V.IsNull() {
			continue
		}
		txt, err := p.GetPlainText(nil)
		if err != nil {
			return "", err
		}
		buf.WriteString(txt)
		buf.WriteString("\n")
	}
	return buf.String(), nil
}

func hasMeaningfulPDFText(text string) bool {
	trimmed := strings.TrimSpace(text)
	if len(trimmed) < 20 {
		return false
	}
	return indonesianMonthRe.MatchString(trimmed)
}

var (
	textCrossMonthRe   = regexp.MustCompile(`(?i)(\d{1,2}\s+[a-z]+\s*-\s*\d{1,2}\s+[a-z]+)`)
	textSingleMonthRe  = regexp.MustCompile(`(?i)(\d{1,2}(?:\s*(?:,|-|\bdan\b)\s*\d{1,2})*)\s+(januari|februari|maret|april|mei|juni|juli|agustus|september|oktober|november|desember)\b`)
	indonesianDayNames = map[string]bool{
		"senin": true, "selasa": true, "rabu": true, "kamis": true,
		"jumat": true, "jum'at": true, "sabtu": true, "minggu": true,
	}
)

func parsePDFText(text string, year int) []Holiday {
	events := []Holiday{}
	isNationalHoliday := true

	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if found, national := detectSectionHeading(line); found {
			isNationalHoliday = national
			continue
		}

		var datePart, titlePart string
		if loc := textCrossMonthRe.FindStringIndex(line); loc != nil {
			datePart = line[loc[0]:loc[1]]
			titlePart = strings.TrimSpace(line[loc[1]:])
		} else if match := textSingleMonthRe.FindStringSubmatchIndex(line); match != nil {
			datePart = line[match[2]:match[3]] + " " + line[match[4]:match[5]]
			titlePart = strings.TrimSpace(line[match[1]:])
		} else {
			continue
		}

		titlePart = strings.TrimLeft(titlePart, " \t-:|")
		titlePart = stripLeadingDayNames(titlePart)
		titlePart = strings.Join(strings.Fields(titlePart), " ")
		if len(titlePart) < 4 {
			continue
		}

		national := isNationalHoliday
		if strings.Contains(strings.ToLower(titlePart), "cuti bersama") {
			national = false
		}

		for _, date := range expandDateText(datePart, year) {
			events = append(events, Holiday{
				Date:              date,
				Title:             titlePart,
				IsNationalHoliday: national,
			})
		}
	}

	return events
}

func stripLeadingDayNames(title string) string {
	fields := strings.Fields(title)
	consumedDay := false
	i := 0
	for i < len(fields) {
		trimmed := strings.Trim(fields[i], ".,;:()")
		lower := strings.ToLower(trimmed)
		if isDayNameToken(lower) {
			consumedDay = true
			i++
			continue
		}
		if consumedDay && (lower == "dan" || lower == "s.d" || lower == "s/d" || fields[i] == "&") {
			i++
			continue
		}
		if trimmed == "" && consumedDay {
			i++
			continue
		}
		break
	}
	return strings.Join(fields[i:], " ")
}

func isDayNameToken(token string) bool {
	if token == "" {
		return false
	}
	if indonesianDayNames[token] {
		return true
	}
	parts := strings.Split(token, "-")
	if len(parts) > 1 {
		for _, part := range parts {
			if !indonesianDayNames[strings.TrimSpace(part)] {
				return false
			}
		}
		return true
	}
	return false
}

// ParseEventsFromFile extracts holiday events from a SKB 3 Menteri PDF or text
// file. Text-based PDFs use the embedded text layer; scanned PDFs fall back to
// Tesseract TSV OCR and coordinate-based table parsing.
func ParseEventsFromFile(filePath string, year int) ([]Holiday, error) {
	if strings.EqualFold(filepath.Ext(filePath), ".pdf") {
		text, textErr := readPdfText(filePath)
		if textErr == nil && hasMeaningfulPDFText(text) {
			events := parsePDFText(text, year)
			if len(events) > 0 {
				return events, nil
			}
		}
		events, ocrErr := parseScannedPDF(filePath, year)
		if ocrErr != nil {
			if textErr != nil {
				return nil, fmt.Errorf("failed to read PDF text and OCR failed: text=%v ocr=%w", textErr, ocrErr)
			}
			return nil, ocrErr
		}
		return events, nil
	}

	bytes, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to read file: %w", err)
	}
	return parsePDFText(string(bytes), year), nil
}

type EventInserter interface {
	InsertEvent(ctx context.Context, arg db.InsertEventParams) error
}

func SyncEventsFromFile(ctx context.Context, q EventInserter, filePath string, year int) (string, error) {
	log.Printf("Parsing file: %s...", filePath)

	events, err := ParseEventsFromFile(filePath, year)
	if err != nil {
		return "failed", err
	}
	if len(events) == 0 {
		log.Printf("Warning: No events parsed from file. Ensure the text format matches the expected pattern.")
	}

	inserted := 0
	for _, e := range events {
		t, err := time.Parse("2006-01-02", e.Date)
		if err != nil {
			log.Printf("Invalid date format: %s", e.Date)
			continue
		}

		insertErr := q.InsertEvent(ctx, db.InsertEventParams{
			Title:             e.Title,
			Date:              t.Format("2006-01-02"),
			IsNationalHoliday: e.IsNationalHoliday,
		})
		if insertErr != nil {
			log.Printf("Failed to insert event %s on %s: %v", e.Title, e.Date, insertErr)
		} else {
			inserted++
		}
	}

	return fmt.Sprintf("success, inserted %d events", inserted), nil
}
