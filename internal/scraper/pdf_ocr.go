package scraper

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

const (
	ocrDPI           = 200
	visualLineTolY   = 16
	segmentGapX      = 25
	maxTableGapY     = 100
	ocrWorkerCount   = 4
	ocrTesseractArgs = "4" // psm 4 keeps table rows; psm 6 drops rows crossed by grid lines
)

type ocrWord struct {
	Left   int
	Top    int
	Width  int
	Height int
	Text   string
}

type visualLine struct {
	Top   int
	Words []ocrWord
}

type rawTableRow struct {
	Date              string
	Title             string
	IsNationalHoliday bool
}

var (
	tableHeaderNoRe = regexp.MustCompile(`(?i)^no\.?$`)
	rowNumberRe     = regexp.MustCompile(`^\d+[\.\)]?$`)
)

// parseScannedPDF renders the PDF pages with Ghostscript (or pdftoppm) and runs
// Tesseract TSV OCR, then parses the coordinate table into holiday entries.
func parseScannedPDF(filePath string, year int) ([]Holiday, error) {
	tmpDir, err := os.MkdirTemp("", "tanggalan-skb-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create OCR temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	pageFiles, err := renderPDFPages(filePath, tmpDir)
	if err != nil {
		return nil, err
	}
	if len(pageFiles) == 0 {
		return nil, fmt.Errorf("no pages rendered from %s", filePath)
	}

	lang := detectTesseractLang()
	pages, err := ocrPages(pageFiles, lang)
	if err != nil {
		return nil, err
	}

	parser := tableParser{year: year, isNational: true}
	for _, words := range pages {
		parser.processPage(words)
	}
	return parser.events, nil
}

func renderPDFPages(filePath, tmpDir string) ([]string, error) {
	outputPattern := filepath.Join(tmpDir, "page-%d.png")
	if gsPath, err := exec.LookPath("gs"); err == nil {
		cmd := exec.Command(gsPath,
			"-q", "-dNOPAUSE", "-dBATCH",
			"-sDEVICE=pnggray",
			fmt.Sprintf("-r%d", ocrDPI),
			"-sOutputFile="+outputPattern,
			filePath,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("ghostscript failed: %w: %s", err, strings.TrimSpace(string(out)))
		}
		return sortedPageFiles(tmpDir)
	}

	if pdftoppmPath, err := exec.LookPath("pdftoppm"); err == nil {
		prefix := filepath.Join(tmpDir, "page")
		cmd := exec.Command(pdftoppmPath,
			"-png", "-gray",
			"-r", strconv.Itoa(ocrDPI),
			filePath, prefix,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("pdftoppm failed: %w: %s", err, strings.TrimSpace(string(out)))
		}
		return sortedPageFiles(tmpDir)
	}

	return nil, fmt.Errorf("no PDF renderer available: install ghostscript (gs) or pdftoppm")
}

func sortedPageFiles(tmpDir string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(tmpDir, "page-*.png"))
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool {
		return pageNumberFromFile(files[i]) < pageNumberFromFile(files[j])
	})
	return files, nil
}

func pageNumberFromFile(path string) int {
	base := strings.TrimSuffix(filepath.Base(path), ".png")
	base = strings.TrimPrefix(base, "page-")
	n, _ := strconv.Atoi(base)
	return n
}

func detectTesseractLang() string {
	out, err := exec.Command("tesseract", "--list-langs").CombinedOutput()
	if err != nil {
		return "eng"
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) == "ind" {
			return "ind"
		}
	}
	return "eng"
}

func ocrPages(pageFiles []string, lang string) ([][]ocrWord, error) {
	results := make([][]ocrWord, len(pageFiles))
	errs := make([]error, len(pageFiles))

	workers := ocrWorkerCount
	if procs := runtime.GOMAXPROCS(0); workers > procs {
		workers = procs
	}
	if workers > len(pageFiles) {
		workers = len(pageFiles)
	}
	if workers < 1 {
		workers = 1
	}
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup

	for i, pageFile := range pageFiles {
		wg.Add(1)
		go func(idx int, path string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			words, err := ocrPage(path, lang)
			results[idx] = words
			errs[idx] = err
		}(i, pageFile)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			return nil, fmt.Errorf("OCR failed on page %d: %w", i+1, err)
		}
	}
	return results, nil
}

func ocrPage(pngPath, lang string) ([]ocrWord, error) {
	cmd := exec.Command("tesseract", pngPath, "stdout", "-l", lang, "--psm", ocrTesseractArgs, "tsv")
	cmd.Env = append(os.Environ(), "OMP_THREAD_LIMIT=1")
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("tesseract: %w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("tesseract: %w", err)
	}

	var words []ocrWord
	lines := strings.Split(string(out), "\n")
	for i, line := range lines {
		if i == 0 || strings.TrimSpace(line) == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) < 12 {
			continue
		}
		text := strings.TrimSpace(cols[11])
		if text == "" || isJunkOCRToken(text) {
			continue
		}
		left, err1 := strconv.Atoi(cols[6])
		top, err2 := strconv.Atoi(cols[7])
		width, err3 := strconv.Atoi(cols[8])
		height, err4 := strconv.Atoi(cols[9])
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			continue
		}
		words = append(words, ocrWord{
			Left: left, Top: top, Width: width, Height: height, Text: text,
		})
	}
	return words, nil
}

func isJunkOCRToken(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return true
	}
	if t == "-" || t == "–" || t == "—" {
		return false
	}
	for _, r := range t {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func groupVisualLines(words []ocrWord) []visualLine {
	if len(words) == 0 {
		return nil
	}
	sorted := append([]ocrWord(nil), words...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Top != sorted[j].Top {
			return sorted[i].Top < sorted[j].Top
		}
		return sorted[i].Left < sorted[j].Left
	})

	lines := make([]visualLine, 0)
	for _, word := range sorted {
		if len(lines) == 0 || absInt(word.Top-lines[len(lines)-1].Top) > visualLineTolY {
			lines = append(lines, visualLine{Top: word.Top, Words: []ocrWord{word}})
			continue
		}
		line := &lines[len(lines)-1]
		line.Words = append(line.Words, word)
	}
	for i := range lines {
		sort.SliceStable(lines[i].Words, func(a, b int) bool {
			return lines[i].Words[a].Left < lines[i].Words[b].Left
		})
	}
	return lines
}

func lineText(line visualLine) string {
	parts := make([]string, 0, len(line.Words))
	for _, word := range line.Words {
		parts = append(parts, word.Text)
	}
	return strings.Join(parts, " ")
}

func detectSectionHeading(text string) (bool, bool) {
	lower := strings.ToLower(strings.Join(strings.Fields(text), " "))
	if lower == "" {
		return false, false
	}
	hasNational := strings.Contains(lower, "hari libur nasional")
	hasCuti := strings.Contains(lower, "cuti bersama")
	if hasNational && hasCuti {
		return false, false
	}
	if hasNational {
		return true, true
	}
	if hasCuti {
		return true, false
	}
	return false, false
}

func detectTableHeader(line visualLine) ([4]int, bool) {
	var centers [4]int
	var found [4]bool
	for _, word := range line.Words {
		norm := strings.ToLower(strings.Trim(word.Text, ".,:;"))
		switch {
		case tableHeaderNoRe.MatchString(norm):
			centers[0] = word.Left + word.Width/2
			found[0] = true
		case norm == "tanggal":
			centers[1] = word.Left + word.Width/2
			found[1] = true
		case norm == "hari":
			centers[2] = word.Left + word.Width/2
			found[2] = true
		case norm == "keterangan":
			centers[3] = word.Left + word.Width/2
			found[3] = true
		}
	}
	for _, ok := range found {
		if !ok {
			return centers, false
		}
	}
	return centers, true
}

// refineColumnBounds uses the coordinate gaps in table rows to place boundaries
// between the header columns detected above. Header centers give the search
// windows, while actual row word extents locate the whitespace gutters.
func refineColumnBounds(lines []visualLine, centers [4]int) [3]int {
	coarse := [3]int{
		(centers[0] + centers[1]) / 2,
		(centers[1] + centers[2]) / 2,
		(centers[2] + centers[3]) / 2,
	}

	intervals := make([][2]int, 0)
	for _, line := range lines {
		if !isRowLikeLine(line, coarse[0]) {
			continue
		}
		for _, word := range line.Words {
			intervals = append(intervals, [2]int{word.Left, word.Left + word.Width})
		}
	}
	if len(intervals) == 0 {
		return coarse
	}

	bounds := coarse
	for i := range 3 {
		lo, hi := centers[i], centers[i+1]
		if gapStart, gapEnd, ok := largestUncoveredGap(intervals, lo, hi); ok && gapEnd-gapStart >= 6 {
			bounds[i] = (gapStart + gapEnd) / 2
		}
	}
	return bounds
}

func isRowLikeLine(line visualLine, noTanggalBound int) bool {
	for _, word := range line.Words {
		center := word.Left + word.Width/2
		if center < noTanggalBound && rowNumberRe.MatchString(word.Text) {
			return true
		}
	}
	return false
}

func largestUncoveredGap(intervals [][2]int, lo, hi int) (int, int, bool) {
	type interval struct{ start, end int }
	clipped := make([]interval, 0, len(intervals))
	for _, iv := range intervals {
		start, end := iv[0], iv[1]
		if end <= lo || start >= hi {
			continue
		}
		if start < lo {
			start = lo
		}
		if end > hi {
			end = hi
		}
		clipped = append(clipped, interval{start, end})
	}
	if len(clipped) == 0 {
		return 0, 0, false
	}
	sort.Slice(clipped, func(i, j int) bool { return clipped[i].start < clipped[j].start })

	bestStart, bestEnd := 0, 0
	cursor := lo
	for _, iv := range clipped {
		if iv.start > cursor && iv.start-cursor > bestEnd-bestStart {
			bestStart, bestEnd = cursor, iv.start
		}
		if iv.end > cursor {
			cursor = iv.end
		}
	}
	if hi > cursor && hi-cursor > bestEnd-bestStart {
		bestStart, bestEnd = cursor, hi
	}
	return bestStart, bestEnd, bestEnd > bestStart
}

type wordSegment struct {
	Left  int
	Right int
	Text  string
}

func splitLineSegments(line visualLine) []wordSegment {
	if len(line.Words) == 0 {
		return nil
	}
	segments := make([]wordSegment, 0)
	current := wordSegment{Left: line.Words[0].Left, Right: line.Words[0].Left + line.Words[0].Width, Text: line.Words[0].Text}
	for _, word := range line.Words[1:] {
		gap := word.Left - current.Right
		if gap > segmentGapX {
			segments = append(segments, current)
			current = wordSegment{Left: word.Left, Right: word.Left + word.Width, Text: word.Text}
			continue
		}
		current.Right = word.Left + word.Width
		current.Text += " " + word.Text
	}
	segments = append(segments, current)
	return segments
}

func columnForX(x int, bounds [3]int) int {
	switch {
	case x < bounds[0]:
		return 0
	case x < bounds[1]:
		return 1
	case x < bounds[2]:
		return 2
	default:
		return 3
	}
}

type tableParser struct {
	year       int
	bounds     [3]int
	hasBounds  bool
	isNational bool
	events     []Holiday
}

func (p *tableParser) processPage(words []ocrWord) {
	lines := groupVisualLines(words)
	var currentRow *rawTableRow
	lastTableY := 0

	finalizeRow := func() {
		if currentRow == nil {
			return
		}
		dateText := cleanCellText(currentRow.Date)
		title := cleanCellText(currentRow.Title)
		if dateText != "" && title != "" {
			for _, date := range expandDateText(dateText, p.year) {
				p.events = append(p.events, Holiday{
					Date:              date,
					Title:             title,
					IsNationalHoliday: currentRow.IsNationalHoliday,
				})
			}
		}
		currentRow = nil
	}

	for lineIndex, line := range lines {
		if found, national := detectSectionHeading(lineText(line)); found {
			finalizeRow()
			p.isNational = national
			lastTableY = 0
			continue
		}
		if centers, ok := detectTableHeader(line); ok {
			finalizeRow()
			p.bounds = refineColumnBounds(lines[lineIndex+1:], centers)
			p.hasBounds = true
			lastTableY = line.Top
			continue
		}
		if !p.hasBounds {
			continue
		}
		if lastTableY > 0 && line.Top-lastTableY > maxTableGapY {
			break
		}

		cells := [4]string{}
		hasNoColumn := false
		for _, segment := range splitLineSegments(line) {
			center := (segment.Left + segment.Right) / 2
			col := columnForX(center, p.bounds)
			if col == 0 {
				hasNoColumn = true
			}
			if cells[col] != "" {
				cells[col] += " "
			}
			cells[col] += segment.Text
		}

		if hasNoColumn {
			finalizeRow()
			currentRow = &rawTableRow{
				Date:              cells[1],
				Title:             cells[3],
				IsNationalHoliday: p.isNational,
			}
			lastTableY = line.Top
			continue
		}
		if currentRow != nil {
			if cells[1] != "" {
				if currentRow.Date != "" {
					currentRow.Date += " "
				}
				currentRow.Date += cells[1]
			}
			if cells[3] != "" {
				if currentRow.Title != "" {
					currentRow.Title += " "
				}
				currentRow.Title += cells[3]
			}
			lastTableY = line.Top
		}
	}
	finalizeRow()
}

func cleanCellText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
