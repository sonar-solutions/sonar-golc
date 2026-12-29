package utils

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jung-kurt/gofpdf"
)

type FileData struct {
	Results []LanguageData1 `json:"Results"`
}

type LanguageData1 struct {
	Language  string `json:"Language"`
	CodeLines int    `json:"CodeLines"`
}

type LanguageData struct {
	Language   string  `json:"Language"`
	CodeLines  int     `json:"CodeLines"`
	Percentage float64 `json:"Percentage"`
	CodeLinesF string  `json:"CodeLinesF"`
	// Excluded marks a language left out of the totals; its Percentage is then zero.
	Excluded bool `json:"Excluded,omitempty"`
	// CountedLines is how much of CodeLines counts toward the total. It differs from
	// CodeLines when some repositories exclude the language of their own; see counted.
	CountedLines int `json:"CountedLines,omitempty"`
	hasCounted   bool
}

// counted returns the language's lines that count toward the total: CountedLines when
// the per-repository recount set it, otherwise all or none of them by the global set.
func (l LanguageData) counted(excluded LanguageExclusion) int {
	if l.hasCounted {
		return l.CountedLines
	}
	if excluded.ExcludesEverywhere(l.Language) {
		return 0
	}
	return l.CodeLines
}

// PartlyExcluded reports whether some, but not all, of the language's lines count - it is
// excluded by some repositories of their own and counted in others.
func (l LanguageData) PartlyExcluded() bool {
	return l.hasCounted && !l.Excluded && l.CountedLines < l.CodeLines
}

// withCountedLines records, for each language, how many of its lines count toward the
// total, summed over the repositories' own counts.
func withCountedLines(languages []LanguageData, repoTotals []RepoTotal) []LanguageData {
	counted := CountedByLanguage(repoTotals)
	for i := range languages {
		languages[i].CountedLines = counted[languages[i].Language]
		languages[i].hasCounted = true
	}
	return languages
}

// CountedByLanguage sums, per language, the lines each repository counts.
func CountedByLanguage(repoTotals []RepoTotal) map[string]int {
	counted := make(map[string]int)
	for _, rt := range repoTotals {
		for lang, lines := range rt.CountedLanguages {
			counted[lang] += lines
		}
	}
	return counted
}

type Globalinfo struct {
	Organization           string `json:"Organization"`
	TotalLinesOfCode       string `json:"TotalLinesOfCode"`
	LargestRepository      string `json:"LargestRepository"`
	LinesOfCodeLargestRepo string `json:"LinesOfCodeLargestRepo"`
	DevOpsPlatform         string `json:"DevOpsPlatform"`
	NumberRepos            int    `json:"NumberRepos"`
	// ScanDate is the day the scan started, as 2006-01-02.
	ScanDate string `json:"ScanDate,omitempty"`
	// ExcludedLanguages is the selection the scanner counted TotalLinesOfCode under. Nil
	// in a file written before it was recorded - see LanguageExclusion.Matches.
	ExcludedLanguages []string `json:"ExcludedLanguages,omitempty"`
}

func (l *LanguageData) FormatCodeLines() {
	l.CodeLinesF = FormatCodeLines(float64(l.CodeLines))
}

func getTotalCodeLines(languages []LanguageData) int {
	total := 0
	for _, lang := range languages {
		total += lang.CodeLines
	}
	return total
}

// getCountedCodeLines returns the lines that count toward the total, over every language.
// Used for report totals and percentages.
func getCountedCodeLines(languages []LanguageData, excluded LanguageExclusion) int {
	total := 0
	for _, lang := range languages {
		total += lang.counted(excluded)
	}
	return total
}

// ReportSelection is what a report covers. The zero value is the full scan: every
// repository, counted under the languages SonarQube counts by default.
type ReportSelection struct {
	// Deselected repositories to leave out of every total.
	Deselected []DeselectedRepo
	// Excluded languages and folders to leave out of every total.
	Excluded LanguageExclusion
}

// WriteGlobalReport writes the PDF report of the results under directory. Every total, the
// language breakdown and the headline figures are derived from the selection.
func WriteGlobalReport(w io.Writer, directory string, selection ReportSelection) error {
	deselected := selection.Deselected
	deselectedSet := DeselectionKeys(deselected)

	totals, repoTotals, err := collectResultTotals(directory, deselectedSet, selection.Excluded)
	if err != nil {
		return fmt.Errorf("cannot read the result files: %w", err)
	}

	// Reading data from the GlobalReport JSON file
	ginfo, err := readGlobalInfoFromFile(filepath.Join(directory, "GlobalReport.json"))
	if err != nil {
		return err
	}

	// GlobalReport.json holds the numbers as scanned and is never rewritten here, so
	// the headline figures must be re-derived from the repositories that survived the
	// deselection. With an empty set this reproduces the scanned values.
	rawTotalLOC := ginfo.TotalLinesOfCode
	if !selection.Excluded.Matches(ginfo.ExcludedLanguages) {
		// GlobalReport.json was counted under another language selection - the defaults,
		// or an older version's - so the whole-scan figure is recounted under this one.
		_, allRepoTotals, err := collectResultTotals(directory, nil, selection.Excluded)
		if err != nil {
			return fmt.Errorf("cannot read the result files: %w", err)
		}
		rawTotalLOC = FormatCodeLines(float64(repoTotalsSum(allRepoTotals)))
	}
	nameRepositories(repoTotals, repositoryLabels(directory))
	languages := withCountedLines(rankedLanguages(totals), repoTotals)
	ginfo = AdjustGlobalInfo(ginfo, languages, repoTotals, len(deselected), selection.Excluded)

	// Named as in the table below, where a repository that shares its name is told apart.
	if largest := RankTopRepositories(repoTotals, 1); len(largest) > 0 {
		ginfo.LargestRepository = largest[0].Repo
	}

	// Repositories the analysis phase could not complete (clone timeout/failure or
	// counting error). Surfaced in the PDF so a large scan that skips a few problem
	// repos does not silently undercount. Missing file => empty list.
	skippedRepos := LoadSkippedRepos(directory)

	// Per-run repository breakdown (scanned/analyzed/archived/empty). Missing file
	// (older result sets) => nil, and the summary section renders nothing.
	scanSummary := LoadScanSummary(directory)

	keys := make([]string, 0, len(repoTotals))
	for _, repo := range repoTotals {
		keys = append(keys, repo.Key)
	}

	// Create a PDF
	return renderGlobalPDF(w, globalPDFContent{
		Languages:    languages,
		Info:         ginfo,
		SkippedRepos: skippedRepos,
		NotCounted:   LoadNotCountedRepos(directory),
		ScanSummary:  scanSummary,
		Deselected:   deselected,
		RawTotalLOC:  rawTotalLOC,
		RepoTotals:   repoTotals,
		Excluded:     selection.Excluded,
		PullRequests: LoadPullRequestReport(directory).Summarize(keys),
	})
}

// repositoryLabel is what the report calls a repository and its branch.
type repositoryLabel struct{ repo, branch string }

// repositoryLabels returns the labels by key: the names in the inventory, with the project,
// group or organization in front of a repository when another one has the same name. Empty
// when the inventory cannot be read, which leaves the names of the result files.
func repositoryLabels(directory string) map[string]repositoryLabel {
	labels := map[string]repositoryLabel{}
	spec, inventory, err := DetectPlatform(directory)
	if err != nil {
		return labels
	}
	var analysis AnalysisResult
	if err := json.Unmarshal(inventory, &analysis); err != nil {
		return labels
	}
	repositories := spec.PreferredBranches(analysis.ProjectBranches)
	sameName := map[string]int{}
	for _, repo := range repositories {
		sameName[repo.RepoSlug]++
	}
	for _, repo := range repositories {
		label := repositoryLabel{repo: repo.RepoSlug}
		if !spec.singleComponent { // a local folder has no branch
			label.branch = repo.MainBranch
		}
		if sameName[repo.RepoSlug] > 1 {
			label.repo = spec.FirstPart(repo) + "/" + repo.RepoSlug
		}
		labels[spec.DeselectionKey(repo)] = label
	}
	return labels
}

// nameRepositories gives the repositories their labels. The names they come with are those of
// the result files, where a "/" is written differently.
func nameRepositories(repoTotals []RepoTotal, labels map[string]repositoryLabel) {
	for i := range repoTotals {
		if label, ok := labels[repoTotals[i].Key]; ok {
			repoTotals[i].Repo, repoTotals[i].Branch = label.repo, label.branch
		}
	}
}

// RepoTotal is one repository's contribution to the global totals, as recovered
// from its by-language result file. CodeLines excludes the languages held out of the
// total, matching the headline LOC figure everywhere else.
type RepoTotal struct {
	Key       string
	Org       string
	Repo      string
	Branch    string
	CodeLines int
	// CountedLanguages is each language's lines that count in this repository: zero for
	// one excluded globally or by the repository itself.
	CountedLanguages map[string]int
	// TopLanguages are its largest languages, excluded ones flagged - see RankLanguageChips.
	TopLanguages []LanguageShare
}

// collectLanguageTotals walks result files and aggregates language totals.
func collectLanguageTotals(directory string) (map[string]int, error) {
	totals, _, err := collectResultTotals(directory, nil, DefaultLanguageExclusion())
	return totals, err
}

// repoTotalsSum adds up the repositories' counted lines.
func repoTotalsSum(repoTotals []RepoTotal) int {
	total := 0
	for _, rt := range repoTotals {
		total += rt.CodeLines
	}
	return total
}

// CollectResultTotals walks the per-repository result files under directory and returns
// the per-language totals plus each repository's contribution, leaving out anything in
// deselected, with each repository's contribution counted under the excluded-language
// selection. Pass nil to cover the full scan. The per-language totals always list every
// language, so a caller can still show what an excluded one amounts to.
//
// Exported so the results page computes its language breakdown from the same pass.
func CollectResultTotals(directory string, deselected DeselectionSet, excluded LanguageExclusion) (map[string]int, []RepoTotal, error) {
	return collectResultTotals(directory, deselected, excluded)
}

// collectResultTotals walks result files once and returns both the per-language
// totals and each repository's contribution, skipping any repository in deselected.
// Both come from the same pass so the language breakdown and the headline totals can
// never disagree about which repositories were counted.
func collectResultTotals(directory string, deselected DeselectionSet, excluded LanguageExclusion) (map[string]int, []RepoTotal, error) {
	ligneDeCodeParLangage := make(map[string]int)
	var repoTotals []RepoTotal

	err := filepath.Walk(directory, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !isEligibleResultFile(info, path) {
			return nil
		}

		name := info.Name()
		key, ok := DeselectionKeyFromResultFileName(name)
		if ok && deselected.Contains(key) {
			return nil
		}

		// Each repository counts under the global set plus its own exclusions.
		counted := make(map[string]int)
		repoLOC, topLanguages, err := accumulateLanguageTotalsFromFile(path, ligneDeCodeParLangage, counted, excluded.ForRepo(key))
		if err != nil {
			return err
		}

		org, repo, branch, parsed := ParseResultFileName(name)
		if !parsed {
			// file platform: Result_<Repo>.json carries no org or branch.
			repo = key
		}
		repoTotals = append(repoTotals, RepoTotal{
			Key:              key,
			Org:              org,
			Repo:             repo,
			Branch:           branch,
			CodeLines:        repoLOC,
			CountedLanguages: counted,
			TopLanguages:     topLanguages,
		})
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return ligneDeCodeParLangage, repoTotals, nil
}

// AdjustGlobalInfo re-derives the headline figures from the repositories that
// survived a deselection, counted under the excluded-language selection.
// TotalLinesOfCode and the largest-repository pair are recomputed from the filtered
// data; NumberRepos is reduced by the deselected count rather than replaced by
// len(repoTotals), so the platform-specific meaning of the scanned count is preserved.
//
// With nothing deselected and ginfo already counted under the same language selection
// it returns ginfo untouched rather than recomputing an identical value: the scan's own
// figures stay authoritative, so these features cannot shift a number on an unfiltered
// report. A GlobalReport.json that does not record its selection is recounted, because
// an older scanner may have counted languages the rows below now leave out.
func AdjustGlobalInfo(ginfo Globalinfo, languages []LanguageData, repoTotals []RepoTotal, deselectedCount int, excluded LanguageExclusion) Globalinfo {
	if deselectedCount == 0 && excluded.Matches(ginfo.ExcludedLanguages) {
		return ginfo
	}
	ginfo.ExcludedLanguages = excluded.Languages()

	// Summed over the repositories rather than the languages: each repository counted
	// under its own exclusions, which a per-language sum under the global set cannot see.
	ginfo.TotalLinesOfCode = FormatCodeLines(float64(repoTotalsSum(repoTotals)))

	maxLOC := 0
	largest := ""
	for _, rt := range repoTotals {
		if rt.CodeLines > maxLOC {
			maxLOC = rt.CodeLines
			largest = rt.Repo
		}
	}
	ginfo.LargestRepository = largest
	ginfo.LinesOfCodeLargestRepo = FormatCodeLines(float64(maxLOC))

	ginfo.NumberRepos -= deselectedCount
	if ginfo.NumberRepos < 0 {
		ginfo.NumberRepos = 0
	}
	return ginfo
}

// ParseResultFileName parses a `Result_<Org>__<Repo>__<Branch>.json` name, with or without
// its `_byfile` suffix, and returns the components.
// The double-underscore field separator keeps single `_` free to appear inside
// any component (GitLab group names, repo slugs, branch names like feat_xyz), so
// all three fields are recovered unambiguously by a fixed-N split. Returns
// ok=false when the name does not have exactly three `__`-separated segments —
// including all legacy single-`_` names from before the delimiter change, which
// are intentionally skipped and will be regenerated on the next analysis run.
func ParseResultFileName(name string) (org, repo, branch string, ok bool) {
	if !strings.HasPrefix(name, "Result_") {
		return "", "", "", false
	}
	base := strings.TrimPrefix(name, "Result_")
	base = strings.TrimSuffix(strings.TrimSuffix(base, ".json"), "_byfile")
	parts := strings.SplitN(base, "__", 3)
	if len(parts) != 3 {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

// isEligibleResultFile returns true for top-level Result_*.json files that are not _byfile.
func isEligibleResultFile(info os.FileInfo, path string) bool {
	if info.IsDir() {
		return false
	}
	name := info.Name()
	if !strings.HasPrefix(name, "Result_") {
		return false
	}
	if strings.Contains(name, "_byfile") {
		return false
	}
	return filepath.Ext(path) == ".json"
}

// accumulateLanguageTotalsFromFile parses a file and updates the totals map. It returns
// that single file's contribution to the headline LOC figure — its code lines excluding
// the languages held out of the total — and its top languages as the results page lists
// them, excluded ones flagged, for the reports' language lines; a caller tracking
// per-repository figures does not have to parse the file a second time.
//
// counted receives each language's lines that count under excluded, which is expected to
// be scoped to this file's repository with ForRepo.
func accumulateLanguageTotalsFromFile(path string, totals, counted map[string]int, excluded LanguageExclusion) (int, []LanguageShare, error) {
	fileData, err := os.ReadFile(path)
	if err != nil {
		return 0, nil, err
	}
	var data FileData
	if err := json.Unmarshal(fileData, &data); err != nil {
		return 0, nil, err
	}

	fileLOC := 0
	shares := make([]LanguageShare, 0, len(data.Results))
	for _, result := range data.Results {
		lang := strings.TrimSpace(result.Language)
		if lang == "" {
			continue
		}
		result.CodeLines -= excluded.Folders().CodeLines(lang)
		totals[lang] += result.CodeLines
		if !excluded.Excludes(lang) {
			fileLOC += result.CodeLines
			counted[lang] += result.CodeLines
		}
		shares = append(shares, LanguageShare{Language: lang, CodeLines: result.CodeLines})
	}

	return fileLOC, RankLanguageChips(shares, TopLanguagesShown, excluded), nil
}

// rankedLanguages lists the per-language totals, largest first and by name where they tie,
// so the same results always give the same report.
func rankedLanguages(totals map[string]int) []LanguageData {
	languages := make([]LanguageData, 0, len(totals))
	for lang, total := range totals {
		languages = append(languages, LanguageData{Language: lang, CodeLines: total})
	}
	sort.Slice(languages, func(i, j int) bool {
		if languages[i].CodeLines != languages[j].CodeLines {
			return languages[i].CodeLines > languages[j].CodeLines
		}
		return languages[i].Language < languages[j].Language
	})
	return languages
}

// readGlobalInfoFromFile reads Results/GlobalReport.json into Globalinfo.
func readGlobalInfoFromFile(path string) (Globalinfo, error) {
	loggers := NewLogger()
	data, err := os.ReadFile(path)
	if err != nil {
		loggers.Errorf("❌ Error reading GlobalReport.json file : %v", err)
		return Globalinfo{}, err
	}
	var g Globalinfo
	if err := json.Unmarshal(data, &g); err != nil {
		loggers.Errorf("❌ Error decoding JSON GlobalReport.json file : %v", err)
		return Globalinfo{}, err
	}
	return g, nil
}

// prepareLanguagesForPDF sorts languages descending by LOC, computes percentages and formatted values,
// and returns the sorted slice together with the maximum LOC value (for bar-width scaling).
func prepareLanguagesForPDF(languages []LanguageData, excluded LanguageExclusion) ([]LanguageData, int) {
	sort.Slice(languages, func(i, j int) bool {
		return languages[i].CodeLines > languages[j].CodeLines
	})

	maxLOC := 0
	for _, l := range languages {
		if l.CodeLines > maxLOC {
			maxLOC = l.CodeLines
		}
	}

	totalExcl := getCountedCodeLines(languages, excluded)
	for i := range languages {
		languages[i].Excluded = excluded.ExcludesEverywhere(languages[i].Language)
		if languages[i].Excluded || totalExcl == 0 {
			languages[i].Percentage = 0
		} else {
			languages[i].Percentage = float64(languages[i].counted(excluded)) / float64(totalExcl) * 100
		}
		languages[i].CodeLinesF = FormatCodeLines(float64(languages[i].CodeLines))
	}
	return languages, maxLOC
}

// languageTable is the geometry of the Language Breakdown table: its left edge, column
// widths and row height (all in mm), and the colours its bars cycle through.
type languageTable struct {
	marginL, colNum, colLang, colLOC, colPct, colBar, rowH float64
	barColors                                              [][3]int
}

func (t languageTable) width() float64 {
	return t.colNum + t.colLang + t.colLOC + t.colPct + t.colBar
}

// renderLanguageRows draws the per-language table rows, adding a page break with a continuation
// header when a row would end below pageBottom, the lowest Y the page's content may reach.
func renderLanguageRows(pdf *gofpdf.Fpdf, languages []LanguageData, maxLOC int, drawColHeaders func(),
	table languageTable, pageBottom float64) {
	for i, lang := range languages {
		if pdf.GetY()+table.rowH > pageBottom-8 {
			pdf.AddPage()
			pdf.SetFillColor(0, 115, 186)
			pdf.Rect(table.marginL, pdf.GetY(), table.width(), 7, "F")
			pdf.SetFont("Helvetica", "B", 9)
			pdf.SetTextColor(255, 255, 255)
			pdf.SetX(table.marginL + 2)
			pdf.CellFormat(table.width()-2, 7, "Language Breakdown (continued)", "", 1, "L", false, 0, "")
			pdf.Ln(1)
			drawColHeaders()
		}
		renderLanguageRow(pdf, lang, i, maxLOC, table)
	}
}

// renderLanguageRow draws a single language row in the breakdown table.
func renderLanguageRow(pdf *gofpdf.Fpdf, lang LanguageData, i, maxLOC int, table languageTable) {
	marginL, colNum, colLang, colLOC, colPct, colBar, rowH := table.marginL, table.colNum, table.colLang, table.colLOC, table.colPct, table.colBar, table.rowH
	barColors := table.barColors
	rowY := pdf.GetY()
	if i%2 == 0 {
		pdf.SetFillColor(255, 255, 255)
	} else {
		pdf.SetFillColor(244, 247, 251)
	}
	pdf.Rect(marginL, rowY, colNum+colLang+colLOC+colPct+colBar, rowH, "F")

	bc := barColors[i%len(barColors)]

	pdf.SetFont("Helvetica", "", 8)
	pdf.SetTextColor(130, 130, 140)
	pdf.SetXY(marginL, rowY)
	pdf.CellFormat(colNum, rowH, fmt.Sprintf("%d", i+1), "0", 0, "C", false, 0, "")

	langDisplay := lang.Language
	if lang.Excluded {
		langDisplay = lang.Language + " (excl.)"
	} else if lang.PartlyExcluded() {
		langDisplay = lang.Language + " (partly excl.)"
	}
	pdf.SetFont("Helvetica", "B", 8)
	pdf.SetTextColor(20, 20, 30)
	pdf.CellFormat(colLang, rowH, langDisplay, "0", 0, "L", false, 0, "")

	pdf.SetFont("Helvetica", "", 8)
	pdf.CellFormat(colLOC, rowH, lang.CodeLinesF, "0", 0, "R", false, 0, "")

	pctStr := fmt.Sprintf("%.1f%%", lang.Percentage)
	if lang.Excluded {
		pctStr = "-"
	}
	pdf.CellFormat(colPct, rowH, pctStr, "0", 0, "R", false, 0, "")

	barX := marginL + colNum + colLang + colLOC + colPct
	trackW := colBar - 4
	midY := rowY + (rowH-3)/2
	pdf.SetFillColor(218, 228, 240)
	pdf.Rect(barX+2, midY, trackW, 3, "F")
	if maxLOC > 0 && lang.CodeLines > 0 {
		fillW := float64(lang.CodeLines) / float64(maxLOC) * trackW
		if fillW < 1 {
			fillW = 1
		}
		pdf.SetFillColor(bc[0], bc[1], bc[2])
		pdf.Rect(barX+2, midY, fillW, 3, "F")
	}

	pdf.SetXY(marginL, rowY+rowH)
}

// footerNote returns the exclusion note sized for the footer. The note lists every
// excluded language, so rather than cut it mid-list - which would hide exactly what a
// selection report leaves out - a note that does not fit is replaced by a count that
// points at the Language Breakdown, where each excluded language is marked "(excl.)".
// Measured in the current font rather than counted in bytes, so it cannot split a
// character either.
//
// The count is of the breakdown's own excluded rows, not of the selection: the selection
// also holds defaults this scan never found and languages found only in deselected
// repositories, neither of which has a row to be marked.
func footerNote(pdf *gofpdf.Fpdf, tr func(string) string, excluded LanguageExclusion, breakdown []LanguageData, width float64) string {
	note := tr(excluded.Note())
	if pdf.GetStringWidth(note) <= width {
		return note
	}
	marked := 0
	for _, lang := range breakdown {
		if lang.Excluded {
			marked++
		}
	}
	switch marked {
	case 0:
		return tr("No language in this report is excluded from the total.")
	case 1:
		return tr("1 language is excluded from the total - marked (excl.) in the Language Breakdown.")
	default:
		return tr(fmt.Sprintf("%d languages are excluded from the total - marked (excl.) in the Language Breakdown.", marked))
	}
}

// fitToWidth truncates a cell value with an ellipsis so it fits the given column width.
// gofpdf has no native ellipsis, so width is measured with the current font.
//
// Shared by every table section rather than redeclared as a closure in each: three
// byte-identical copies had accumulated, and they would have drifted apart.
func fitToWidth(pdf *gofpdf.Fpdf, s string, w float64) string {
	if pdf.GetStringWidth(s) <= w-2 {
		return s
	}
	for len(s) > 1 && pdf.GetStringWidth(s+"...") > w-2 {
		s = s[:len(s)-1]
	}
	return s + "..."
}

// renderScanSummarySection appends a "Scan Summary" section to the global PDF,
// showing how many repositories were scanned versus analyzed and how many were
// filtered out (archived/disabled, empty) or could not be completed (skipped).
// When no summary was persisted (older result sets) it renders nothing.
// deselectedCount is reported as its own column rather than folded into Excluded:
// Excluded means "filtered out before analysis and never counted", and merging the
// two would break the Scanned = Analyzed + Archived + Empty + Excluded + NoBranch + Skipped
// invariant that ScanSummary guarantees.
func renderScanSummarySection(pdf *gofpdf.Fpdf, summary *ScanSummary, skippedCount, deselectedCount int, marginL, contentW float64) {
	if summary == nil {
		return
	}

	// Repos that failed during the analysis phase were part of the projected
	// analyzed set, so subtract them for the displayed analyzed count and fold them
	// together with the discovery-phase skips so the row reconciles.
	analyzed := summary.Analyzed - skippedCount
	if analyzed < 0 {
		analyzed = 0
	}
	totalSkipped := summary.Skipped + skippedCount

	pdf.Ln(8)

	// Section header bar (blue, matching the language-breakdown style).
	pdf.SetFillColor(0, 115, 186)
	pdf.Rect(marginL, pdf.GetY(), contentW, 8, "F")
	pdf.SetFont("Helvetica", "B", 10)
	pdf.SetTextColor(255, 255, 255)
	pdf.SetX(marginL + 2)
	pdf.CellFormat(contentW-2, 8, "Scan Summary", "", 1, "L", false, 0, "")
	pdf.Ln(2)

	labels := []string{"Scanned", "Analyzed", "Archived", "Empty", "Excluded", "Skipped"}
	values := []int{summary.Scanned, analyzed, summary.Archived, summary.Empty, summary.Excluded, totalSkipped}
	if summary.NoBranch > 0 {
		labels = append(labels, "Without the branch")
		values = append(values, summary.NoBranch)
	}
	if deselectedCount > 0 {
		labels = append(labels, "Deselected")
		values = append(values, deselectedCount)
	}
	colW := contentW / float64(len(labels))

	// Value row
	pdf.SetFont("Helvetica", "B", 12)
	pdf.SetTextColor(30, 30, 40)
	pdf.SetX(marginL)
	for _, v := range values {
		pdf.CellFormat(colW, 8, fmt.Sprintf("%d", v), "1", 0, "C", false, 0, "")
	}
	pdf.Ln(-1)

	// Label row
	pdf.SetFont("Helvetica", "", 8)
	pdf.SetTextColor(110, 110, 120)
	pdf.SetX(marginL)
	for _, l := range labels {
		pdf.CellFormat(colW, 6, l, "1", 0, "C", false, 0, "")
	}
	pdf.Ln(-1)
	pdf.SetTextColor(0, 0, 0)
}

// renderSkippedReposSection appends a "Skipped Repositories" section to the global
// PDF. When no repositories were skipped it renders a short confirmation line; when
// some were, it lists each with its branch and the reason it was skipped (clone
// timeout, clone failure, or analysis error).
func renderSkippedReposSection(pdf *gofpdf.Fpdf, tr func(string) string, skippedRepos []SkippedRepo, marginL, contentW float64) {
	pdf.Ln(8)

	// Section header bar (amber to read as a warning, distinct from the blue
	// "Language Breakdown" header).
	pdf.SetFillColor(214, 137, 16)
	pdf.Rect(marginL, pdf.GetY(), contentW, 8, "F")
	pdf.SetFont("Helvetica", "B", 10)
	pdf.SetTextColor(255, 255, 255)
	pdf.SetX(marginL + 2)
	pdf.CellFormat(contentW-2, 8, fmt.Sprintf("Skipped Repositories (%d)", len(skippedRepos)), "", 1, "L", false, 0, "")
	pdf.Ln(2)

	if len(skippedRepos) == 0 {
		pdf.SetFont("Helvetica", "I", 8)
		pdf.SetTextColor(110, 110, 120)
		pdf.SetX(marginL)
		pdf.CellFormat(contentW, 6, tr("None — no repository failed."), "", 1, "L", false, 0, "")
		pdf.SetTextColor(0, 0, 0)
		return
	}

	const (
		colNum    = 10.0
		colRepo   = 55.0
		colBranch = 38.0
	)
	colReason := contentW - colNum - colRepo - colBranch

	drawHeaders := func() {
		pdf.SetFillColor(245, 226, 196)
		pdf.SetFont("Helvetica", "B", 8)
		pdf.SetTextColor(60, 45, 20)
		pdf.SetX(marginL)
		pdf.CellFormat(colNum, 6, "#", "0", 0, "C", true, 0, "")
		pdf.CellFormat(colRepo, 6, "REPOSITORY", "0", 0, "L", true, 0, "")
		pdf.CellFormat(colBranch, 6, "BRANCH", "0", 0, "L", true, 0, "")
		pdf.CellFormat(colReason, 6, "REASON", "0", 1, "L", true, 0, "")
	}
	drawHeaders()

	pdf.SetFont("Helvetica", "", 8)
	pdf.SetTextColor(40, 40, 50)
	for i, r := range skippedRepos {
		// Repeat the header after an auto page break so long lists stay readable.
		if pdf.GetY() > 270 {
			pdf.AddPage()
			drawHeaders()
			pdf.SetFont("Helvetica", "", 8)
			pdf.SetTextColor(40, 40, 50)
		}
		repo := r.RepoSlug
		if r.ProjectKey != "" {
			repo = r.ProjectKey + "/" + r.RepoSlug
		}
		pdf.SetX(marginL)
		pdf.CellFormat(colNum, 6, fmt.Sprintf("%d", i+1), "0", 0, "C", false, 0, "")
		pdf.CellFormat(colRepo, 6, fitToWidth(pdf, tr(repo), colRepo), "0", 0, "L", false, 0, "")
		pdf.CellFormat(colBranch, 6, fitToWidth(pdf, tr(r.Branch), colBranch), "0", 0, "L", false, 0, "")
		pdf.CellFormat(colReason, 6, fitToWidth(pdf, tr(r.Reason), colReason), "0", 1, "L", false, 0, "")
	}
	pdf.SetTextColor(0, 0, 0)
}

// renderMissingBranchSection lists the repositories without the branch the user named, and
// what the scan did with each: skipped it, or counted its default branch. It renders nothing
// when every repository has the branch.
func renderMissingBranchSection(pdf *gofpdf.Fpdf, tr func(string) string, summary *ScanSummary, notCounted []NotCountedRepo, marginL, contentW float64) {
	if summary == nil || summary.Branch == "" {
		return
	}
	var rows [][2]string
	for _, repo := range notCounted {
		if repo.Reason == NotCountedNoBranch {
			rows = append(rows, [2]string{RepoRef{Org: repo.Org, Name: repo.Repository}.String(), "Skipped, not in the total"})
		}
	}
	for _, repo := range summary.OtherBranch {
		rows = append(rows, [2]string{RepoRef{Org: repo.Org, Name: repo.Repository}.String(), "Default branch: " + repo.Branch})
	}
	if len(rows) == 0 {
		return
	}

	renderListSection(pdf, tr, listSection{
		title:   fmt.Sprintf("Repositories Without the Branch %s (%d)", summary.Branch, len(rows)),
		headers: [2]string{"REPOSITORY", "WHAT WAS COUNTED"},
		rows:    rows,
		bar:     [3]int{0, 115, 186},
		head:    [3]int{220, 230, 242},
	}, marginL, contentW)
}

// renderUnlistedSection names the projects or groups whose repositories could not be listed.
// It renders nothing when all could.
func renderUnlistedSection(pdf *gofpdf.Fpdf, tr func(string) string, summary *ScanSummary, marginL, contentW float64) {
	if summary == nil || len(summary.Unlisted) == 0 {
		return
	}
	var rows [][2]string
	for _, source := range summary.Unlisted {
		rows = append(rows, [2]string{source.Name, source.Reason})
	}
	kind := summary.Unlisted[0].Kind
	count := "1 " + kind
	if len(rows) > 1 {
		count = fmt.Sprintf("%d %ss", len(rows), kind)
	}
	renderListSection(pdf, tr, listSection{
		title:   "Incomplete Total: " + count + " could not be listed",
		headers: [2]string{strings.ToUpper(kind), "REASON"},
		rows:    rows,
		bar:     [3]int{214, 137, 16},
		head:    [3]int{245, 226, 196},
	}, marginL, contentW)
}

// listSection is a numbered table of two columns.
type listSection struct {
	title   string
	headers [2]string
	rows    [][2]string
	// bar and head are the colors of the title bar and of the column headers.
	bar, head [3]int
}

// renderListSection draws the section, and repeats its title and headers on every page.
func renderListSection(pdf *gofpdf.Fpdf, tr func(string) string, section listSection, marginL, contentW float64) {
	const colNum = 10.0
	colSecond := (contentW - colNum) * 0.5
	colFirst := contentW - colNum - colSecond

	drawHeaders := func() {
		pdf.SetFillColor(section.bar[0], section.bar[1], section.bar[2])
		pdf.Rect(marginL, pdf.GetY(), contentW, 8, "F")
		pdf.SetFont("Helvetica", "B", 10)
		pdf.SetTextColor(255, 255, 255)
		pdf.SetX(marginL + 2)
		pdf.CellFormat(contentW-2, 8, fitToWidth(pdf, tr(section.title), contentW-2), "", 1, "L", false, 0, "")
		pdf.Ln(2)
		pdf.SetFillColor(section.head[0], section.head[1], section.head[2])
		pdf.SetFont("Helvetica", "B", 8)
		pdf.SetTextColor(40, 40, 50)
		pdf.SetX(marginL)
		pdf.CellFormat(colNum, 6, "#", "0", 0, "C", true, 0, "")
		pdf.CellFormat(colFirst, 6, section.headers[0], "0", 0, "L", true, 0, "")
		pdf.CellFormat(colSecond, 6, section.headers[1], "0", 1, "L", true, 0, "")
		pdf.SetFont("Helvetica", "", 8)
	}
	pdf.Ln(8)
	if pdf.GetY() > 250 {
		pdf.AddPage()
	}
	drawHeaders()
	for i, row := range section.rows {
		if pdf.GetY() > 270 {
			pdf.AddPage()
			drawHeaders()
		}
		pdf.SetX(marginL)
		pdf.CellFormat(colNum, 6, fmt.Sprintf("%d", i+1), "0", 0, "C", false, 0, "")
		pdf.CellFormat(colFirst, 6, fitToWidth(pdf, tr(row[0]), colFirst), "0", 0, "L", false, 0, "")
		pdf.CellFormat(colSecond, 6, fitToWidth(pdf, tr(row[1]), colSecond), "0", 1, "L", false, 0, "")
	}
	pdf.SetTextColor(0, 0, 0)
}

// TopRepositoriesShown is how many of the largest repositories the global report lists.
// Enough to show where the lines of code actually are in a large organization, without
// turning the report into a full repository inventory — the CSV carries every repository.
const TopRepositoriesShown = 30

// RankTopRepositories returns the largest repositories by code lines, biggest first,
// capped at limit. Ties break on repository name so the output is stable across runs.
func RankTopRepositories(repoTotals []RepoTotal, limit int) []RepoTotal {
	ranked := make([]RepoTotal, 0, len(repoTotals))
	for _, rt := range repoTotals {
		if rt.CodeLines > 0 {
			ranked = append(ranked, rt)
		}
	}

	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].CodeLines != ranked[j].CodeLines {
			return ranked[i].CodeLines > ranked[j].CodeLines
		}
		return ranked[i].Repo < ranked[j].Repo
	})

	if limit > 0 && len(ranked) > limit {
		ranked = ranked[:limit]
	}
	return ranked
}

// renderTopRepositoriesSection appends a table of the largest repositories by code lines.
//
// It reflects whatever selection the report was generated with, because repoTotals comes
// from the same filtered walk as every other figure — so a report of a selection ranks only
// the repositories it counts.
func renderTopRepositoriesSection(pdf *gofpdf.Fpdf, tr func(string) string, repoTotals []RepoTotal,
	totalLOC int, marginL, contentW float64) {
	top := RankTopRepositories(repoTotals, TopRepositoriesShown)
	if len(top) == 0 {
		return
	}

	// The heading, the column titles and the first repository stay together.
	const headingH, titlesH, firstRowH = 10.0, 6.0, 6.0
	if pdf.GetY()+8+headingH+titlesH+firstRowH+languageLineH > 270 {
		pdf.AddPage()
	} else {
		pdf.Ln(8)
	}

	heading := fmt.Sprintf("Top %d Repositories by Lines of Code", len(top))
	if len(repoTotals) > len(top) {
		heading = fmt.Sprintf("Top %d Repositories by Lines of Code (of %d)", len(top), len(repoTotals))
	}

	pdf.SetFillColor(0, 115, 186)
	pdf.Rect(marginL, pdf.GetY(), contentW, 8, "F")
	pdf.SetFont("Helvetica", "B", 10)
	pdf.SetTextColor(255, 255, 255)
	pdf.SetX(marginL + 2)
	pdf.CellFormat(contentW-2, 8, heading, "", 1, "L", false, 0, "")
	pdf.Ln(2)

	// A repository's top languages get a line of their own under its row - five do not
	// fit in a column - so the repository name has the room the language column had.
	const (
		colNum    = 10.0
		colBranch = 26.0
		colLOC    = 26.0
		colShare  = 20.0
	)
	colRepo := contentW - colNum - colBranch - colLOC - colShare

	drawHeaders := func() {
		pdf.SetFillColor(220, 230, 242)
		pdf.SetFont("Helvetica", "B", 8)
		pdf.SetTextColor(40, 40, 50)
		pdf.SetX(marginL)
		pdf.CellFormat(colNum, 6, "#", "0", 0, "C", true, 0, "")
		pdf.CellFormat(colRepo, 6, "REPOSITORY", "0", 0, "L", true, 0, "")
		pdf.CellFormat(colBranch, 6, "BRANCH", "0", 0, "L", true, 0, "")
		pdf.CellFormat(colLOC, 6, "TOTAL LOC", "0", 0, "R", true, 0, "")
		pdf.CellFormat(colShare, 6, "SHARE %", "0", 1, "R", true, 0, "")
	}
	drawHeaders()

	const rowH = 6.0
	for i, rt := range top {
		if pdf.GetY()+rowH+languageLineH > 270 {
			pdf.AddPage()
			pdf.SetFillColor(0, 115, 186)
			pdf.Rect(marginL, pdf.GetY(), contentW, 7, "F")
			pdf.SetFont("Helvetica", "B", 9)
			pdf.SetTextColor(255, 255, 255)
			pdf.SetX(marginL + 2)
			pdf.CellFormat(contentW-2, 7, "Top Repositories (continued)", "", 1, "L", false, 0, "")
			pdf.Ln(1)
			drawHeaders()
		}

		rowY := pdf.GetY()
		if i%2 == 0 {
			pdf.SetFillColor(255, 255, 255)
		} else {
			pdf.SetFillColor(244, 247, 251)
		}
		pdf.Rect(marginL, rowY, contentW, rowH+languageLineH, "F")

		share := "-"
		if totalLOC > 0 {
			share = fmt.Sprintf("%.1f%%", float64(rt.CodeLines)/float64(totalLOC)*100)
		}

		pdf.SetFont("Helvetica", "", 8)
		pdf.SetTextColor(130, 130, 140)
		pdf.SetXY(marginL, rowY)
		pdf.CellFormat(colNum, rowH, fmt.Sprintf("%d", i+1), "0", 0, "C", false, 0, "")

		pdf.SetFont("Helvetica", "B", 8)
		pdf.SetTextColor(20, 20, 30)
		pdf.CellFormat(colRepo, rowH, fitToWidth(pdf, tr(rt.Repo), colRepo), "0", 0, "L", false, 0, "")

		pdf.SetFont("Helvetica", "", 8)
		pdf.SetTextColor(60, 60, 70)
		pdf.CellFormat(colBranch, rowH, fitToWidth(pdf, tr(rt.Branch), colBranch), "0", 0, "L", false, 0, "")
		pdf.CellFormat(colLOC, rowH, FormatCodeLines(float64(rt.CodeLines)), "0", 0, "R", false, 0, "")
		pdf.CellFormat(colShare, rowH, share, "0", 1, "R", false, 0, "")

		// Its top languages, the excluded ones struck through, under the name.
		drawLanguageLine(pdf, tr, rt.TopLanguages, languageFont{"Helvetica", 7},
			lineBox{X: marginL + colNum, Y: rowY + rowH, W: contentW - colNum})

		pdf.SetXY(marginL, rowY+rowH+languageLineH)
	}
	pdf.SetTextColor(0, 0, 0)
}

// renderRepoLanguageExclusionsSection lists the languages individual repositories exclude
// of their own, so a selection report states every line it leaves out - not only the
// globally excluded languages its footer names. Deselected repositories are left out:
// they count nothing already, and the section above lists them. Renders nothing when no
// counted repository excludes anything of its own.
func renderRepoLanguageExclusionsSection(pdf *gofpdf.Fpdf, tr func(string) string, excluded LanguageExclusion, repoTotals []RepoTotal, marginL, contentW float64) {
	byRepo := excluded.RepoExclusions()
	type row struct{ repo, branch, languages string }
	var rows []row
	for _, rt := range repoTotals {
		if langs := byRepo[rt.Key]; len(langs) > 0 {
			rows = append(rows, row{rt.Repo, rt.Branch, joinLanguages(langs)})
		}
	}
	if len(rows) == 0 {
		return
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].repo < rows[j].repo })

	pdf.Ln(8)
	pdf.SetFillColor(72, 84, 104)
	pdf.Rect(marginL, pdf.GetY(), contentW, 8, "F")
	pdf.SetFont("Helvetica", "B", 10)
	pdf.SetTextColor(255, 255, 255)
	pdf.SetX(marginL + 2)
	pdf.CellFormat(contentW-2, 8, fmt.Sprintf("Per-repository Language Exclusions (%d)", len(rows)), "", 1, "L", false, 0, "")
	pdf.Ln(2)

	pdf.SetFont("Helvetica", "I", 8)
	pdf.SetTextColor(90, 90, 100)
	pdf.SetX(marginL)
	pdf.MultiCell(contentW, 4, tr(
		"These repositories leave out the languages below from their own totals, on top of those excluded for every repository."),
		"", "L", false)
	pdf.Ln(1)

	const (
		colRepo   = 70.0
		colBranch = 35.0
	)
	colLangs := contentW - colRepo - colBranch
	drawHeaders := func() {
		pdf.SetFillColor(223, 227, 234)
		pdf.SetFont("Helvetica", "B", 8)
		pdf.SetTextColor(45, 52, 64)
		pdf.SetX(marginL)
		pdf.CellFormat(colRepo, 6, "REPOSITORY", "0", 0, "L", true, 0, "")
		pdf.CellFormat(colBranch, 6, "BRANCH", "0", 0, "L", true, 0, "")
		pdf.CellFormat(colLangs, 6, "EXCLUDED LANGUAGES", "0", 1, "L", true, 0, "")
	}
	drawHeaders()

	pdf.SetFont("Helvetica", "", 8)
	pdf.SetTextColor(40, 40, 50)
	for _, r := range rows {
		if pdf.GetY() > 270 {
			pdf.AddPage()
			drawHeaders()
			pdf.SetFont("Helvetica", "", 8)
			pdf.SetTextColor(40, 40, 50)
		}
		pdf.SetX(marginL)
		pdf.CellFormat(colRepo, 6, fitToWidth(pdf, tr(r.repo), colRepo-2), "0", 0, "L", false, 0, "")
		pdf.CellFormat(colBranch, 6, fitToWidth(pdf, tr(r.branch), colBranch-2), "0", 0, "L", false, 0, "")
		pdf.CellFormat(colLangs, 6, fitToWidth(pdf, tr(r.languages), colLangs-2), "0", 1, "L", false, 0, "")
	}
}

// renderFoldersLeftOutSection lists the folders individual repositories leave out, with
// the code lines each repository loses by it, for the reason renderRepoLanguageExclusionsSection
// lists languages: the report has to state everything it does not count. Renders nothing
// when no counted repository leaves a folder out.
func renderFoldersLeftOutSection(pdf *gofpdf.Fpdf, tr func(string) string, excluded LanguageExclusion, repoTotals []RepoTotal, marginL, contentW float64) {
	cuts := excluded.FolderCuts()
	type row struct{ repo, folder, lines string }
	var rows []row
	folders := 0
	sorted := append([]RepoTotal(nil), repoTotals...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Repo < sorted[j].Repo })
	for _, rt := range sorted {
		cut := cuts[rt.Key]
		for i, folder := range cut.Folders {
			folders++
			r := row{folder: folder}
			// The lines are the repository's, so they and its name appear once.
			if i == 0 {
				r.repo = rt.Repo
				r.lines = FormatCodeLines(float64(cut.CountedCodeLines(excluded.ForRepo(rt.Key))))
			}
			rows = append(rows, r)
		}
	}
	if folders == 0 {
		return
	}

	pdf.Ln(8)
	pdf.SetFillColor(72, 84, 104)
	pdf.Rect(marginL, pdf.GetY(), contentW, 8, "F")
	pdf.SetFont("Helvetica", "B", 10)
	pdf.SetTextColor(255, 255, 255)
	pdf.SetX(marginL + 2)
	pdf.CellFormat(contentW-2, 8, fmt.Sprintf("Folders Left Out (%d)", folders), "", 1, "L", false, 0, "")
	pdf.Ln(2)

	const (
		colRepo  = 60.0
		colLines = 32.0
	)
	colFolder := contentW - colRepo - colLines
	drawHeaders := func() {
		pdf.SetFillColor(223, 227, 234)
		pdf.SetFont("Helvetica", "B", 8)
		pdf.SetTextColor(45, 52, 64)
		pdf.SetX(marginL)
		pdf.CellFormat(colRepo, 6, "REPOSITORY", "0", 0, "L", true, 0, "")
		pdf.CellFormat(colFolder, 6, "FOLDER", "0", 0, "L", true, 0, "")
		pdf.CellFormat(colLines, 6, "LOC LEFT OUT", "0", 1, "R", true, 0, "")
		pdf.SetFont("Helvetica", "", 8)
		pdf.SetTextColor(40, 40, 50)
	}
	drawHeaders()
	for _, r := range rows {
		if pdf.GetY() > 270 {
			pdf.AddPage()
			drawHeaders()
		}
		pdf.SetX(marginL)
		pdf.CellFormat(colRepo, 6, fitToWidth(pdf, tr(r.repo), colRepo-2), "0", 0, "L", false, 0, "")
		pdf.CellFormat(colFolder, 6, fitToWidth(pdf, tr(r.folder), colFolder-2), "0", 0, "L", false, 0, "")
		pdf.CellFormat(colLines, 6, r.lines, "0", 1, "R", false, 0, "")
	}
	pdf.SetTextColor(0, 0, 0)
}

// renderDeselectedReposSection appends a "Deselected Repositories" section listing
// the repositories the user removed from the totals on the results page, together
// with the unfiltered total for comparison. It renders nothing when the selection is
// untouched, so an ordinary report is unchanged.
//
// This section is what keeps a filtered PDF honest: a reader must be able to see
// that the headline LOC is not the whole scan, and what the whole scan came to.
func renderDeselectedReposSection(pdf *gofpdf.Fpdf, tr func(string) string, deselected []DeselectedRepo, rawTotalLOC string, marginL, contentW float64) {
	if len(deselected) == 0 {
		return
	}

	pdf.Ln(8)

	// Slate header — this is a deliberate user choice, not a warning like the
	// amber skipped-repositories section.
	pdf.SetFillColor(72, 84, 104)
	pdf.Rect(marginL, pdf.GetY(), contentW, 8, "F")
	pdf.SetFont("Helvetica", "B", 10)
	pdf.SetTextColor(255, 255, 255)
	pdf.SetX(marginL + 2)
	pdf.CellFormat(contentW-2, 8, fmt.Sprintf("Deselected Repositories (%d)", len(deselected)), "", 1, "L", false, 0, "")
	pdf.Ln(2)

	pdf.SetFont("Helvetica", "I", 8)
	pdf.SetTextColor(90, 90, 100)
	pdf.SetX(marginL)
	pdf.MultiCell(contentW, 4, tr(fmt.Sprintf(
		"Excluded from every total in this report by user selection. Total lines of code across all scanned repositories was %s.",
		rawTotalLOC)), "", "L", false)
	pdf.Ln(1)

	const (
		colNum    = 10.0
		colRepo   = 70.0
		colBranch = 45.0
	)
	colOrg := contentW - colNum - colRepo - colBranch

	drawHeaders := func() {
		pdf.SetFillColor(223, 227, 234)
		pdf.SetFont("Helvetica", "B", 8)
		pdf.SetTextColor(45, 52, 64)
		pdf.SetX(marginL)
		pdf.CellFormat(colNum, 6, "#", "0", 0, "C", true, 0, "")
		pdf.CellFormat(colRepo, 6, "REPOSITORY", "0", 0, "L", true, 0, "")
		pdf.CellFormat(colBranch, 6, "BRANCH", "0", 0, "L", true, 0, "")
		pdf.CellFormat(colOrg, 6, "ORG / PROJECT", "0", 1, "L", true, 0, "")
	}
	drawHeaders()

	pdf.SetFont("Helvetica", "", 8)
	pdf.SetTextColor(40, 40, 50)
	for i, r := range deselected {
		if pdf.GetY() > 270 {
			pdf.AddPage()
			drawHeaders()
			pdf.SetFont("Helvetica", "", 8)
			pdf.SetTextColor(40, 40, 50)
		}
		pdf.SetX(marginL)
		pdf.CellFormat(colNum, 6, fmt.Sprintf("%d", i+1), "0", 0, "C", false, 0, "")
		pdf.CellFormat(colRepo, 6, fitToWidth(pdf, tr(r.Repo), colRepo), "0", 0, "L", false, 0, "")
		pdf.CellFormat(colBranch, 6, fitToWidth(pdf, tr(r.Branch), colBranch), "0", 0, "L", false, 0, "")
		pdf.CellFormat(colOrg, 6, fitToWidth(pdf, tr(r.Org), colOrg), "0", 1, "L", false, 0, "")
	}
	pdf.SetTextColor(0, 0, 0)
}

// renderGlobalPDF writes the PDF report from languages and global info.
// deselected lists repositories the user removed from the totals on the results
// page, and rawTotalLOC is the unfiltered total shown alongside them for comparison.
// globalPDFContent is everything the global report renders. Grouped into a struct rather
// than passed as a parameter list, which had grown past the point where call sites were
// readable and an argument could be transposed without the compiler noticing.
type globalPDFContent struct {
	Languages    []LanguageData
	Info         Globalinfo
	SkippedRepos []SkippedRepo
	// NotCounted are the repositories found but not analyzed.
	NotCounted  []NotCountedRepo
	ScanSummary *ScanSummary
	Deselected  []DeselectedRepo
	// RawTotalLOC is the total across every analyzed repository, shown alongside the
	// deselected list so a filtered report states what it left out.
	RawTotalLOC string
	// RepoTotals drives the top-repositories table; it reflects the same selection as
	// every other figure in the report.
	RepoTotals []RepoTotal
	// Excluded is the language selection every figure in the report was counted under.
	Excluded LanguageExclusion
	// PullRequests are those of the repositories counted. Nil when the scan did not count them.
	PullRequests *PullRequestSummary
}

func renderGlobalPDF(w io.Writer, content globalPDFContent) error {
	languages := content.Languages
	ginfo := content.Info
	skippedRepos := content.SkippedRepos
	summary := content.ScanSummary
	deselected := content.Deselected
	rawTotalLOC := content.RawTotalLOC

	languages, maxLOC := prepareLanguagesForPDF(languages, content.Excluded)

	const (
		pageW    = 210.0
		pageH    = 297.0
		marginL  = 15.0
		marginR  = 15.0
		marginT  = 28.0
		marginB  = 15.0
		contentW = pageW - marginL - marginR
	)

	pdf := gofpdf.New("P", "mm", "A4", "")
	pdf.AliasNbPages("{nb}")
	pdf.SetMargins(marginL, marginT, marginR)
	pdf.SetAutoPageBreak(true, marginB+8)

	// gofpdf's core fonts render text as Windows-1252, so UTF-8 strings (an em
	// dash, or an accented repository/organization name) would otherwise appear as
	// mojibake. tr converts UTF-8 into the font's encoding before it is drawn.
	tr := pdf.UnicodeTranslatorFromDescriptor("")

	// The header band is dark, so it takes the reversed logo.
	logoPath := GetReversedLogoPath()
	_, logoErr := os.Stat(logoPath)

	pdf.SetHeaderFunc(func() {
		// Dark navy band
		pdf.SetFillColor(10, 14, 26)
		pdf.Rect(0, 0, pageW, 22, "F")
		// Blue accent stripe
		pdf.SetFillColor(0, 115, 186)
		pdf.Rect(0, 22, pageW, 1.5, "F")
		// Logo (right side)
		if logoErr == nil {
			pdf.Image(logoPath, 163, 2, 32, 0, false, "", 0, "")
		}
		// Report title
		pdf.SetFont("Helvetica", "B", 12)
		pdf.SetTextColor(255, 255, 255)
		pdf.SetXY(marginL, 7)
		pdf.CellFormat(140, 7, "GoLC - Global Lines of Code Report", "", 0, "L", false, 0, "")
		// Org subtitle
		pdf.SetFont("Helvetica", "", 8)
		pdf.SetTextColor(170, 200, 225)
		pdf.SetXY(marginL, 15)
		org := ginfo.Organization
		if len(org) > 50 {
			org = org[:47] + "..."
		}
		pdf.CellFormat(140, 5, tr("Organization: "+org), "", 0, "L", false, 0, "")
		pdf.SetTextColor(0, 0, 0)
		pdf.SetY(marginT)
	})

	pdf.SetFooterFunc(func() {
		pdf.SetY(-12)
		pdf.SetFont("Helvetica", "I", 7)
		pdf.SetTextColor(150, 150, 150)
		pdf.SetX(marginL)
		pdf.CellFormat(contentW-22, 4, footerNote(pdf, tr, content.Excluded, languages, contentW-24), "", 0, "L", false, 0, "")
		pdf.SetX(marginL + contentW - 22)
		pdf.CellFormat(22, 4, fmt.Sprintf("Page %d / {nb}", pdf.PageNo()), "", 0, "R", false, 0, "")
		pdf.SetTextColor(0, 0, 0)
	})

	pdf.AddPage()

	// ── Stat cards ────────────────────────────────────────────────────
	cardW := (contentW - 12.0) / 4 // 3 gaps of 4mm
	cardH := 22.0
	cardsY := pdf.GetY()

	type statCard struct {
		title, value string
		r, g, b      int
	}
	valOrNA := func(s string) string {
		if s == "" {
			return "N/A"
		}
		if len(s) > 18 {
			return s[:15] + "..."
		}
		return s
	}
	// A name with its project in front is told apart by its end, so that is what is kept.
	repoOrNA := func(s string) string {
		if len(s) > 18 && strings.Contains(s, "/") {
			return "..." + s[len(s)-15:]
		}
		return valOrNA(s)
	}
	// Translate before valOrNA so its byte-based truncation operates on the
	// single-byte Windows-1252 encoding (byte slice == rune slice) — this both
	// prevents mojibake for an accented largest-repo name and avoids splitting a
	// multi-byte UTF-8 sequence.
	// When repositories have been deselected the headline figures no longer describe
	// the whole scan, so the card titles say so rather than letting a reader assume
	// they do.
	locTitle, reposTitle := "Total LOC", "Repositories"
	if len(deselected) > 0 {
		locTitle, reposTitle = "Total LOC (filtered)", "Repositories (kept)"
	}
	cards := []statCard{
		{locTitle, valOrNA(tr(ginfo.TotalLinesOfCode)), 0, 115, 186},
		{reposTitle, fmt.Sprintf("%d", ginfo.NumberRepos), 0, 168, 110},
		{"Largest Repo", repoOrNA(tr(ginfo.LargestRepository)), 241, 146, 49},
		{"Largest Repo LOC", valOrNA(tr(ginfo.LinesOfCodeLargestRepo)), 167, 86, 180},
	}
	for i, c := range cards {
		x := marginL + float64(i)*(cardW+4)
		pdf.SetFillColor(246, 248, 252)
		pdf.Rect(x, cardsY, cardW, cardH, "F")
		pdf.SetFillColor(c.r, c.g, c.b)
		pdf.Rect(x, cardsY, 3, cardH, "F")
		pdf.SetFont("Helvetica", "", 7)
		pdf.SetTextColor(110, 110, 120)
		pdf.SetXY(x+5, cardsY+4)
		pdf.CellFormat(cardW-6, 4, c.title, "", 0, "L", false, 0, "")
		pdf.SetFont("Helvetica", "B", 10)
		pdf.SetTextColor(10, 14, 26)
		pdf.SetXY(x+5, cardsY+10)
		pdf.CellFormat(cardW-6, 6, c.value, "", 0, "L", false, 0, "")
	}
	pdf.SetXY(marginL, cardsY+cardH+6)

	// ── Language breakdown section header ────────────────────────────
	pdf.SetFillColor(0, 115, 186)
	pdf.Rect(marginL, pdf.GetY(), contentW, 8, "F")
	pdf.SetFont("Helvetica", "B", 10)
	pdf.SetTextColor(255, 255, 255)
	pdf.SetX(marginL + 2)
	pdf.CellFormat(contentW-2, 8, "Language Breakdown", "", 1, "L", false, 0, "")
	pdf.Ln(2)

	// Column widths
	const (
		colNum  = 10.0
		colLang = 52.0
		colLOC  = 30.0
		colPct  = 22.0
	)
	colBar := contentW - colNum - colLang - colLOC - colPct

	drawColHeaders := func() {
		pdf.SetFillColor(220, 230, 242)
		pdf.SetFont("Helvetica", "B", 8)
		pdf.SetTextColor(40, 40, 50)
		pdf.SetX(marginL)
		pdf.CellFormat(colNum, 6, "#", "0", 0, "C", true, 0, "")
		pdf.CellFormat(colLang, 6, "LANGUAGE", "0", 0, "L", true, 0, "")
		pdf.CellFormat(colLOC, 6, "LOC", "0", 0, "R", true, 0, "")
		pdf.CellFormat(colPct, 6, "SHARE %", "0", 0, "R", true, 0, "")
		pdf.CellFormat(colBar, 6, "BAR", "0", 1, "L", true, 0, "")
	}
	drawColHeaders()

	barColors := [][3]int{
		{0, 115, 186}, {0, 168, 110}, {241, 146, 49}, {167, 86, 180},
		{231, 76, 60}, {22, 160, 133}, {52, 73, 94}, {200, 130, 20},
	}

	rowH := 7.0
	table := languageTable{
		marginL: marginL, colNum: colNum, colLang: colLang, colLOC: colLOC, colPct: colPct, colBar: colBar,
		rowH: rowH, barColors: barColors,
	}
	renderLanguageRows(pdf, languages, maxLOC, drawColHeaders, table, pageH-marginB)

	// ── Pull requests section ────────────────────────────────────────
	renderPullRequestsSection(pdf, tr, content.PullRequests, marginL, contentW)

	// ── Top repositories section ─────────────────────────────────────
	// Shares are computed against the same total the headline figure uses, so the
	// percentages add up to what the reader sees on the first page.
	renderTopRepositoriesSection(pdf, tr, content.RepoTotals, getCountedCodeLines(languages, content.Excluded), marginL, contentW)

	// ── Scan summary section ─────────────────────────────────────────
	renderScanSummarySection(pdf, summary, len(skippedRepos), len(deselected), marginL, contentW)

	// ── Projects or groups that could not be listed ──────────────────
	renderUnlistedSection(pdf, tr, summary, marginL, contentW)

	// ── Repositories without the branch the user named ───────────────
	renderMissingBranchSection(pdf, tr, summary, content.NotCounted, marginL, contentW)

	// ── Skipped repositories section ─────────────────────────────────
	renderSkippedReposSection(pdf, tr, skippedRepos, marginL, contentW)

	// ── Deselected repositories section ──────────────────────────────
	renderDeselectedReposSection(pdf, tr, deselected, rawTotalLOC, marginL, contentW)
	renderRepoLanguageExclusionsSection(pdf, tr, content.Excluded, content.RepoTotals, marginL, contentW)
	renderFoldersLeftOutSection(pdf, tr, content.Excluded, content.RepoTotals, marginL, contentW)

	return pdf.Output(w)
}
