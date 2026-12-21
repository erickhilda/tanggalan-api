package scraper

import (
	"regexp"
	"strings"
	"time"
)

var indonesianMonthNumbers = map[string]int{
	"januari":   1,
	"februari":  2,
	"maret":     3,
	"april":     4,
	"mei":       5,
	"juni":      6,
	"juli":      7,
	"agustus":   8,
	"september": 9,
	"oktober":   10,
	"november":  11,
	"desember":  12,
}

var (
	indonesianMonthRe = regexp.MustCompile(`(?i)\b(januari|februari|maret|april|mei|juni|juli|agustus|september|oktober|november|desember)\b`)
	crossMonthRangeRe = regexp.MustCompile(`(?i)(\d{1,2})\s+([a-z]+)\s*-\s*(\d{1,2})\s+([a-z]+)`)
	ocrOneBeforeMonth = regexp.MustCompile(`(?i)\b[ilj]\b(\s+(?:januari|februari|maret|april|mei|juni|juli|agustus|september|oktober|november|desember)\b)`)
	ocrStandaloneOne  = regexp.MustCompile(`\b[ilj]\b`)
	dayNumberRe       = regexp.MustCompile(`\b\d{1,2}\b`)
	dashSpacingRe     = regexp.MustCompile(`\s*-\s*`)
)

// expandDateText expands the deterministic date formats found in SKB tables.
// Supported inputs include "1 Januari", "10 - 11 April", "28 dan 29 Februari",
// "31 Maret-1 April", and "2, 3, 4, dan 7 April".
func expandDateText(text string, year int) []string {
	normalized := strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(text)), " "))
	if normalized == "" {
		return nil
	}
	normalized = strings.NewReplacer("–", "-", "—", "-", "−", "-").Replace(normalized)
	normalized = dashSpacingRe.ReplaceAllString(normalized, "-")
	normalized = ocrOneBeforeMonth.ReplaceAllString(normalized, "1$1")

	if match := crossMonthRangeRe.FindStringSubmatch(normalized); len(match) == 5 {
		startMonth, ok1 := indonesianMonthNumbers[match[2]]
		endMonth, ok2 := indonesianMonthNumbers[match[4]]
		if ok1 && ok2 {
			startDay := atoiSmall(match[1])
			endDay := atoiSmall(match[3])
			return expandCrossMonthRange(startDay, startMonth, endDay, endMonth, year)
		}
	}

	monthMatch := indonesianMonthRe.FindStringIndex(normalized)
	if monthMatch == nil {
		return nil
	}
	month := indonesianMonthNumbers[normalized[monthMatch[0]:monthMatch[1]]]

	datePart := normalized[:monthMatch[0]] + " " + normalized[monthMatch[1]:]
	datePart = ocrStandaloneOne.ReplaceAllString(datePart, "1")
	numbers := dayNumberRe.FindAllString(datePart, -1)
	if len(numbers) == 0 {
		return nil
	}

	days := make([]int, 0, len(numbers))
	for _, n := range numbers {
		days = append(days, atoiSmall(n))
	}

	if strings.Contains(datePart, "-") && len(days) == 2 {
		return expandSameMonthRange(days[0], days[1], month, year)
	}

	dates := make([]string, 0, len(days))
	seen := make(map[string]bool, len(days))
	for _, day := range days {
		d, ok := validDate(year, month, day)
		if !ok {
			continue
		}
		if seen[d] {
			continue
		}
		seen[d] = true
		dates = append(dates, d)
	}
	return dates
}

func expandCrossMonthRange(startDay, startMonth, endDay, endMonth, year int) []string {
	start, ok := validDateValue(year, startMonth, startDay)
	if !ok {
		return nil
	}
	endYear := year
	if endMonth < startMonth {
		endYear++
	}
	end, ok := validDateValue(endYear, endMonth, endDay)
	if !ok {
		return nil
	}
	if end.Before(start) {
		return nil
	}
	return datesBetween(start, end)
}

func expandSameMonthRange(startDay, endDay, month, year int) []string {
	start, ok := validDateValue(year, month, startDay)
	if !ok {
		return nil
	}
	end, ok := validDateValue(year, month, endDay)
	if !ok {
		return nil
	}
	if end.Before(start) {
		return nil
	}
	return datesBetween(start, end)
}

func datesBetween(start, end time.Time) []string {
	dates := make([]string, 0)
	for d, i := start, 0; !d.After(end) && i < 400; d, i = d.AddDate(0, 0, 1), i+1 {
		dates = append(dates, d.Format("2006-01-02"))
	}
	return dates
}

func validDate(year, month, day int) (string, bool) {
	d, ok := validDateValue(year, month, day)
	if !ok {
		return "", false
	}
	return d.Format("2006-01-02"), true
}

func validDateValue(year, month, day int) (time.Time, bool) {
	if month < 1 || month > 12 || day < 1 || day > 31 {
		return time.Time{}, false
	}
	d := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if d.Year() != year || int(d.Month()) != month || d.Day() != day {
		return time.Time{}, false
	}
	return d, true
}

func atoiSmall(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			continue
		}
		n = n*10 + int(r-'0')
	}
	return n
}
