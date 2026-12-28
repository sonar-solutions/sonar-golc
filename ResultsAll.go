//go:build resultsall
// +build resultsall

package main

import (
	"archive/zip"
	"bufio"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/SonarSource-Demos/sonar-golc/assets"
	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

//go:embed all:dist
var distFS embed.FS

//go:embed templates/*.html
var templatesFS embed.FS

// pageTemplates are the results page (results.html) and the repository page
// (repository.html), with the parts they share in shared.html.
var pageTemplates = template.Must(template.New("pages").Funcs(template.FuncMap{
	"add":   func(a, b int) int { return a + b },
	"lines": func(n int) string { return utils.FormatCodeLines(float64(n)) },
	"comma": withThousands,
	"share": formatShare,

	"percent":       percentOf,
	"plural":        plural,
	"topChips":      topChips,
	"moreLanguages": moreLanguages,
}).ParseFS(templatesFS, "templates/*.html"))

// withThousands writes a number with its thousands separated: 152,123.
func withThousands(n int) string {
	digits := strconv.Itoa(n)
	for i := len(digits) - 3; i > 0 && digits[i-1] != '-'; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
}

// formatShare writes a percentage with one decimal, never rounding something down to
// nothing.
func formatShare(pct float64) string {
	if pct > 0 && pct < 0.1 {
		return "<0.1%"
	}
	return fmt.Sprintf("%.1f%%", pct)
}

// percentOf returns part's share of total as a percentage, 0 when there is no total.
func percentOf(part, total int) float64 {
	if total <= 0 {
		return 0
	}
	return float64(part) / float64(total) * 100
}

const defaultPort = 8090

// getPort returns the server port from GOLC_RESULTS_PORT or PORT env, or defaultPort.
func getPort() int {
	for _, key := range []string{"GOLC_RESULTS_PORT", "PORT"} {
		if s := os.Getenv(key); s != "" {
			if p, err := strconv.Atoi(s); err == nil && p > 0 && p < 65536 {
				return p
			}
		}
	}
	return defaultPort
}

// HTTP header constants
const (
	contentTypeHeader = "Content-Type"
	// Error messages the JSON endpoints answer with.
	msgInvalidRequestBody = "invalid request body"
	msgMethodNotAllowed   = "method not allowed"
	applicationJSONType   = "application/json"
	applicationZipType    = "application/zip"
)

// Path constants for report directories
const (
	resultsBaseDir        = "Results"
	byFileReportDir       = "Results/byfile-report"
	byLanguageReportDir   = "Results/bylanguage-report"
	configResultsDir      = "Results/config"
	globalReportFile      = "Results/GlobalReport.json"
	codeLinesLanguageFile = "Results/code_lines_by_language.json"
)

// sanitizePathComponent sanitizes a path component to prevent path traversal attacks.
//
// Delegates to the shared implementation: the deselection key is built from the same
// normalization, and a second copy of these rules here is exactly how the page and the
// generated reports came to key the same repository differently.
func sanitizePathComponent(component string) string {
	return utils.SanitizeResultComponent(component)
}

// buildSecurePath safely constructs a file path with validation
func buildSecurePath(basePath string, components ...string) string {
	sanitizedComponents := make([]string, len(components))
	for i, component := range components {
		sanitizedComponents[i] = sanitizePathComponent(component)
	}
	return filepath.Join(basePath, filepath.Join(sanitizedComponents...))
}

type Globalinfo struct {
	Organization           string `json:"Organization"`
	TotalLinesOfCode       string `json:"TotalLinesOfCode"`
	LargestRepository      string `json:"LargestRepository"`
	LinesOfCodeLargestRepo string `json:"LinesOfCodeLargestRepo"`
	DevOpsPlatform         string `json:"DevOpsPlatform"`
	NumberRepos            int    `json:"NumberRepos"`
	// ExcludedLanguages is the selection the scanner counted TotalLinesOfCode under; nil
	// in a file from before it was recorded. See utils.LanguageExclusion.Matches.
	ExcludedLanguages []string `json:"ExcludedLanguages,omitempty"`
}

type LanguageData struct {
	Language    string  `json:"Language"`
	CodeLines   int     `json:"CodeLines"`
	Percentage  float64 `json:"Percentage"`
	CodeLinesF  string  `json:"CodeLinesF"`
	RelativePct float64 `json:"-"`
	// Excluded marks a language left out of every total; its Percentage is then zero.
	Excluded bool `json:"Excluded,omitempty"`
	// OnlyDeselected marks a language found only in deselected repositories. It is listed
	// with zero lines so it still has a switch - see withLanguagesOnlyInDeselected.
	OnlyDeselected bool `json:"OnlyDeselected,omitempty"`
	// CountedLines is how much of CodeLines counts toward the total: less than CodeLines
	// when some repositories exclude the language of their own, ExcludedInRepos of them.
	CountedLines    int    `json:"CountedLines"`
	CountedLinesF   string `json:"CountedLinesF"`
	ExcludedInRepos int    `json:"ExcludedInRepos,omitempty"`
}

// PartlyExcluded reports whether some repositories exclude the language of their own
// while it still counts in others.
func (l LanguageData) PartlyExcluded() bool {
	return !l.Excluded && l.ExcludedInRepos > 0
}

// The repository row, its inventory and the platform naming rules all live in pkg/utils
// now. Aliases rather than copies: two structurally identical definitions were what let
// this page and the generated reports drift apart in the first place.
type (
	RepositoryData = utils.RepositoryData
	ProjectBranch  = utils.ProjectBranch
	AnalysisResult = utils.AnalysisResult
)

// AnalysisResult_ProjectBranch is the older spelling used through this file.
type AnalysisResult_ProjectBranch = ProjectBranch

type RepositoryLanguageData struct {
	Language    string `json:"Language"`
	Files       int    `json:"Files"`
	Lines       int    `json:"Lines"`
	BlankLines  int    `json:"BlankLines"`
	Comments    int    `json:"Comments"`
	CodeLines   int    `json:"CodeLines"`
	FilesF      string `json:"FilesF"`
	LinesF      string `json:"LinesF"`
	BlankLinesF string `json:"BlankLinesF"`
	CommentsF   string `json:"CommentsF"`
	CodeLinesF  string `json:"CodeLinesF"`
	Excluded    bool   `json:"Excluded,omitempty"`
	// Everywhere marks a language the global set excludes, which this repository's own
	// switch cannot change - see utils.LanguageExclusion.
	Everywhere bool `json:"Everywhere,omitempty"`
	// Percentage is its share of the repository's total, RelativePct its bar's width.
	Percentage  float64 `json:"Percentage"`
	RelativePct float64 `json:"-"`
	// Reselects names the repository when it is left out of every total: switching one of
	// its languages on then counts it again.
	Reselects string `json:"-"`
}

type BranchData struct {
	Branch      string `json:"Branch"`
	Lines       int    `json:"Lines"`
	BlankLines  int    `json:"BlankLines"`
	Comments    int    `json:"Comments"`
	CodeLines   int    `json:"CodeLines"`
	LinesF      string `json:"LinesF"`
	BlankLinesF string `json:"BlankLinesF"`
	CommentsF   string `json:"CommentsF"`
	CodeLinesF  string `json:"CodeLinesF"`
}

type RepositoryDetailData struct {
	Repository       string                   `json:"Repository"`
	MainBranch       string                   `json:"MainBranch"`
	Organization     string                   `json:"Organization"`
	TotalFiles       int                      `json:"TotalFiles"`
	TotalLines       int                      `json:"TotalLines"`
	TotalBlankLines  int                      `json:"TotalBlankLines"`
	TotalComments    int                      `json:"TotalComments"`
	TotalCodeLines   int                      `json:"TotalCodeLines"`
	TotalLinesF      string                   `json:"TotalLinesF"`
	TotalBlankLinesF string                   `json:"TotalBlankLinesF"`
	TotalCommentsF   string                   `json:"TotalCommentsF"`
	TotalCodeLinesF  string                   `json:"TotalCodeLinesF"`
	Languages        []RepositoryLanguageData `json:"Languages"`
	// Tree is the repository's folders, the ones left out included and marked.
	Tree *utils.FolderNode `json:"Tree"`
	// Folders are the folders left out, FoldersCodeLines the code lines they would add,
	// and FullCodeLines the total with them counted.
	Folders          []string     `json:"Folders,omitempty"`
	FoldersCodeLines int          `json:"FoldersCodeLines,omitempty"`
	FullCodeLines    int          `json:"FullCodeLines"`
	OtherBranches    []BranchData `json:"OtherBranches"`
	Platform         string       `json:"Platform"`
	// ShareOfTotal is the repository's percentage of everything counted.
	ShareOfTotal float64 `json:"ShareOfTotal"`
	// RepoKey identifies the repository to /api/repo-languages and /api/repo-folders.
	RepoKey string `json:"RepoKey"`
	// Deselected is set when the repository is left out of every total.
	Deselected bool `json:"Deselected,omitempty"`
}

// CountedLanguages are the languages counted here, for the panel's main list.
func (d *RepositoryDetailData) CountedLanguages() []RepositoryLanguageData {
	return d.languagesWhere(func(l RepositoryLanguageData) bool { return !l.Excluded })
}

// LeftOutLanguages are the ones this repository leaves out of its own total.
func (d *RepositoryDetailData) LeftOutLanguages() []RepositoryLanguageData {
	return d.languagesWhere(func(l RepositoryLanguageData) bool { return l.Excluded && !l.Everywhere })
}

// LeftOutEverywhere are the ones left out of every repository, which only the results
// page can switch.
func (d *RepositoryDetailData) LeftOutEverywhere() []RepositoryLanguageData {
	return d.languagesWhere(func(l RepositoryLanguageData) bool { return l.Everywhere })
}

func (d *RepositoryDetailData) languagesWhere(keep func(RepositoryLanguageData) bool) []RepositoryLanguageData {
	var kept []RepositoryLanguageData
	for _, lang := range d.Languages {
		if keep(lang) {
			kept = append(kept, lang)
		}
	}
	return kept
}

type PageData struct {
	Languages    []LanguageData
	RawLanguages []LanguageData      // unsummarized per-language rows, as served by /api/languages
	GlobalReport Globalinfo          // adjusted for deselected repos; see utils.AdjustGlobalInfo
	Repositories []RepositoryData    // repositories counted in the totals above
	SkippedRepos []utils.SkippedRepo // repos the analysis phase could not complete (clone timeout/failure, analysis error)
	ScanSummary  *ScanSummaryView    // per-run repository breakdown; nil on older result sets
	Platform     string

	ReposWithOwnExclusions int // repositories excluding languages of their own

	// SelectionActive is true when the page departs from the full scan, which is when
	// there is something to reset and a separate report to build.
	SelectionActive bool

	// Deselection: repositories analyzed but removed from every total by the user.
	// Deselected is empty and RawTotalLinesOfCode equals GlobalReport.TotalLinesOfCode
	// on an untouched selection, so the page renders exactly as before.
	// TableRows is every repository in ranked order, with Deselected set on the excluded
	// ones. The table renders from this single list so a deselected repository keeps its
	// position instead of jumping to the bottom — its size relative to the others is
	// usually why it was being looked at, and losing that ordering makes the effect of the
	// change hard to judge and the row hard to find again.
	TableRows           []RepositoryData
	Deselected          []RepositoryData
	DeselectedCount     int
	RawTotalLinesOfCode string // total across every analyzed repository, for comparison
	ScannedRepositories int    // counted + deselected, i.e. every repository with results

	// NotCounted lists the repositories the scan found but did not analyze.
	NotCounted NotCountedView
	// LeftOut says what the user changed, for the banner above the table.
	LeftOut LeftOutView
}

// TotalCodeLines is every line counted right now.
func (p PageData) TotalCodeLines() int {
	total := 0
	for _, repo := range p.Repositories {
		total += repo.CodeLines
	}
	return total
}

// LargestCodeLines is the size of the largest repository counted, which the table's bars
// are drawn against.
func (p PageData) LargestCodeLines() int {
	largest := 0
	for _, repo := range p.Repositories {
		largest = max(largest, repo.CodeLines)
	}
	return largest
}

// PlatformLabel names where the repositories came from.
func (p PageData) PlatformLabel() string {
	switch p.GlobalReport.DevOpsPlatform {
	case "github":
		return "GitHub"
	case "gitlab":
		return "GitLab"
	case "bitbucket":
		return "Bitbucket Cloud"
	case "bitbucket_dc":
		return "Bitbucket Data Center"
	case "azure":
		return "Azure DevOps"
	default:
		return ""
	}
}

// Changed reports whether the user changed anything about a repository.
func (p PageData) Changed(row RepositoryData) bool { return p.LeftOut.changedKeys[row.Key] }

// FoundLine says what became of every repository the scan found, e.g. "1,139 found: 511
// archived, 2 empty". Empty when they are all counted, or when the scan kept no summary.
func (p PageData) FoundLine() string {
	if p.ScanSummary == nil {
		return ""
	}
	var parts []string
	for _, part := range []struct {
		count int
		label string
	}{
		{p.ScanSummary.Archived, "archived"},
		{p.ScanSummary.Empty, "empty"},
		{p.ScanSummary.Excluded, "excluded in the scan settings"},
		{p.ScanSummary.Skipped, "not analyzed"},
		{p.ScanSummary.Deselected, "left out by you"},
	} {
		if part.count > 0 {
			parts = append(parts, withThousands(part.count)+" "+part.label)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return withThousands(p.ScanSummary.Scanned) + " found: " + strings.Join(parts, ", ")
}

// CountedLanguages are the languages that count, for the panel's main list.
func (p PageData) CountedLanguages() []LanguageData {
	return p.languagesWhere(func(l LanguageData) bool { return !l.Excluded })
}

// LeftOutLanguages are the languages the user switched off for every repository.
func (p PageData) LeftOutLanguages() []LanguageData {
	defaults := utils.DefaultLanguageExclusion()
	return p.languagesWhere(func(l LanguageData) bool { return l.Excluded && !defaults.Excludes(l.Language) })
}

// DefaultLeftOutLanguages are the ones left out because SonarQube does not count them
// with its default settings.
func (p PageData) DefaultLeftOutLanguages() []LanguageData {
	defaults := utils.DefaultLanguageExclusion()
	return p.languagesWhere(func(l LanguageData) bool { return l.Excluded && defaults.Excludes(l.Language) })
}

func (p PageData) languagesWhere(keep func(LanguageData) bool) []LanguageData {
	var kept []LanguageData
	for _, lang := range p.Languages {
		if keep(lang) {
			kept = append(kept, lang)
		}
	}
	return kept
}

// NotCountedView is the repositories found but not analyzed, by reason.
type NotCountedView struct {
	Archived []utils.NotCountedRepo
	Empty    []utils.NotCountedRepo
}

// Total is how many repositories the box lists.
func (v NotCountedView) Total() int { return len(v.Archived) + len(v.Empty) }

func buildNotCountedView(repos []utils.NotCountedRepo) NotCountedView {
	var view NotCountedView
	for _, repo := range repos {
		if repo.Reason == utils.NotCountedEmpty {
			view.Empty = append(view.Empty, repo)
		} else {
			view.Archived = append(view.Archived, repo)
		}
	}
	// The most recently used first: those are the ones worth a second look.
	sort.SliceStable(view.Archived, func(i, j int) bool { return view.Archived[i].LastPush > view.Archived[j].LastPush })
	return view
}

// LeftOutView describes how the page departs from the full scan.
type LeftOutView struct {
	// Items are what is left out, e.g. "1 folder in web-app".
	Items []string
	// Added are the languages counted although SonarQube would not by default.
	Added string
	// Lines is how many code lines that takes off the full scan, or adds when More is set.
	Lines    string
	More     bool
	FullScan string
	// ReviewURL is the page of the one repository changed; ChangedRepos is how many were,
	// and changedKeys which.
	ReviewURL    string
	ChangedRepos int
	changedKeys  map[string]bool
}

// buildLeftOutView describes the current selection. rows is every repository as the table
// lists it, languages the page's languages, and fullScan the lines the full scan counts.
func buildLeftOutView(rows []RepositoryData, languages []LanguageData, excluded utils.LanguageExclusion, fullScan int) LeftOutView {
	view := LeftOutView{FullScan: utils.FormatCodeLines(float64(fullScan))}

	repoLanguages := excluded.RepoExclusions()
	var deselected, withLanguages, withFolders, changed []RepositoryData
	folders, counted := 0, 0
	for _, row := range rows {
		counted += row.CodeLines
		switch {
		case row.Deselected:
			deselected = append(deselected, row)
		case len(repoLanguages[row.Key]) == 0 && len(row.FoldersLeftOut) == 0:
			continue
		}
		changed = append(changed, row)
		if row.Deselected {
			continue
		}
		if len(repoLanguages[row.Key]) > 0 {
			withLanguages = append(withLanguages, row)
		}
		if len(row.FoldersLeftOut) > 0 {
			withFolders = append(withFolders, row)
			folders += len(row.FoldersLeftOut)
		}
	}

	where := func(repos []RepositoryData) string {
		if len(repos) == 1 {
			return repos[0].Repository
		}
		return fmt.Sprintf("%d repositories", len(repos))
	}
	if len(deselected) > 0 {
		view.Items = append(view.Items, where(deselected))
	}
	defaults := utils.DefaultLanguageExclusion()
	var off, on []string
	for _, lang := range languages {
		if isDefault := defaults.Excludes(lang.Language); lang.Excluded && !isDefault {
			off = append(off, lang.Language)
		} else if !lang.Excluded && isDefault {
			on = append(on, lang.Language)
		}
	}
	if len(off) > 0 {
		view.Items = append(view.Items, strings.Join(off, ", ")+" in every repository")
	}
	view.Added = strings.Join(on, ", ")
	if len(withLanguages) == 1 {
		view.Items = append(view.Items, strings.Join(repoLanguages[withLanguages[0].Key], ", ")+" in "+withLanguages[0].Repository)
	} else if len(withLanguages) > 1 {
		view.Items = append(view.Items, "some languages in "+where(withLanguages))
	}
	if folders > 0 {
		view.Items = append(view.Items, plural(folders, "folder")+" in "+where(withFolders))
	}

	view.ChangedRepos = len(changed)
	view.changedKeys = make(map[string]bool, len(changed))
	for _, row := range changed {
		view.changedKeys[row.Key] = true
	}
	if len(changed) == 1 {
		view.ReviewURL = repositoryPageURL(changed[0].Repository, changed[0].Branch)
	}
	difference := fullScan - counted
	if difference < 0 {
		view.More = true
		difference = -difference
	}
	view.Lines = utils.FormatCodeLines(float64(difference))
	return view
}

// plural writes a count and its noun: "1 folder", "1,242 folders", "2 repositories".
func plural(n int, noun string) string {
	if n != 1 {
		if stem, ok := strings.CutSuffix(noun, "y"); ok {
			noun = stem + "ies"
		} else {
			noun += "s"
		}
	}
	return withThousands(n) + " " + noun
}

// chipsShown is how many languages a repository's row offers a checkbox for; its page has
// the rest.
const chipsShown = 2

// topChips are the largest languages of a repository that its row can switch. The ones
// left out of every repository are not among them: those are switched in the panel.
func topChips(row RepositoryData) []utils.LanguageShare {
	chips := make([]utils.LanguageShare, 0, chipsShown)
	for _, chip := range row.LanguageChips {
		if !chip.Everywhere && len(chips) < chipsShown {
			chips = append(chips, chip)
		}
	}
	return chips
}

// moreLanguages is how many languages a repository has beyond the ones its row shows.
func moreLanguages(row RepositoryData) int {
	languages := 0
	for _, codeLines := range row.LanguageLines {
		if codeLines > 0 {
			languages++
		}
	}
	return languages - len(topChips(row))
}

func repositoryPageURL(repository, branch string) string {
	return (&url.URL{Path: "/repository/" + repository + "/" + branch}).String()
}

// ScanSummaryView is the template-facing view of utils.ScanSummary. Analyzed is
// adjusted for repos that failed during the analysis phase, and Skipped is that
// failure count, so the row reconciles: Scanned = Analyzed + Archived + Empty + Excluded + Skipped.
//
// Deselected is reported separately and is NOT subtracted from Analyzed: those
// repositories were analyzed, and Excluded already means "filtered out before
// analysis". Folding them together would break the reconciliation above.
type ScanSummaryView struct {
	Scanned    int
	Analyzed   int
	Archived   int
	Empty      int
	Excluded   int
	Skipped    int
	Deselected int
}

var globalInfo Globalinfo       // Variable pour stocker les infos globales
var languageData []LanguageData // Variable pour stocker les données des langages

// dataMu guards globalInfo, languageData and currentPage. The deselection endpoint
// rebuilds all three while other requests are being served, so unlike the original
// load-once-at-startup design they can no longer be read unsynchronized.
var dataMu sync.RWMutex

// currentPage is the view every handler renders from. Held here rather than captured
// by the handler closures so a rebuild is visible to requests already registered.
var currentPage PageData

func getGlobalInfo() Globalinfo {
	dataMu.RLock()
	defer dataMu.RUnlock()
	return globalInfo
}

func getLanguageData() []LanguageData {
	dataMu.RLock()
	defer dataMu.RUnlock()
	return languageData
}

// snapshot returns the current view. Callers get a copy of the struct, so the slices
// inside must be treated as read-only — a rebuild replaces them rather than mutating
// them in place, which keeps concurrent readers consistent without deep copying.
func snapshot() PageData {
	dataMu.RLock()
	defer dataMu.RUnlock()
	return currentPage
}

// publish installs a freshly loaded view.
func publish(pd PageData) {
	dataMu.Lock()
	defer dataMu.Unlock()
	currentPage = pd
	globalInfo = pd.GlobalReport
	languageData = pd.RawLanguages
}

// isMainBranch checks if a branch name is a main/default branch
func isMainBranch(branchName string) bool {
	mainBranches := []string{"main", "master", "develop", "development", "default"}
	for _, main := range mainBranches {
		if branchName == main {
			return true
		}
	}
	return false
}

// getRepositoryData collects every analyzed repository. The layout logic — inventory
// discovery, per-platform naming and the deselection key — lives in pkg/utils, so this
// page and the generated reports read through exactly the same rules. They used to carry
// separate copies, and the drift between them produced repositories that were deselected
// here yet still counted in the PDF.
func getRepositoryData() ([]RepositoryData, error) {
	return utils.ReadRepositoryData(resultsBaseDir)
}

func detectPlatformAndReadAnalysis() (string, []byte, error) {
	spec, data, err := utils.DetectPlatform(resultsBaseDir)
	return spec.Name, data, err
}

// getFirstPartForPlatform returns the leading component of a result file name — the
// organization for GitHub and GitLab, the project key for Azure and Bitbucket.
func getFirstPartForPlatform(platform string, branch AnalysisResult_ProjectBranch, repoName string) string {
	spec, ok := utils.PlatformSpecFor(platform)
	if !ok {
		return branch.Org
	}
	return spec.FirstPart(branch)
}

// Helper function for cases where we only have orgName and repoName
func getFirstPartForFilename(platform, orgName, repoName string) string {
	switch platform {
	case "azure":
		// Azure uses ProjectKey (equals repoName) for filenames
		return repoName
	case "bitbucket", "bitbucket_dc":
		// Bitbucket uses ProjectKey for filenames - need to look it up from analysis results
		_, analysisFile, err := detectPlatformAndReadAnalysis()
		if err == nil {
			var analysisResult AnalysisResult
			err = json.Unmarshal(analysisFile, &analysisResult)
			if err == nil {
				// Find the repository and get its ProjectKey
				for _, branch := range analysisResult.ProjectBranches {
					if branch.RepoSlug == repoName {
						if branch.ProjectKey != "" {
							return branch.ProjectKey
						}
						break
					}
				}
			}
		}
		// Fallback to orgName if ProjectKey lookup fails
		return orgName
	case "github", "gitlab", "file":
		// GitHub, GitLab, and file use Org
		return orgName
	default:
		// Default fallback to Org
		return orgName
	}
}

func getOtherBranchesData(orgName, repoName, currentBranch string) []BranchData {
	var branches []BranchData

	// Detect platform to know which naming pattern to use
	platform, _, err := detectPlatformAndReadAnalysis()
	if err != nil {
		fmt.Printf("Warning: Could not detect platform: %v\n", err)
		return branches
	}

	// Get the correct first part for filename based on platform
	firstPart := getFirstPartForFilename(platform, orgName, repoName)

	// Look for all byfile reports for this repository (different branches).
	// Producer writes Result_<Org>__<Repo>__<Branch>_byfile.json (see golc.go and
	// the byfile path constructed above) — `__` between fields, `_byfile` tail.
	pattern := buildSecurePath(byFileReportDir,
		fmt.Sprintf("Result_%s__%s__*_byfile.json",
			sanitizePathComponent(firstPart),
			sanitizePathComponent(repoName)))
	matches, err := filepath.Glob(pattern)
	if err != nil {
		fmt.Printf("Warning: Could not search for branch files: %v\n", err)
		return branches
	}

	for _, filePath := range matches {
		// Extract branch name from filename
		filename := filepath.Base(filePath)
		// Format: Result_<Org>__<Repo>__<Branch>_byfile.json
		// Extract the branch by trimming the known prefix and suffix; with the
		// `__` field separator the result is unambiguous regardless of any `_`
		// inside Org / Repo / Branch.
		prefix := fmt.Sprintf("Result_%s__%s__", sanitizePathComponent(firstPart), sanitizePathComponent(repoName))
		suffix := "_byfile.json"
		if !strings.HasPrefix(filename, prefix) || !strings.HasSuffix(filename, suffix) {
			continue
		}
		branchName := strings.TrimSuffix(strings.TrimPrefix(filename, prefix), suffix)

		// Skip the current branch (it's already shown in the main stats)
		if branchName == currentBranch {
			continue
		}

		// Read the byfile report for this branch
		data, err := os.ReadFile(filePath)
		if err != nil {
			fmt.Printf("Warning: Could not read branch file %s: %v\n", filePath, err)
			continue
		}

		var branchReport struct {
			TotalLines      int `json:"TotalLines"`
			TotalBlankLines int `json:"TotalBlankLines"`
			TotalComments   int `json:"TotalComments"`
			TotalCodeLines  int `json:"TotalCodeLines"`
		}

		err = json.Unmarshal(data, &branchReport)
		if err != nil {
			fmt.Printf("Warning: Could not parse branch file %s: %v\n", filePath, err)
			continue
		}

		// Create formatted branch data
		branchData := BranchData{
			Branch:      branchName,
			Lines:       branchReport.TotalLines,
			BlankLines:  branchReport.TotalBlankLines,
			Comments:    branchReport.TotalComments,
			CodeLines:   branchReport.TotalCodeLines,
			LinesF:      utils.FormatCodeLines(float64(branchReport.TotalLines)),
			BlankLinesF: utils.FormatCodeLines(float64(branchReport.TotalBlankLines)),
			CommentsF:   utils.FormatCodeLines(float64(branchReport.TotalComments)),
			CodeLinesF:  utils.FormatCodeLines(float64(branchReport.TotalCodeLines)),
		}

		branches = append(branches, branchData)
	}

	return branches
}

func getRepositoryDetailData(repoName, branchName string) (*RepositoryDetailData, error) {
	// Detect platform and read analysis results
	platform, analysisFile, err := detectPlatformAndReadAnalysis()
	if err != nil {
		return nil, fmt.Errorf("error reading analysis file: %v", err)
	}

	var analysisResult AnalysisResult
	err = json.Unmarshal(analysisFile, &analysisResult)
	if err != nil {
		return nil, fmt.Errorf("error decoding analysis result file: %v", err)
	}

	// Find the repository in analysis results
	var orgName string
	var foundBranch *ProjectBranch
	for _, branch := range analysisResult.ProjectBranches {
		if branch.RepoSlug == repoName {
			orgName = branch.Org
			foundBranch = &branch
			break
		}
	}

	if foundBranch == nil {
		return nil, fmt.Errorf("repository %s not found in analysis results", repoName)
	}

	// Read the byfile report for totals
	// Use getFirstPartForPlatform with the branch object to get correct ProjectKey for Bitbucket
	var firstPart string
	if foundBranch != nil {
		firstPart = getFirstPartForPlatform(platform, *foundBranch, repoName)
	} else {
		firstPart = getFirstPartForFilename(platform, orgName, repoName)
	}
	var byFileReportPath string
	if platform == "file" {
		byFileReportPath = buildSecurePath(byFileReportDir,
			fmt.Sprintf("Result_%s_byfile.json", sanitizePathComponent(repoName)))
	} else {
		byFileReportPath = buildSecurePath(byFileReportDir,
			fmt.Sprintf("Result_%s__%s__%s_byfile.json",
				sanitizePathComponent(firstPart),
				sanitizePathComponent(repoName),
				sanitizePathComponent(branchName)))
	}

	byFileData, err := os.ReadFile(byFileReportPath)
	if err != nil {
		return nil, fmt.Errorf("error reading byfile report %s: %v", byFileReportPath, err)
	}

	var byFileReport struct {
		TotalLines      int              `json:"TotalLines"`
		TotalBlankLines int              `json:"TotalBlankLines"`
		TotalComments   int              `json:"TotalComments"`
		TotalCodeLines  int              `json:"TotalCodeLines"`
		Results         []utils.RepoFile `json:"Results"`
	}

	err = json.Unmarshal(byFileData, &byFileReport)
	if err != nil {
		return nil, fmt.Errorf("error decoding byfile report: %v", err)
	}

	// Read the bylanguage report for language breakdown
	var byLanguageReportPath string
	if platform == "file" {
		byLanguageReportPath = buildSecurePath(byLanguageReportDir,
			fmt.Sprintf("Result_%s.json", sanitizePathComponent(repoName)))
	} else {
		byLanguageReportPath = buildSecurePath(byLanguageReportDir,
			fmt.Sprintf("Result_%s__%s__%s.json",
				sanitizePathComponent(firstPart),
				sanitizePathComponent(repoName),
				sanitizePathComponent(branchName)))
	}

	languageData, err := os.ReadFile(byLanguageReportPath)
	if err != nil {
		return nil, fmt.Errorf("error reading bylanguage report %s: %v", byLanguageReportPath, err)
	}

	var languageReport struct {
		TotalFiles      int                      `json:"TotalFiles"`
		TotalLines      int                      `json:"TotalLines"`
		TotalBlankLines int                      `json:"TotalBlankLines"`
		TotalComments   int                      `json:"TotalComments"`
		TotalCodeLines  int                      `json:"TotalCodeLines"`
		Results         []RepositoryLanguageData `json:"Results"`
	}

	err = json.Unmarshal(languageData, &languageReport)
	if err != nil {
		return nil, fmt.Errorf("error decoding bylanguage report: %v", err)
	}

	// The repository counts under the global set plus its own exclusions, and its switches
	// address it by the same key the results page uses.
	repoKey := utils.DeselectionKeyForRepo(platform, firstPart, repoName, branchName)
	excluded := utils.LoadLanguageExclusion(resultsBaseDir).ForRepo(repoKey)

	// What the repository leaves out by folder comes off every figure first, as if those
	// files had not been scanned.
	folders := excluded.Folders()
	foldersTotal := folders.Total()

	// Process language data to add formatted fields
	totalCodeLines := 0
	largest := 0
	formattedLanguages := make([]RepositoryLanguageData, 0, len(languageReport.Results))
	for _, lang := range languageReport.Results {
		out := folders.Languages[lang.Language]
		lang.Files -= out.Files
		lang.Lines -= out.Lines
		lang.BlankLines -= out.BlankLines
		lang.Comments -= out.Comments
		lang.CodeLines -= out.CodeLines
		lang.FilesF = utils.FormatCodeLines(float64(lang.Files))
		lang.LinesF = utils.FormatCodeLines(float64(lang.Lines))
		lang.BlankLinesF = utils.FormatCodeLines(float64(lang.BlankLines))
		lang.CommentsF = utils.FormatCodeLines(float64(lang.Comments))
		lang.CodeLinesF = utils.FormatCodeLines(float64(lang.CodeLines))
		lang.Excluded = excluded.Excludes(lang.Language)
		lang.Everywhere = excluded.ExcludesEverywhere(lang.Language)
		if !lang.Excluded {
			totalCodeLines += lang.CodeLines
			largest = max(largest, lang.CodeLines)
		}
		formattedLanguages = append(formattedLanguages, lang)
	}
	for i := range formattedLanguages {
		if lang := &formattedLanguages[i]; !lang.Excluded {
			lang.Percentage = percentOf(lang.CodeLines, totalCodeLines)
			lang.RelativePct = percentOf(lang.CodeLines, largest)
		}
	}
	// Largest first, and by name where they tie, so a row never moves on its own.
	sort.SliceStable(formattedLanguages, func(i, j int) bool {
		if formattedLanguages[i].CodeLines != formattedLanguages[j].CodeLines {
			return formattedLanguages[i].CodeLines > formattedLanguages[j].CodeLines
		}
		return formattedLanguages[i].Language < formattedLanguages[j].Language
	})

	// Get other branches by finding all byfile reports for this repository
	otherBranches := getOtherBranchesData(orgName, repoName, branchName)

	totalLines := byFileReport.TotalLines - foldersTotal.Lines
	totalBlankLines := byFileReport.TotalBlankLines - foldersTotal.BlankLines
	totalComments := byFileReport.TotalComments - foldersTotal.Comments
	foldersCodeLines := folders.CountedCodeLines(excluded)

	repoDetail := &RepositoryDetailData{
		Repository:       repoName,
		MainBranch:       branchName,
		Organization:     orgName,
		TotalFiles:       len(byFileReport.Results) - foldersTotal.Files,
		TotalLines:       totalLines,
		TotalBlankLines:  totalBlankLines,
		TotalComments:    totalComments,
		TotalCodeLines:   totalCodeLines,
		TotalLinesF:      utils.FormatCodeLines(float64(totalLines)),
		TotalBlankLinesF: utils.FormatCodeLines(float64(totalBlankLines)),
		TotalCommentsF:   utils.FormatCodeLines(float64(totalComments)),
		TotalCodeLinesF:  utils.FormatCodeLines(float64(totalCodeLines)),
		Languages:        formattedLanguages,
		Tree:             utils.BuildFolderTree(repoName, byFileReport.Results, excluded),
		Folders:          folders.Folders,
		FoldersCodeLines: foldersCodeLines,
		FullCodeLines:    totalCodeLines + foldersCodeLines,
		OtherBranches:    otherBranches,
		Platform:         platform,
		ShareOfTotal:     percentOf(totalCodeLines, snapshot().TotalCodeLines()),
		RepoKey:          repoKey,
		Deselected:       utils.LoadDeselectionSet(resultsBaseDir).Contains(repoKey),
	}

	// A deselected repository counts nothing, and its page says so the way its table row
	// does: zero code lines and every language switched off.
	if repoDetail.Deselected {
		repoDetail.TotalCodeLines = 0
		repoDetail.TotalCodeLinesF = utils.FormatCodeLines(0)
		repoDetail.ShareOfTotal = 0
		for i := range repoDetail.Languages {
			repoDetail.Languages[i].Excluded = true
			if !repoDetail.Languages[i].Everywhere {
				repoDetail.Languages[i].Reselects = repoName
			}
		}
	}

	return repoDetail, nil
}

func startServer(port int) {
	fmt.Printf("✅ Server started on http://localhost:%d\n", port)
	fmt.Println("✅ Please type < Ctrl+C > to stop the server")
	http.ListenAndServe(fmt.Sprintf(":%d", port), nil)
}

func isPortOpen(port int) bool {
	address := fmt.Sprintf("localhost:%d", port)
	conn, err := net.Dial("tcp", address)
	if err != nil {
		return false
	}
	defer conn.Close()
	return true
}

func ZipDirectory(source, target string) error {
	zipFile, err := os.Create(target)
	if err != nil {
		return err
	}
	defer zipFile.Close()

	zipWriter := zip.NewWriter(zipFile)
	defer zipWriter.Close()

	return filepath.Walk(source, func(file string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		relativePath, err := filepath.Rel(filepath.Dir(source), file)
		if err != nil {
			return err
		}

		if fi.IsDir() {
			_, err := zipWriter.Create(relativePath + "/")
			return err
		}

		fileToZip, err := os.Open(file)
		if err != nil {
			return err
		}
		defer fileToZip.Close()

		writer, err := zipWriter.Create(relativePath)
		if err != nil {
			return err
		}

		_, err = io.Copy(writer, fileToZip)
		return err
	})
}

// zipResults builds the archive of every result and serves it. The page asks for the two
// in turn - ?prepare=1 builds it, ?ready=1 serves what was just built - because building a
// large one takes a while, and the page can only tell the user so if it knows when it ends.
//
// A prepared archive is served once. A browser repeats the ?ready=1 address when a download
// is retried, by when the selection may have changed, so it is then built again.
func zipResults(w http.ResponseWriter, r *http.Request) {
	prepared := zipPrepared.Swap(false)
	if r.URL.Query().Get("ready") == "" || !prepared {
		if err := buildResultsZip(); err != nil {
			http.Error(w, "Error creating zip file", http.StatusInternalServerError)
			return
		}
		if r.URL.Query().Get("prepare") != "" {
			zipPrepared.Store(true)
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	w.Header().Set(contentTypeHeader, applicationZipType)
	w.Header().Set("Content-Disposition", "attachment; filename="+resultsZipFile)
	http.ServeFile(w, r, resultsZipFile)
}

const resultsZipFile = "Results.zip"

// zipPrepared is whether the archive on disk was just prepared and not served yet.
var zipPrepared atomic.Bool

func buildResultsZip() error {
	// Bring every offered report up to date first. Reports are generated on demand, so
	// without this the archive could contain artifacts built from an earlier selection —
	// and unlike a single download, nothing about a ZIP tells the recipient that.
	// Results/customized is inside the tree, so both variants are picked up.
	//
	// A generation failure is logged rather than fatal: the archive still carries the
	// per-repository results, which are what a user most needs from it.
	regenerateMu.Lock()
	if err := syncReportVariantsLocked(); err != nil {
		fmt.Println("⚠️  report generation failed while building the archive:", err)
	}
	regenerateMu.Unlock()

	return ZipDirectory("./Results", resultsZipFile)
}

// buildLanguageSummary converts raw language data into a sorted, percentage-annotated
// slice. Excluded languages stay listed, so they can be switched back on, but take no
// share of the total.
//
// counted holds each language's lines that count, summed over the repositories' own
// counts, and excludedIn how many counted repositories exclude it of their own. With a
// nil counted - an aggregate file with no per-repository detail - a language counts in
// full unless the global set excludes it.
func buildLanguageSummary(rawData []LanguageData, excluded utils.LanguageExclusion, counted, excludedIn map[string]int) []LanguageData {
	totals := make(map[string]int)
	for _, r := range rawData {
		totals[r.Language] += r.CodeLines
	}

	countedTotal := 0
	var languages []LanguageData
	for lang, total := range totals {
		isExcluded := excluded.ExcludesEverywhere(lang)
		countedLines := total
		switch {
		case isExcluded:
			countedLines = 0
		case counted != nil:
			countedLines = counted[lang]
		}
		countedTotal += countedLines
		languages = append(languages, LanguageData{
			Language:        lang,
			CodeLines:       total,
			CodeLinesF:      utils.FormatCodeLines(float64(total)),
			Excluded:        isExcluded,
			CountedLines:    countedLines,
			CountedLinesF:   utils.FormatCodeLines(float64(countedLines)),
			ExcludedInRepos: excludedIn[lang],
		})
	}

	applyLanguagePercentages(languages, countedTotal)

	// Ties break on name: several languages at the same size would otherwise swap places
	// between reloads, and with a switch on every row that reads as the list jumping.
	sort.Slice(languages, func(i, j int) bool {
		if languages[i].CodeLines != languages[j].CodeLines {
			return languages[i].CodeLines > languages[j].CodeLines
		}
		return languages[i].Language < languages[j].Language
	})
	// Bars are drawn against the largest language that counts. The order stays by scanned
	// size, so switching a language off in some repositories shortens its bar without
	// moving its row.
	maxLOC := 0
	for _, lang := range languages {
		maxLOC = max(maxLOC, lang.CountedLines)
	}
	for i := range languages {
		languages[i].RelativePct = percentOf(languages[i].CountedLines, maxLOC)
	}
	return languages
}

// withLanguagesOnlyInDeselected appends a zero-line row for every scanned language that
// appears only in deselected repositories.
//
// Without a row such a language has no switch, and since the page posts the complete
// selection from its switches, flipping any other one would drop it from the selection:
// it would silently start counting once its repository is selected again. Listing it keeps
// the page's view of the selection complete, so a change - or a reset to the defaults -
// always sets every language deliberately.
func withLanguagesOnlyInDeselected(languages []LanguageData, excluded utils.LanguageExclusion) ([]LanguageData, error) {
	all, err := scannedLanguages()
	if err != nil {
		return nil, err
	}
	listed := make(map[string]bool, len(languages))
	for _, lang := range languages {
		listed[lang.Language] = true
	}
	for _, lang := range all {
		if !listed[lang] {
			languages = append(languages, LanguageData{
				Language:       lang,
				CodeLinesF:     utils.FormatCodeLines(0),
				Excluded:       excluded.Excludes(lang),
				OnlyDeselected: true,
			})
		}
	}
	return languages, nil
}

// applyLanguagePercentages sets the Percentage field for each language entry, as its
// counted lines' share of the counted total. Excluded languages get zero.
func applyLanguagePercentages(languages []LanguageData, countedTotal int) {
	for i := range languages {
		if languages[i].Excluded || countedTotal == 0 {
			languages[i].Percentage = 0
		} else {
			languages[i].Percentage = float64(languages[i].CountedLines) / float64(countedTotal) * 100
		}
	}
}

// loadApplicationData loads and processes all required data files
func loadApplicationData() (PageData, error) {
	var pageData PageData

	// The persisted selections, applied to everything below.
	deselectedSet := utils.LoadDeselectionSet(resultsBaseDir)
	excluded := utils.LoadLanguageExclusion(resultsBaseDir)

	// Language totals are computed here from the per-repository result files rather than
	// read from the generated code_lines_by_language.json. Reports are written on demand,
	// so that file is not necessarily current — reading it could show a language chart
	// describing a different repository set than this page's own table.
	//
	// Locals, not the package vars: publish is the only writer of those, so a failed load
	// cannot leave the served view half-updated.
	totals, repoTotals, err := utils.CollectResultTotals(resultsBaseDir, deselectedSet, excluded)
	if err != nil {
		return pageData, fmt.Errorf("error reading per-repository result files: %v", err)
	}
	// What each language counts for, and how many counted repositories exclude it of
	// their own: the Languages card shows a language excluded by some repositories as
	// partly counted rather than all or nothing.
	countedByLanguage := utils.CountedByLanguage(repoTotals)
	excludedIn := make(map[string]int)
	repoExclusions := excluded.RepoExclusions()
	// The selection as it applies to the repositories still counted: what the note, the
	// summary line and the reports label describe.
	counted := excluded.WithoutRepos(deselectedSet)
	for _, rt := range repoTotals {
		for _, lang := range repoExclusions[rt.Key] {
			excludedIn[lang]++
		}
	}
	rawLanguages := make([]LanguageData, 0, len(totals))
	for language, codeLines := range totals {
		rawLanguages = append(rawLanguages, LanguageData{Language: language, CodeLines: codeLines})
	}
	// Sorted so the page is stable across reloads (Go map order is randomized).
	sort.Slice(rawLanguages, func(i, j int) bool {
		if rawLanguages[i].CodeLines != rawLanguages[j].CodeLines {
			return rawLanguages[i].CodeLines > rawLanguages[j].CodeLines
		}
		return rawLanguages[i].Language < rawLanguages[j].Language
	})

	// Fall back to the aggregate file when the per-repository files yield nothing — an
	// older or partial result set may have only the aggregate. The fallback is skipped
	// when a selection is active, because that file describes a repository set the
	// selection has not been applied to and would contradict the table.
	if len(rawLanguages) == 0 && len(deselectedSet) == 0 {
		if aggregate, readErr := os.ReadFile(codeLinesLanguageFile); readErr == nil {
			if json.Unmarshal(aggregate, &rawLanguages) != nil {
				rawLanguages = nil
			}
		}
		countedByLanguage = nil // the aggregate carries no per-repository detail
	}

	languages := buildLanguageSummary(rawLanguages, excluded, countedByLanguage, excludedIn)
	if len(deselectedSet) > 0 {
		languages, err = withLanguagesOnlyInDeselected(languages, excluded)
		if err != nil {
			return pageData, fmt.Errorf("error reading per-repository result files: %v", err)
		}
	}
	data0, err := os.ReadFile(globalReportFile)
	if err != nil {
		return pageData, fmt.Errorf("error reading GlobalReport.json file: %v", err)
	}

	var info Globalinfo
	err = json.Unmarshal(data0, &info)
	if err != nil {
		return pageData, fmt.Errorf("error decoding JSON GlobalReport.json file: %v", err)
	}
	rawTotalLOC := info.TotalLinesOfCode
	if !excluded.Matches(info.ExcludedLanguages) {
		// GlobalReport.json was counted under another language selection - the defaults,
		// or an older version's - so the whole-scan figure is recounted under this one.
		_, allRepoTotals, err := utils.CollectResultTotals(resultsBaseDir, nil, excluded)
		if err != nil {
			return pageData, fmt.Errorf("error reading per-repository result files: %v", err)
		}
		all := 0
		for _, rt := range allRepoTotals {
			all += rt.CodeLines
		}
		rawTotalLOC = utils.FormatCodeLines(float64(all))
	}

	// The full scan is what the reset button returns to: every repository, folder and
	// language SonarQube counts by default.
	_, fullScanTotals, err := utils.CollectResultTotals(resultsBaseDir, nil, utils.DefaultLanguageExclusion())
	if err != nil {
		return pageData, fmt.Errorf("error reading per-repository result files: %v", err)
	}
	fullScan := 0
	for _, rt := range fullScanTotals {
		fullScan += rt.CodeLines
	}

	repositoryData, err := getRepositoryData()
	if err != nil {
		fmt.Println("❌ Error loading repository data:", err)
		repositoryData = []RepositoryData{}
	}

	// The table view keeps every repository in its ranked position, flagging the excluded
	// ones. Built before partitioning, which renumbers each group independently.
	tableRows := buildTableRows(repositoryData, deselectedSet)

	// Split off the repositories the user removed from the totals. With no
	// deselection this returns everything in Repositories and nothing in deselected.
	repositoryData, deselected := partitionDeselected(repositoryData, deselectedSet)

	// GlobalReport.json holds the figures as scanned and is never rewritten, so the
	// headline numbers are re-derived here for the deselected set.
	info = adjustGlobalInfo(info, languages, repositoryData, len(deselected), excluded)

	detectedPlatform, _, _ := detectPlatformAndReadAnalysis()

	// Repositories that could not be analyzed (clone timeout/failure or counting
	// error). Missing file (older result sets) => empty list, so the page still renders.
	skippedRepos := utils.LoadSkippedRepos("Results")

	// Per-run repository breakdown for the Scan Summary card. Missing file (older
	// result sets) => nil, so the card is omitted and the page still renders.
	scanSummary := buildScanSummaryView(utils.LoadScanSummary("Results"), len(skippedRepos), len(deselected))

	pageData = PageData{
		Languages:    languages,
		RawLanguages: rawLanguages,
		GlobalReport: info,
		Repositories: repositoryData,
		SkippedRepos: skippedRepos,
		ScanSummary:  scanSummary,
		Platform:     detectedPlatform,

		ReposWithOwnExclusions: len(counted.RepoExclusions()),
		SelectionActive:        len(deselected) > 0 || !excluded.IsDefault(),

		TableRows:           tableRows,
		Deselected:          deselected,
		DeselectedCount:     len(deselected),
		ScannedRepositories: len(repositoryData) + len(deselected),
		RawTotalLinesOfCode: rawTotalLOC,

		NotCounted: buildNotCountedView(utils.LoadNotCountedRepos(resultsBaseDir)),
		LeftOut:    buildLeftOutView(tableRows, languages, excluded, fullScan),
	}

	return pageData, nil
}

// buildTableRows returns every repository in its original ranked order, flagging the
// deselected ones and numbering only those still counted. Keeping a deselected row in
// place preserves the size ordering the user is reading the table for; the numbering
// skips it, which is what the "—" in its row column represents.
//
// A deselected row shows what it contributes - nothing: zero code lines and every
// language switched off. Only the row is changed; the repository keeps its figures
// elsewhere, so the deselection note and the reports can still say what was left out.
func buildTableRows(repositories []RepositoryData, deselected utils.DeselectionSet) []RepositoryData {
	rows := make([]RepositoryData, 0, len(repositories))
	counted := 0
	for _, repo := range repositories {
		if deselected.Contains(repo.Key) {
			repo.Deselected = true
			repo.Number = 0
			repo.CodeLines = 0
			repo.CodeLinesF = utils.FormatCodeLines(0)
			chips := make([]utils.LanguageShare, len(repo.LanguageChips))
			for i, chip := range repo.LanguageChips {
				chip.Excluded = true
				chips[i] = chip
			}
			repo.LanguageChips = chips
		} else {
			counted++
			repo.Number = counted
		}
		rows = append(rows, repo)
	}
	return rows
}

// partitionDeselected splits repositories into those still counted and those the
// user removed from the totals, renumbering each group from 1.
func partitionDeselected(repositories []RepositoryData, deselected utils.DeselectionSet) (kept, removed []RepositoryData) {
	for _, repo := range repositories {
		if deselected.Contains(repo.Key) {
			removed = append(removed, repo)
		} else {
			kept = append(kept, repo)
		}
	}
	for i := range kept {
		kept[i].Number = i + 1
	}
	for i := range removed {
		removed[i].Number = i + 1
	}
	return kept, removed
}

// adjustGlobalInfo mirrors utils.AdjustGlobalInfo for this page's own types: it
// re-derives the headline figures from the repositories that survived a deselection,
// counted under the language selection, and returns ginfo untouched when nothing is
// deselected and the scan counted under the same selection, so an unfiltered page shows
// exactly the numbers the scan produced. See utils.AdjustGlobalInfo for why a file that
// does not record its selection is recounted.
func adjustGlobalInfo(ginfo Globalinfo, languages []LanguageData, kept []RepositoryData, deselectedCount int, excluded utils.LanguageExclusion) Globalinfo {
	if deselectedCount == 0 && excluded.Matches(ginfo.ExcludedLanguages) {
		return ginfo
	}
	ginfo.ExcludedLanguages = excluded.Languages()

	total := 0
	for _, lang := range languages {
		total += lang.CountedLines
	}
	ginfo.TotalLinesOfCode = utils.FormatCodeLines(float64(total))

	maxLOC, largest := 0, ""
	for _, repo := range kept {
		if repo.CodeLines > maxLOC {
			maxLOC = repo.CodeLines
			largest = repo.Repository
		}
	}
	ginfo.LargestRepository = largest
	ginfo.LinesOfCodeLargestRepo = utils.FormatCodeLines(float64(maxLOC))

	ginfo.NumberRepos -= deselectedCount
	if ginfo.NumberRepos < 0 {
		ginfo.NumberRepos = 0
	}
	return ginfo
}

// buildScanSummaryView adapts a persisted utils.ScanSummary into the template view.
// Analysis-phase failures (skippedCount, from analysis_skipped.json) are subtracted
// from the analyzed count and folded together with the summary's discovery-phase
// Skipped total, so the displayed row reconciles:
// Scanned = Analyzed + Archived + Empty + Excluded + Skipped. Returns nil when no
// summary was persisted.
func buildScanSummaryView(summary *utils.ScanSummary, skippedCount, deselectedCount int) *ScanSummaryView {
	if summary == nil {
		return nil
	}
	analyzed := summary.Analyzed - skippedCount
	if analyzed < 0 {
		analyzed = 0
	}
	return &ScanSummaryView{
		Scanned:    summary.Scanned,
		Analyzed:   analyzed,
		Archived:   summary.Archived,
		Empty:      summary.Empty,
		Excluded:   summary.Excluded,
		Skipped:    summary.Skipped + skippedCount,
		Deselected: deselectedCount,
	}
}

// regenerateMu serializes every read, write and removal of the generated report files.
// Generating overwrites shared files, so two concurrent requests could interleave writes
// and leave the PDF, the CSV and the page describing different repository sets.
//
// It also owns the existence of the customized report directory: creating and deleting it
// must both hold this lock, or a reset can remove the directory while an in-flight
// rebuild is still writing it and the generator simply re-creates it afterwards.
//
// selectionMu separately serializes changes to the persisted selection. They are two
// locks because a download that has to generate a report should not block on someone
// changing the selection, nor the reverse.
//
// Lock order is selectionMu then regenerateMu — applyDeselection takes both. Nothing
// acquires them the other way round; keep it that way.
var (
	regenerateMu sync.Mutex
	selectionMu  sync.Mutex
)

// customizedReportsDir holds the reports that reflect the user's current selection.
// They live in their own directory rather than beside the originals with a suffix, so
// that browsing or zipping Results/ cannot mix the two sets up.
var customizedReportsDir = utils.CustomizedReportsDir(resultsBaseDir)

// reportVariant is one of the two report sets that can be served.
type reportVariant struct {
	// name identifies the variant in the state file.
	name string
	// customized reports whether the persisted selection applies. The full-scan variant
	// ignores it, which is what keeps the original always available.
	customized bool
	// dir is the base directory this variant's artifacts are written under.
	dir string
}

var (
	fullScanVariant   = reportVariant{name: "full-scan", customized: false, dir: resultsBaseDir}
	customizedVariant = reportVariant{name: "customized", customized: true, dir: customizedReportsDir}
)

// globalPDFPath and summary paths for a variant.
func (v reportVariant) globalPDFPath() string { return filepath.Join(v.dir, "GlobalReport.pdf") }
func (v reportVariant) languageTotalsPath() string {
	return filepath.Join(v.dir, "code_lines_by_language.json")
}
func (v reportVariant) summaryCSVPath() string {
	return filepath.Join(v.dir, "byfile-report", "csv-report", "repository_summary.csv")
}

// reportsState records which selection each variant's artifacts were built from, so a
// download can tell whether they are current without regenerating every time.
type reportsState struct {
	// Stamps maps a variant name to the stamp its artifacts were built from.
	Stamps map[string]string `json:"Stamps"`
}

func reportsStatePath() string {
	return filepath.Join(configResultsDir, "reports_state.json")
}

// reportStamp fingerprints everything that would change a variant's content: the
// selections it covers, and the identity of the scan itself. GlobalReport.json is
// rewritten by every analysis run, so its modification time changes when a new scan
// lands and invalidates artifacts built from the previous one.
//
// Only the customized variant reflects the selections. The full scan always covers every
// repository counted under the default languages, so neither selection is part of its
// stamp - changing one must not rebuild, let alone alter, the original report.
func reportStamp(v reportVariant, deselected []utils.DeselectedRepo, excluded utils.LanguageExclusion) string {
	keys := make([]string, 0, len(deselected))
	if v.customized {
		for _, repo := range deselected {
			keys = append(keys, repo.Key)
		}
		sort.Strings(keys)
	} else {
		excluded = utils.DefaultLanguageExclusion()
	}

	scanID := "unknown"
	if info, err := os.Stat(globalReportFile); err == nil {
		scanID = fmt.Sprintf("%d-%d", info.ModTime().UnixNano(), info.Size())
	}
	scanID += "\x00" + generatorID()

	sum := sha256.Sum256([]byte(v.name + "\x00" + scanID + "\x00" + strings.Join(keys, "\x00") +
		"\x00languages\x00" + excluded.Fingerprint()))
	return hex.EncodeToString(sum[:])
}

// generatorID identifies the program that builds the reports, so reports cached by an
// earlier version are rebuilt after an upgrade rather than served with its layout. The
// release alone is not enough - development builds all share one - so the binary's own
// modification time is part of it.
func generatorID() string {
	id := assets.Version
	if exe, err := os.Executable(); err == nil {
		if info, err := os.Stat(exe); err == nil {
			id += fmt.Sprintf("-%d", info.ModTime().UnixNano())
		}
	}
	return id
}

func loadReportsState() reportsState {
	state := reportsState{Stamps: map[string]string{}}
	data, err := os.ReadFile(reportsStatePath())
	if err != nil {
		return state
	}
	if err := json.Unmarshal(data, &state); err != nil || state.Stamps == nil {
		return reportsState{Stamps: map[string]string{}}
	}
	return state
}

func saveReportsState(state reportsState) error {
	if err := os.MkdirAll(configResultsDir, 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(state, "", "    ")
	if err != nil {
		return err
	}
	return os.WriteFile(reportsStatePath(), data, 0644)
}

// ensureReports generates a variant's artifacts if they are missing or were built from a
// different selection, and does nothing when they are already current.
//
// Callers must hold regenerateMu: the check and the generation have to be atomic, or two
// concurrent downloads both see "stale" and write over each other.
func ensureReports(v reportVariant) error {
	deselected := utils.LoadDeselectedRepos(resultsBaseDir)
	excluded := utils.LoadLanguageExclusion(resultsBaseDir)
	if v.customized && !selectionActive(deselected, excluded) {
		// Neither selection departs from the full scan, so the customized variant would
		// duplicate it. Callers should not offer it; treat a request for it as the full scan.
		v = fullScanVariant
	}

	// Remove a summary PDF an earlier version left here, even when the reports are current:
	// they are no longer rebuilt after an upgrade until a download asks for them, and the
	// ZIP would otherwise hand the stale file on.
	if err := utils.RemoveLegacySummaryPDF(v.dir); err != nil {
		fmt.Println("⚠️  could not remove the obsolete repository summary PDF:", err)
	}

	want := reportStamp(v, deselected, excluded)
	state := loadReportsState()

	// A stamp match is only trustworthy if the files are actually still there.
	if state.Stamps[v.name] == want && filesExist(
		v.globalPDFPath(), v.summaryCSVPath(),
	) {
		return nil
	}

	if err := generateReports(v, deselected, excluded); err != nil {
		return err
	}

	state.Stamps[v.name] = want
	if err := saveReportsState(state); err != nil {
		// The reports are on disk and correct; only the freshness record failed, which
		// costs a needless regeneration next time rather than a wrong report.
		fmt.Println("⚠️  could not record report freshness:", err)
	}
	return nil
}

func filesExist(paths ...string) bool {
	for _, path := range paths {
		if info, err := os.Stat(path); err != nil || info.Size() == 0 {
			return false
		}
	}
	return true
}

// generateReports writes one variant's artifacts. The full-scan variant passes an empty
// selection, which is what makes the original always reproducible: the per-repository
// result files are never modified, so it can be rebuilt at any time.
func generateReports(v reportVariant, deselected []utils.DeselectedRepo, excluded utils.LanguageExclusion) error {
	applied := deselected
	if !v.customized {
		// The original report: every repository, counted under the default languages.
		applied = nil
		excluded = utils.DefaultLanguageExclusion()
	} else {
		// Deselected repositories count nothing, so their own exclusions stay out of the
		// report - its footer note would otherwise count repositories its per-repository
		// section, which lists counted ones, does not show.
		excluded = excluded.WithoutRepos(utils.DeselectionKeys(applied))
	}

	if err := utils.CreateGlobalReportWith(resultsBaseDir, utils.GlobalReportOptions{
		Deselected:         applied,
		Excluded:           excluded,
		PDFPath:            v.globalPDFPath(),
		LanguageTotalsPath: v.languageTotalsPath(),
	}); err != nil {
		return fmt.Errorf("cannot generate global report: %w", err)
	}

	if err := utils.GenerateRepositorySummaryReportsWith(resultsBaseDir, utils.SummaryReportOptions{
		Deselected: utils.DeselectionKeys(applied),
		Excluded:   excluded,
		OutputDir:  v.dir,
	}); err != nil {
		return fmt.Errorf("cannot generate repository summary reports: %w", err)
	}
	return nil
}

// DeselectionRequest is the payload of POST /api/deselected: the keys of the
// repositories to leave out of every total. An empty list restores the full scan.
type DeselectionRequest struct {
	Keys []string `json:"Keys"`
}

// errAllDeselected rejects a request that would leave nothing counted. It is a distinct
// error so the handler can answer 422 rather than 500: the request is well-formed and the
// server is fine, the instruction just cannot be carried out. A 500 would tell a
// programmatic caller to retry something that will never succeed.
var errAllDeselected = errors.New("cannot deselect every repository — at least one must remain counted")

// DeselectionResponse reports the state after the change so the caller does not have
// to re-fetch it.
type DeselectionResponse struct {
	DeselectedCount     int    `json:"DeselectedCount"`
	CountedRepositories int    `json:"CountedRepositories"`
	TotalLinesOfCode    string `json:"TotalLinesOfCode"`
	RawTotalLinesOfCode string `json:"RawTotalLinesOfCode"`
	Ignored             int    `json:"Ignored"` // submitted keys that match no analyzed repository
}

// handleDeselected persists a new selection, regenerates every report from it, and
// republishes the page data.
//
// GET returns the repositories currently deselected. POST replaces the selection
// wholesale — the client always sends the complete list, so there is no partial
// state to reconcile and a reset is just an empty list.
func handleDeselected(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		w.Header().Set(contentTypeHeader, applicationJSONType)
		deselected := snapshot().Deselected
		if deselected == nil {
			deselected = []RepositoryData{}
		}
		json.NewEncoder(w).Encode(deselected)

	case http.MethodPost:
		var req DeselectionRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(w, msgInvalidRequestBody, http.StatusBadRequest)
			return
		}

		selectionMu.Lock()
		defer selectionMu.Unlock()

		resp, err := applyDeselection(req.Keys)
		if errors.Is(err, errAllDeselected) {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		// Reports are rebuilt in the background rather than before responding. A download
		// generates on demand anyway (see handleReport), so this exists only so that
		// anyone reading Results/ directly — a script, a CI job, someone opening the
		// folder — finds current files without having clicked a link first.
		//
		// Spawned here rather than inside applyDeselection so that the apply logic stays
		// synchronous and testable.
		go rebuildReportsInBackground()

		w.Header().Set(contentTypeHeader, applicationJSONType)
		json.NewEncoder(w).Encode(resp)

	default:
		http.Error(w, msgMethodNotAllowed, http.StatusMethodNotAllowed)
	}
}

// applyDeselection validates the requested keys, persists them, regenerates the
// reports and republishes the page data. Callers must hold regenerateMu.
func applyDeselection(keys []string) (*DeselectionResponse, error) {
	// Every repository known to this result set, keyed as the checkboxes key it.
	// Reloading rather than trusting the snapshot means a key that was deselected a
	// moment ago is still recognised.
	all, err := getRepositoryData()
	if err != nil {
		return nil, fmt.Errorf("cannot read repository data: %w", err)
	}
	byKey := make(map[string]RepositoryData, len(all))
	for _, repo := range all {
		byKey[repo.Key] = repo
	}

	// Keys arrive from the browser, so only those matching an analyzed repository are
	// persisted. Dropping unknown keys keeps a stale tab or a hand-edited request from
	// writing entries that silently match nothing.
	records := make([]utils.DeselectedRepo, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	ignored := 0
	for _, key := range keys {
		repo, ok := byKey[key]
		if !ok || seen[key] {
			if !ok {
				ignored++
			}
			continue
		}
		seen[key] = true
		records = append(records, utils.DeselectedRepo{
			Key:    repo.Key,
			Org:    repo.Org,
			Repo:   repo.Repository,
			Branch: repo.Branch,
		})
	}

	// Refuse to deselect everything: the aggregation would produce a zero-LOC report
	// that looks like a failed scan, and there is no way back from the page once the
	// table it is driven from is empty.
	if len(all) > 0 && len(records) == len(all) {
		return nil, errAllDeselected
	}

	// A repository selected again must count something. One deselected by switching off
	// its last language would otherwise come back at zero, so its own exclusions are
	// cleared and it counts in full.
	if err := clearExclusionsOfEmptyReselected(all, seen); err != nil {
		return nil, err
	}

	if err := utils.SaveDeselectedRepos(resultsBaseDir, records); err != nil {
		return nil, fmt.Errorf("cannot save selection: %w", err)
	}

	// With no selection left, the customized reports describe nothing. They are
	// filtered, understated reports under ordinary file names, and the ZIP archives the
	// whole tree — so leaving them behind means a reset user can still hand over an
	// understated report believing it is current. Delete them rather than rely on the
	// download links no longer being offered.
	//
	// Under regenerateMu, because a rebuild spawned by an earlier request may still be
	// writing that directory: removing it without the lock lets the generator re-create
	// it immediately afterwards, restoring the very files this is deleting.
	// A changed language selection still needs them, so only a return to the full scan
	// on both counts removes them.
	if !selectionActive(records, utils.LoadLanguageExclusion(resultsBaseDir)) {
		if err := clearCustomizedReportsLocked(); err != nil {
			return nil, err
		}
	}

	// The page is rebuilt from the result files in memory, so it is correct as soon as
	// the selection is saved — no PDF work is needed to answer this request.
	pd, err := loadApplicationData()
	if err != nil {
		return nil, fmt.Errorf("cannot reload results: %w", err)
	}
	publish(pd)

	return &DeselectionResponse{
		DeselectedCount:     pd.DeselectedCount,
		CountedRepositories: len(pd.Repositories),
		TotalLinesOfCode:    pd.GlobalReport.TotalLinesOfCode,
		RawTotalLinesOfCode: pd.RawTotalLinesOfCode,
		Ignored:             ignored,
	}, nil
}

// LanguageExclusionRequest is the payload of POST /api/excluded-languages: the languages
// to leave out of every total. An empty list counts every language.
type LanguageExclusionRequest struct {
	Languages []string `json:"Languages"`
}

// LanguageExclusionResponse describes the selection and the totals it produces, so the
// caller does not have to re-fetch them.
type LanguageExclusionResponse struct {
	ExcludedLanguages []string `json:"ExcludedLanguages"`
	DefaultLanguages  []string `json:"DefaultLanguages"`
	// AvailableLanguages is every language the scan found, the excluded ones included.
	AvailableLanguages  []string `json:"AvailableLanguages"`
	TotalLinesOfCode    string   `json:"TotalLinesOfCode"`
	RawTotalLinesOfCode string   `json:"RawTotalLinesOfCode"`
	Ignored             int      `json:"Ignored"` // submitted names that match no scanned language
}

// errAllLanguagesExcluded rejects a selection that would leave nothing counted, answered
// with 422 for the same reason as errAllDeselected.
var errAllLanguagesExcluded = errors.New("cannot exclude every language — at least one must remain counted")

// handleExcludedLanguages reads or replaces the language selection.
//
// GET returns the current selection. POST replaces it wholesale, like /api/deselected:
// the client always sends the complete list, so a reset is just the default list.
func handleExcludedLanguages(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		resp, err := languageExclusionState(utils.LoadLanguageExclusion(resultsBaseDir), 0)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set(contentTypeHeader, applicationJSONType)
		json.NewEncoder(w).Encode(resp)

	case http.MethodPost:
		var req LanguageExclusionRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(w, msgInvalidRequestBody, http.StatusBadRequest)
			return
		}

		selectionMu.Lock()
		defer selectionMu.Unlock()

		resp, err := applyLanguageExclusion(req.Languages)
		if errors.Is(err, errAllLanguagesExcluded) {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		// As for a deselection: downloads regenerate on demand, this only keeps the files
		// on disk current for anyone reading Results/ directly.
		go rebuildReportsInBackground()

		w.Header().Set(contentTypeHeader, applicationJSONType)
		json.NewEncoder(w).Encode(resp)

	default:
		http.Error(w, msgMethodNotAllowed, http.StatusMethodNotAllowed)
	}
}

// scannedLanguages returns every language found across the whole scan, deselected
// repositories included - a language only present in a deselected repository can still
// be switched, and switching it back on must not be refused as unknown.
func scannedLanguages() ([]string, error) {
	totals, _, err := utils.CollectResultTotals(resultsBaseDir, nil, utils.DefaultLanguageExclusion())
	if err != nil {
		return nil, err
	}
	langs := make([]string, 0, len(totals))
	for lang := range totals {
		langs = append(langs, lang)
	}
	sort.Strings(langs)
	return langs, nil
}

// applyLanguageExclusion validates the requested languages, persists them and
// republishes the page data. Callers must hold selectionMu.
func applyLanguageExclusion(requested []string) (*LanguageExclusionResponse, error) {
	available, err := scannedLanguages()
	if err != nil {
		return nil, fmt.Errorf("cannot read language data: %w", err)
	}
	known := make(map[string]bool, len(available))
	for _, lang := range available {
		known[lang] = true
	}

	// Names arrive from the browser, so only languages the scan found are persisted - a
	// stale tab or a hand-edited request cannot write entries that silently match nothing.
	kept := make([]string, 0, len(requested))
	ignored := 0
	for _, lang := range requested {
		name := strings.TrimSpace(lang)
		if !known[name] {
			if !utils.DefaultLanguageExclusion().Excludes(name) {
				ignored++
			}
			continue
		}
		kept = append(kept, name)
	}
	// A default language this scan did not find has no switch to flip and no lines to
	// count, so it stays excluded. Dropping it instead would leave a scan without JSON
	// unable to return to the defaults: a reset would save {YAML}, which is not them.
	for _, lang := range utils.DefaultLanguageExclusion().Languages() {
		if !known[lang] {
			kept = append(kept, lang)
		}
	}
	// Only the global set changes here; each repository keeps its own languages and folders.
	current := utils.LoadLanguageExclusion(resultsBaseDir)
	excluded := utils.NewLanguageExclusion(kept).
		WithRepoExclusions(current.RepoExclusions()).
		WithFolderCuts(current.FolderCuts())

	counted := 0
	for _, lang := range available {
		if !excluded.Excludes(lang) {
			counted++
		}
	}
	if len(available) > 0 && counted == 0 {
		return nil, errAllLanguagesExcluded
	}

	if err := utils.SaveLanguageExclusion(resultsBaseDir, excluded); err != nil {
		return nil, fmt.Errorf("cannot save language selection: %w", err)
	}

	// Back on the defaults with nothing deselected, the customized reports describe a
	// selection that no longer exists - removed for the reason applyDeselection gives.
	if !selectionActive(utils.LoadDeselectedRepos(resultsBaseDir), excluded) {
		if err := clearCustomizedReportsLocked(); err != nil {
			return nil, err
		}
	}

	pd, err := loadApplicationData()
	if err != nil {
		return nil, fmt.Errorf("cannot reload results: %w", err)
	}
	publish(pd)

	resp, err := languageExclusionState(excluded, ignored)
	if err != nil {
		return nil, err
	}
	resp.TotalLinesOfCode = pd.GlobalReport.TotalLinesOfCode
	resp.RawTotalLinesOfCode = pd.RawTotalLinesOfCode
	return resp, nil
}

// languageExclusionState describes a selection against the scanned languages, with the
// totals taken from the page currently published.
func languageExclusionState(excluded utils.LanguageExclusion, ignored int) (*LanguageExclusionResponse, error) {
	available, err := scannedLanguages()
	if err != nil {
		return nil, fmt.Errorf("cannot read language data: %w", err)
	}
	pd := snapshot()
	return &LanguageExclusionResponse{
		ExcludedLanguages:   excluded.Languages(),
		DefaultLanguages:    utils.DefaultLanguageExclusion().Languages(),
		AvailableLanguages:  available,
		TotalLinesOfCode:    pd.GlobalReport.TotalLinesOfCode,
		RawTotalLinesOfCode: pd.RawTotalLinesOfCode,
		Ignored:             ignored,
	}, nil
}

// RepoLanguageRequest is the payload of POST /api/repo-languages. It changes one thing:
// one language of one repository (Key, Language, Counted), every language of one
// repository back to counted (Key, Reset), or every repository's own exclusions (ResetAll).
//
// One language at a time rather than a repository's whole list, because the page never
// shows a whole list: a row offers switches for its top languages only. A list built from
// what the row shows would drop the exclusions it does not show.
type RepoLanguageRequest struct {
	Key      string `json:"Key"`
	Language string `json:"Language"`
	Counted  *bool  `json:"Counted"`
	Reset    bool   `json:"Reset"`
	ResetAll bool   `json:"ResetAll"`
	// Deselect confirms that excluding the repository's last counted language should
	// deselect the repository instead. Without it that change is answered 409, so the
	// page can ask first - a script cannot deselect a repository by accident.
	Deselect bool `json:"Deselect"`
}

// RepoLanguageResponse reports the repository's state after the change.
type RepoLanguageResponse struct {
	Key string `json:"Key,omitempty"`
	// ExcludedLanguages is the repository's own exclusions, beyond the global set.
	ExcludedLanguages      []string `json:"ExcludedLanguages"`
	CodeLines              int      `json:"CodeLines"`
	TotalLinesOfCode       string   `json:"TotalLinesOfCode"`
	ReposWithOwnExclusions int      `json:"ReposWithOwnExclusions"`
	// Deselected is set when excluding the repository's last counted language deselected
	// it; Reselected when switching a language on in a deselected repository selected it
	// again.
	Deselected bool `json:"Deselected,omitempty"`
	Reselected bool `json:"Reselected,omitempty"`
}

// NothingLeftConflict is the 409 body for a change that would leave a repository counting
// nothing: excluding its last counted language, or its last counted folder. The page offers to deselect the repository and, if the user agrees,
// repeats the request with Deselect set.
type NothingLeftConflict struct {
	Error      string `json:"Error"`
	Key        string `json:"Key"`
	Repository string `json:"Repository"`
	Language   string `json:"Language,omitempty"`
	Folder     string `json:"Folder,omitempty"`
}

// errNothingLeft asks for confirmation before deselecting a repository.
type errNothingLeft struct{ conflict NothingLeftConflict }

func (e errNothingLeft) Error() string { return e.conflict.Error }

// errRepoLanguageRequest is a request that is well-formed but cannot be carried out,
// answered with 422 rather than 500 for the reason errAllDeselected gives.
type errRepoLanguageRequest struct{ msg string }

func (e errRepoLanguageRequest) Error() string { return e.msg }

// errRepoLanguageNotFound names a repository or language the scan does not have.
type errRepoLanguageNotFound struct{ msg string }

func (e errRepoLanguageNotFound) Error() string { return e.msg }

// handleRepoLanguages applies one change to a repository's own language exclusions.
func handleRepoLanguages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, msgMethodNotAllowed, http.StatusMethodNotAllowed)
		return
	}
	var req RepoLanguageRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, msgInvalidRequestBody, http.StatusBadRequest)
		return
	}
	if !req.ResetAll && (req.Key == "" || (!req.Reset && (strings.TrimSpace(req.Language) == "" || req.Counted == nil))) {
		http.Error(w, "a change needs Key with Language and Counted, Key with Reset, or ResetAll", http.StatusBadRequest)
		return
	}

	selectionMu.Lock()
	defer selectionMu.Unlock()

	resp, err := applyRepoLanguageChange(req)
	if err != nil {
		writeRepoChangeError(w, err)
		return
	}

	go rebuildReportsInBackground()

	w.Header().Set(contentTypeHeader, applicationJSONType)
	json.NewEncoder(w).Encode(resp)
}

// writeRepoChangeError answers a refused change to one repository's languages or folders.
func writeRepoChangeError(w http.ResponseWriter, err error) {
	var unprocessable errRepoLanguageRequest
	var notFound errRepoLanguageNotFound
	var nothingLeft errNothingLeft
	switch {
	case errors.As(err, &nothingLeft):
		w.Header().Set(contentTypeHeader, applicationJSONType)
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(nothingLeft.conflict)
	case errors.Is(err, errAllDeselected):
		http.Error(w, "this is the last counted repository and cannot be deselected — switch another repository back on first", http.StatusUnprocessableEntity)
	case errors.As(err, &unprocessable):
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
	case errors.As(err, &notFound), errors.Is(err, utils.ErrUnknownFolder):
		http.Error(w, err.Error(), http.StatusNotFound)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// RepoFolderRequest is the payload of POST /api/repo-folders: count or leave out one
// folder of one repository, or count all of its folders again (Reset).
type RepoFolderRequest struct {
	Key     string `json:"Key"`
	Folder  string `json:"Folder"`
	Counted *bool  `json:"Counted"`
	Reset   bool   `json:"Reset"`
	// Deselect confirms that leaving out the last folder that counts should deselect the
	// repository instead - see RepoLanguageRequest.
	Deselect bool `json:"Deselect"`
}

// RepoFolderResponse reports the repository's state after the change.
type RepoFolderResponse struct {
	Key              string   `json:"Key"`
	Folders          []string `json:"Folders"`
	CodeLines        int      `json:"CodeLines"`
	TotalLinesOfCode string   `json:"TotalLinesOfCode"`
	Deselected       bool     `json:"Deselected,omitempty"`
}

// handleRepoFolders applies one change to the folders a repository leaves out.
func handleRepoFolders(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, msgMethodNotAllowed, http.StatusMethodNotAllowed)
		return
	}
	var req RepoFolderRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, msgInvalidRequestBody, http.StatusBadRequest)
		return
	}
	if req.Key == "" || (!req.Reset && (strings.Trim(req.Folder, "/ ") == "" || req.Counted == nil)) {
		http.Error(w, "a change needs Key with Folder and Counted, or Key with Reset", http.StatusBadRequest)
		return
	}

	selectionMu.Lock()
	defer selectionMu.Unlock()

	resp, err := applyRepoFolderChange(req)
	if err != nil {
		writeRepoChangeError(w, err)
		return
	}
	go rebuildReportsInBackground()

	w.Header().Set(contentTypeHeader, applicationJSONType)
	json.NewEncoder(w).Encode(resp)
}

// applyRepoFolderChange validates and persists one change, then republishes the page
// data. Callers must hold selectionMu.
func applyRepoFolderChange(req RepoFolderRequest) (*RepoFolderResponse, error) {
	spec, branch, err := utils.FindRepository(resultsBaseDir, req.Key)
	if err != nil {
		return nil, errRepoLanguageNotFound{err.Error()}
	}
	if utils.LoadDeselectionSet(resultsBaseDir).Contains(req.Key) {
		return nil, errRepoLanguageRequest{fmt.Sprintf(
			"%s is left out of every total — count the repository again first", branch.RepoSlug)}
	}

	current := utils.LoadLanguageExclusion(resultsBaseDir)
	cuts := current.FolderCuts()
	cut := utils.FolderCut{}
	if !req.Reset {
		files, err := utils.ReadRepoFiles(spec.ByFilePath(resultsBaseDir, branch))
		if err != nil {
			return nil, fmt.Errorf("cannot read the repository's files: %w", err)
		}
		folders, err := changeFolders(cuts[req.Key], req)
		if err != nil {
			return nil, err
		}
		if cut, err = utils.NewFolderCut(files, folders); err != nil {
			return nil, err
		}

		// Leaving out everything that counts is what deselecting is for, as with a
		// repository's last language.
		scoped := current.ForRepo(req.Key)
		counted := 0
		for _, file := range files {
			if !scoped.Excludes(file.Language) {
				counted += file.CodeLines
			}
		}
		if !*req.Counted && counted > 0 && cut.CountedCodeLines(scoped) == counted {
			if !req.Deselect {
				return nil, errNothingLeft{NothingLeftConflict{
					Error: fmt.Sprintf("nothing else counts in %s — deselect the repository instead", branch.RepoSlug),
					Key:   req.Key, Repository: branch.RepoSlug, Folder: req.Folder,
				}}
			}
			// The folder is not saved: the repository's checkbox brings it back as it was.
			if _, err := applyDeselection(deselectionKeysWith(req.Key, true)); err != nil {
				return nil, err
			}
			return repoFolderState(req.Key, cuts[req.Key].Folders), nil
		}
	}

	cuts[req.Key] = cut
	updated := current.WithFolderCuts(cuts)
	if err := utils.SaveFolderCuts(resultsBaseDir, updated); err != nil {
		return nil, fmt.Errorf("cannot save folder selection: %w", err)
	}
	if !selectionActive(utils.LoadDeselectedRepos(resultsBaseDir), updated) {
		if err := clearCustomizedReportsLocked(); err != nil {
			return nil, err
		}
	}
	pd, err := loadApplicationData()
	if err != nil {
		return nil, fmt.Errorf("cannot reload results: %w", err)
	}
	publish(pd)
	return repoFolderState(req.Key, cut.Folders), nil
}

// changeFolders returns the folders a repository leaves out after one change.
func changeFolders(cut utils.FolderCut, req RepoFolderRequest) ([]string, error) {
	folder := strings.Trim(req.Folder, "/")
	if !*req.Counted {
		return append(append([]string(nil), cut.Folders...), folder), nil
	}
	kept := make([]string, 0, len(cut.Folders))
	for _, f := range cut.Folders {
		if f != folder {
			kept = append(kept, f)
		}
	}
	if (utils.FolderCut{Folders: kept}).Holds(folder) {
		return nil, errRepoLanguageRequest{fmt.Sprintf(
			"%s is inside a folder that is left out — count that folder again first", folder)}
	}
	return kept, nil
}

// repoFolderState describes a repository from the page just published.
func repoFolderState(key string, folders []string) *RepoFolderResponse {
	if folders == nil {
		folders = []string{}
	}
	pd := snapshot()
	resp := &RepoFolderResponse{Key: key, Folders: folders, TotalLinesOfCode: pd.GlobalReport.TotalLinesOfCode}
	for _, row := range pd.TableRows {
		if row.Key == key {
			resp.CodeLines = row.CodeLines
			resp.Deselected = row.Deselected
		}
	}
	return resp
}

// applyRepoLanguageChange validates and persists one change, then republishes the page
// data. Callers must hold selectionMu.
func applyRepoLanguageChange(req RepoLanguageRequest) (*RepoLanguageResponse, error) {
	current := utils.LoadLanguageExclusion(resultsBaseDir)
	byRepo := current.RepoExclusions()

	// A change can also move the repository in or out of the deselection: switching off
	// its last counted language deselects it (once confirmed), and switching a language on
	// in a deselected repository selects it again.
	var deselectAfter, reselectAfter bool

	switch {
	case req.ResetAll:
		byRepo = nil

	default:
		// Every analyzed repository, deselected ones included: a deselected repository's
		// detail page still offers its switches.
		all, err := getRepositoryData()
		if err != nil {
			return nil, fmt.Errorf("cannot read repository data: %w", err)
		}
		var repo *RepositoryData
		for i := range all {
			if all[i].Key == req.Key {
				repo = &all[i]
				break
			}
		}
		if repo == nil {
			return nil, errRepoLanguageNotFound{fmt.Sprintf("no analyzed repository has the key %q", req.Key)}
		}

		if req.Reset {
			delete(byRepo, req.Key)
			break
		}

		lang := strings.TrimSpace(req.Language)
		has := false
		for _, l := range repo.Languages {
			if l == lang {
				has = true
				break
			}
		}
		if !has {
			return nil, errRepoLanguageNotFound{fmt.Sprintf("%s has no %s code", repo.Repository, lang)}
		}
		if current.ExcludesEverywhere(lang) {
			return nil, errRepoLanguageRequest{fmt.Sprintf(
				"%s is excluded for all repositories — switch it on in the Languages card first", lang)}
		}

		own := make(map[string]bool)
		for _, l := range byRepo[req.Key] {
			own[l] = true
		}
		isDeselected := utils.LoadDeselectionSet(resultsBaseDir).Contains(req.Key)
		switch {
		case *req.Counted && isDeselected && !repo.CountsCode(lang):
			return nil, errRepoLanguageRequest{fmt.Sprintf(
				"%s has no code lines in %s, so counting it alone would count nothing — switch on another language",
				lang, repo.Repository)}
		case *req.Counted && isDeselected:
			// A deselected repository shows every language off, so switching one on
			// brings it back counting that language alone.
			own = make(map[string]bool)
			for _, l := range repo.Languages {
				if l != lang && !current.ExcludesEverywhere(l) {
					own[l] = true
				}
			}
			reselectAfter = true
		case *req.Counted:
			delete(own, lang)
		default:
			own[lang] = true
		}

		// Excluding every language a repository counts leaves it at zero, which is what
		// deselecting it is for - and a deselection says so in every report. So once the
		// user confirms, the repository is deselected instead, and nothing else changes:
		// its row already shows every language off, and its checkbox brings it back as it
		// was, last language included. A repository already deselected is out of the
		// totals, so there is nothing to ask.
		// Only languages with code lines count: one holding none would pass as "still
		// counted" while the repository counts nothing.
		counted := 0
		for _, l := range repo.Languages {
			if repo.CountsCode(l) && !current.ExcludesEverywhere(l) && !own[l] {
				counted++
			}
		}
		if counted == 0 && !isDeselected {
			if !req.Deselect {
				return nil, errNothingLeft{NothingLeftConflict{
					Error: fmt.Sprintf("%s is the last counted language of %s — deselect the repository instead",
						lang, repo.Repository),
					Key: req.Key, Repository: repo.Repository, Language: lang,
				}}
			}
			deselectAfter = true
		}

		langs := make([]string, 0, len(own))
		for l := range own {
			langs = append(langs, l)
		}
		if byRepo == nil {
			byRepo = map[string][]string{}
		}
		byRepo[req.Key] = langs
	}

	if deselectAfter {
		// The language exclusion is not saved - see above.
		if _, err := applyDeselection(deselectionKeysWith(req.Key, true)); err != nil {
			return nil, err
		}
		pd := snapshot()
		own := byRepoBefore(current, req.Key)
		return &RepoLanguageResponse{
			Key:                    req.Key,
			ExcludedLanguages:      own,
			TotalLinesOfCode:       pd.GlobalReport.TotalLinesOfCode,
			ReposWithOwnExclusions: pd.ReposWithOwnExclusions,
			Deselected:             true,
		}, nil
	}

	updated := current.WithRepoExclusions(byRepo)
	if err := utils.SaveRepoLanguageExclusions(resultsBaseDir, updated); err != nil {
		return nil, fmt.Errorf("cannot save repository language selection: %w", err)
	}

	// Select again only after saving, so the repository comes back with the language just
	// switched on rather than counting nothing.
	if reselectAfter {
		if _, err := applyDeselection(deselectionKeysWith(req.Key, false)); err != nil {
			return nil, err
		}
	}
	if !selectionActive(utils.LoadDeselectedRepos(resultsBaseDir), updated) {
		if err := clearCustomizedReportsLocked(); err != nil {
			return nil, err
		}
	}

	pd, err := loadApplicationData()
	if err != nil {
		return nil, fmt.Errorf("cannot reload results: %w", err)
	}
	publish(pd)

	resp := &RepoLanguageResponse{
		Key:                    req.Key,
		ExcludedLanguages:      updated.RepoExclusions()[req.Key],
		TotalLinesOfCode:       pd.GlobalReport.TotalLinesOfCode,
		ReposWithOwnExclusions: pd.ReposWithOwnExclusions,
		Reselected:             reselectAfter,
	}
	if resp.ExcludedLanguages == nil {
		resp.ExcludedLanguages = []string{}
	}
	for _, row := range pd.TableRows {
		if row.Key == req.Key {
			resp.CodeLines = row.CodeLines
		}
	}
	return resp, nil
}

// clearExclusionsOfEmptyReselected clears the own exclusions - languages and folders - of
// every repository that is deselected now, is not in stillDeselected, and would count nothing once selected again.
func clearExclusionsOfEmptyReselected(all []RepositoryData, stillDeselected map[string]bool) error {
	previously := utils.LoadDeselectionSet(resultsBaseDir)
	excluded := utils.LoadLanguageExclusion(resultsBaseDir)
	byRepo := excluded.RepoExclusions()
	folders := excluded.FolderCuts()
	changed := false
	for _, repo := range all {
		if !previously.Contains(repo.Key) || stillDeselected[repo.Key] ||
			(len(byRepo[repo.Key]) == 0 && len(folders[repo.Key].Folders) == 0) {
			continue
		}
		scoped := excluded.ForRepo(repo.Key)
		countsSomething := false
		for _, lang := range repo.Languages {
			if repo.CountsCode(lang) && !scoped.Excludes(lang) {
				countsSomething = true
				break
			}
		}
		if !countsSomething {
			delete(byRepo, repo.Key)
			delete(folders, repo.Key)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	updated := excluded.WithRepoExclusions(byRepo).WithFolderCuts(folders)
	if err := utils.SaveRepoLanguageExclusions(resultsBaseDir, updated); err != nil {
		return fmt.Errorf("cannot save repository language selection: %w", err)
	}
	if err := utils.SaveFolderCuts(resultsBaseDir, updated); err != nil {
		return fmt.Errorf("cannot save folder selection: %w", err)
	}
	return nil
}

// byRepoBefore returns a repository's own exclusions as they were saved, never nil.
func byRepoBefore(e utils.LanguageExclusion, key string) []string {
	if own := e.RepoExclusions()[key]; own != nil {
		return own
	}
	return []string{}
}

// deselectionKeysWith returns the persisted deselection with one repository added to it
// or removed from it.
func deselectionKeysWith(key string, deselected bool) []string {
	var keys []string
	if deselected {
		keys = append(keys, key)
	}
	for _, repo := range utils.LoadDeselectedRepos(resultsBaseDir) {
		if repo.Key != key {
			keys = append(keys, repo.Key)
		}
	}
	return keys
}

// handleResetSelection returns every selection on the page to the full scan in one step:
// every repository selected, no repository excluding languages of its own, and the
// global set back to the defaults - what the full-scan reports describe. Doing it in one
// request means a failure part-way cannot leave the page half reset.
func handleResetSelection(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, msgMethodNotAllowed, http.StatusMethodNotAllowed)
		return
	}

	selectionMu.Lock()
	defer selectionMu.Unlock()

	if err := resetSelection(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	go rebuildReportsInBackground()

	pd := snapshot()
	w.Header().Set(contentTypeHeader, applicationJSONType)
	json.NewEncoder(w).Encode(map[string]string{"TotalLinesOfCode": pd.GlobalReport.TotalLinesOfCode})
}

// resetSelection clears every persisted selection and republishes the page data. Callers
// must hold selectionMu.
func resetSelection() error {
	if err := utils.SaveDeselectedRepos(resultsBaseDir, nil); err != nil {
		return fmt.Errorf("cannot clear repository selection: %w", err)
	}
	if err := utils.ClearLanguageExclusion(resultsBaseDir); err != nil {
		return fmt.Errorf("cannot clear language selection: %w", err)
	}
	if err := clearCustomizedReportsLocked(); err != nil {
		return err
	}
	pd, err := loadApplicationData()
	if err != nil {
		return fmt.Errorf("cannot reload results: %w", err)
	}
	publish(pd)
	return nil
}

// selectionActive reports whether the page's totals depart from the full scan: some
// repositories are deselected, or the language selection is not the default one. Either
// is enough to give the customized report variant something to describe.
func selectionActive(deselected []utils.DeselectedRepo, excluded utils.LanguageExclusion) bool {
	return len(deselected) > 0 || !excluded.IsDefault()
}

// persistedSelectionActive is selectionActive for the selections saved on disk.
func persistedSelectionActive() bool {
	return selectionActive(utils.LoadDeselectedRepos(resultsBaseDir), utils.LoadLanguageExclusion(resultsBaseDir))
}

// clearCustomizedReportsLocked removes the customized reports under regenerateMu, because
// a rebuild spawned by an earlier request may still be writing that directory: removing it
// without the lock lets the generator re-create it immediately afterwards, restoring the
// very files this is deleting.
func clearCustomizedReportsLocked() error {
	regenerateMu.Lock()
	err := utils.ClearCustomizedReports(resultsBaseDir)
	regenerateMu.Unlock()
	if err != nil {
		return fmt.Errorf("cannot remove stale customized reports: %w", err)
	}
	return nil
}

// requestedReport maps a URL name to the artifact it serves and the download file name
// offered for it.
type requestedReport struct {
	variant  reportVariant
	path     func(reportVariant) string
	filename string
}

// reportRoutes is the set of downloadable reports. The full-scan entries keep their
// original URLs so existing links and bookmarks still work, and they always describe
// the whole scan regardless of any selection.
//
// Download file names are explicit and self-describing because these files get detached
// from the dashboard and emailed: two PDFs called GlobalReport.pdf that disagree about
// the total would be genuinely dangerous.
var reportRoutes = map[string]requestedReport{
	"global-report.pdf": {fullScanVariant, reportVariant.globalPDFPath, "GlobalReport_full-scan.pdf"},
	"repository-summary.csv": {fullScanVariant, reportVariant.summaryCSVPath,
		"RepositorySummary_full-scan.csv"},

	"global-report-customized.pdf": {customizedVariant, reportVariant.globalPDFPath,
		"GlobalReport_selection.pdf"},
	"repository-summary-customized.csv": {customizedVariant, reportVariant.summaryCSVPath,
		"RepositorySummary_selection.csv"},
}

// handleReport serves a report, generating it first if it is missing or was built from a
// different selection. Generating on access rather than when the selection changes means
// the user never waits for PDF work they might not need, and a report is never served
// stale.
func handleReport(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/reports/")
	route, ok := reportRoutes[name]
	if !ok {
		http.NotFound(w, r)
		return
	}

	variant := route.variant
	filename := route.filename
	if variant.customized && !persistedSelectionActive() {
		// No selection applies, so there is no distinct customized report to serve.
		// Fall back to the full scan rather than 404 on a link left over from a
		// selection that has since been reset.
		variant = fullScanVariant
		filename = reportRoutes[strings.Replace(name, "-customized", "", 1)].filename
	}

	regenerateMu.Lock()
	err := ensureReports(variant)
	regenerateMu.Unlock()
	if err != nil {
		http.Error(w, fmt.Sprintf("Could not generate the report: %v", err), http.StatusInternalServerError)
		return
	}

	filePath := route.path(variant)
	if _, statErr := os.Stat(filePath); statErr != nil {
		http.Error(w, "Report not available", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	http.ServeFile(w, r, filePath)
}

// rebuildReportsInBackground brings every offered report up to date without blocking a
// request. Failures are logged, not surfaced: the next download regenerates on demand and
// reports the error to whoever is actually waiting for the file.
func rebuildReportsInBackground() {
	regenerateMu.Lock()
	defer regenerateMu.Unlock()
	if err := syncReportVariantsLocked(); err != nil {
		fmt.Println("⚠️  background report generation failed:", err)
	}
}

// syncReportVariantsLocked makes the report files on disk match the current selection:
// the variants that should exist are generated, and the customized directory is removed
// when no selection applies to it.
//
// The removal is repeated here rather than trusted to have happened at reset time so the
// state converges from any starting point — a crash between saving an empty selection and
// deleting the directory would otherwise leave understated reports in the tree for good.
//
// Callers must hold regenerateMu.
func syncReportVariantsLocked() error {
	variants := variantsToBuild()

	customizedApplies := false
	for _, v := range variants {
		if v.customized {
			customizedApplies = true
		}
	}
	if !customizedApplies {
		if err := utils.ClearCustomizedReports(resultsBaseDir); err != nil {
			return fmt.Errorf("cannot remove stale customized reports: %w", err)
		}
	}

	for _, v := range variants {
		if err := ensureReports(v); err != nil {
			return err
		}
	}
	return nil
}

// variantsToBuild returns the report variants worth having on disk right now: the full
// scan always, plus the customized set only when a selection actually exists.
func variantsToBuild() []reportVariant {
	if !persistedSelectionActive() {
		return []reportVariant{fullScanVariant}
	}
	return []reportVariant{fullScanVariant, customizedVariant}
}

// setupHTTPHandlers configures all HTTP route handlers. pageData seeds the view;
// handlers then read it through snapshot() so a deselection rebuild is picked up.
func setupHTTPHandlers(pageData PageData) {
	publish(pageData)

	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		err := pageTemplates.ExecuteTemplate(w, "results.html", snapshot())
		if err != nil {
			http.Error(w, "❌ Error executing HTML template", http.StatusInternalServerError)
			return
		}
	})

	http.HandleFunc("/api/deselected", handleDeselected)
	http.HandleFunc("/api/excluded-languages", handleExcludedLanguages)
	http.HandleFunc("/api/repo-languages", handleRepoLanguages)
	http.HandleFunc("/api/repo-folders", handleRepoFolders)
	http.HandleFunc("/api/reset-selection", handleResetSelection)

	http.HandleFunc("/download", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			zipResults(w, r)
			return
		}
		http.Error(w, "❌ Method not allowed", http.StatusMethodNotAllowed)
	})

	http.HandleFunc("/reports/", handleReport)

	// API Endpoint for Language Data
	http.HandleFunc("/api/languages", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(contentTypeHeader, applicationJSONType)
		json.NewEncoder(w).Encode(snapshot().RawLanguages)
	})

	// API Endpoint for Global Info
	http.HandleFunc("/api/global-info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(contentTypeHeader, applicationJSONType)
		json.NewEncoder(w).Encode(snapshot().GlobalReport)
	})

	// API Endpoint for Repository Data. Returns the repositories counted in the
	// totals; deselected ones are served by /api/deselected.
	http.HandleFunc("/api/repositories", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(contentTypeHeader, applicationJSONType)
		json.NewEncoder(w).Encode(snapshot().Repositories)
	})

	// API Endpoint for repositories that could not be analyzed (clone timeout/failure,
	// analysis error). Always returns a JSON array (empty when nothing was skipped).
	http.HandleFunc("/api/skipped-repositories", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(contentTypeHeader, applicationJSONType)
		skipped := snapshot().SkippedRepos
		if skipped == nil {
			skipped = []utils.SkippedRepo{}
		}
		json.NewEncoder(w).Encode(skipped)
	})

	// API Endpoint for the per-run repository breakdown (scanned/analyzed/archived/
	// empty/excluded/skipped). Returns null when no summary was persisted.
	http.HandleFunc("/api/scan-summary", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(contentTypeHeader, applicationJSONType)
		json.NewEncoder(w).Encode(snapshot().ScanSummary)
	})

	// Repository Detail Page Handler
	http.HandleFunc("/repository/", func(w http.ResponseWriter, r *http.Request) {
		// Parse URL path to extract repository name and branch.
		// Branch names may contain "/" (e.g. feature/my-branch), so split on
		// the first "/" only: everything after is the branch name.
		rest := strings.TrimPrefix(r.URL.Path, "/repository/")
		slashIdx := strings.Index(rest, "/")
		if slashIdx < 0 {
			http.Error(w, "Invalid repository URL", http.StatusBadRequest)
			return
		}

		repoName := rest[:slashIdx]
		branchName := rest[slashIdx+1:]
		if repoName == "" || branchName == "" {
			http.Error(w, "Invalid repository URL", http.StatusBadRequest)
			return
		}

		// Get repository detail data
		repoData, err := getRepositoryDetailData(repoName, branchName)
		if err != nil {
			http.Error(w, fmt.Sprintf("Error loading repository data: %v", err), http.StatusInternalServerError)
			return
		}

		// Execute repository detail template
		err = pageTemplates.ExecuteTemplate(w, "repository.html", repoData)
		if err != nil {
			http.Error(w, "Error executing repository template", http.StatusInternalServerError)
			return
		}
	})
}

// handleServerStartup manages port checking and server startup
func handleServerStartup() {
	port := getPort()
	fmt.Println("✅ Launching web visualization...")
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic("embedded dist/ not found: " + err.Error())
	}
	http.Handle("/dist/", http.StripPrefix("/dist/", http.FileServer(http.FS(sub))))

	if isPortOpen(port) {
		handlePortConflict(port)
	} else {
		startServer(port)
	}
}

// isStdinTTY returns true if stdin is a terminal (interactive).
func isStdinTTY() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// handlePortConflict handles the case when the chosen port is in use
func handlePortConflict(port int) {
	fmt.Printf("❗️ Port %d is already in use.\n", port)
	if !isStdinTTY() {
		fmt.Println("❌ Not running in a terminal. Set PORT environment variable or free the port and try again.")
		os.Exit(1)
	}
	reader := bufio.NewReader(os.Stdin)

	fmt.Print("✅ Please enter the port you wish to use : ")
	portStr, _ := reader.ReadString('\n')
	portStr = strings.TrimSpace(portStr)
	newPort, err := strconv.Atoi(portStr)
	if err != nil {
		fmt.Println("❌ Invalid port...")
		os.Exit(1)
	}
	if isPortOpen(newPort) {
		fmt.Printf("❌ Port %d is already in use...\n", newPort)
		os.Exit(1)
	} else {
		startServer(newPort)
	}
}

func main() {
	utils.ChdirToBinaryDir()

	// Report the build and exit. This binary is shipped and run separately from golc-launcher, so
	// it needs its own way to answer "which release is this?".
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "-v") {
		fmt.Printf("GoLC ResultsAll %s\n", assets.Version)
		os.Exit(0)
	}

	// No report generation at startup: reports are built when they are first requested,
	// and a stale one cannot be served because the freshness stamp covers both the
	// selection and the scan identity.
	if deselected := utils.LoadDeselectedRepos(resultsBaseDir); len(deselected) > 0 {
		fmt.Printf("ℹ️  %d repositories are deselected — totals exclude them\n", len(deselected))
	}

	pageData, err := loadApplicationData()
	if err != nil {
		fmt.Println("❌", err)
		return
	}

	setupHTTPHandlers(pageData)
	handleServerStartup()
}
