package utils

import (
	"encoding/csv"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// TopLanguagesShown is how many of a repository's largest languages are surfaced
// alongside its totals.
const TopLanguagesShown = 5

// LanguageShare is one language's contribution to a single repository.
type LanguageShare struct {
	Language   string `json:"Language"`
	CodeLines  int    `json:"CodeLines"`
	CodeLinesF string `json:"CodeLinesF"`
	// Excluded marks a language left out of the repository's total; see RankLanguageChips.
	// Everywhere marks one excluded by the global set, which the repository cannot change.
	Excluded   bool `json:"Excluded,omitempty"`
	Everywhere bool `json:"Everywhere,omitempty"`
}

// RankTopLanguages returns a repository's largest languages, biggest first, capped at
// limit.
//
// The languages held out of the headline total are excluded, matching the CodeLines
// figure these languages appear next to. Including them would let a repository show
// "JSON 240K" beside a code-line count that deliberately does not contain those lines.
//
// Ties break on language name so the output is stable across runs.
func RankTopLanguages(languages []LanguageShare, limit int, excluded LanguageExclusion) []LanguageShare {
	ranked := make([]LanguageShare, 0, len(languages))
	for _, lang := range languages {
		name := strings.TrimSpace(lang.Language)
		if name == "" || excluded.Excludes(name) || lang.CodeLines <= 0 {
			continue
		}
		ranked = append(ranked, LanguageShare{
			Language:   name,
			CodeLines:  lang.CodeLines,
			CodeLinesF: FormatCodeLines(float64(lang.CodeLines)),
		})
	}

	return rankShares(ranked, limit)
}

// RankLanguageChips returns the languages the results page offers a switch for in a
// repository's row: its largest languages, biggest first, capped at limit.
//
// Unlike RankTopLanguages it keeps the excluded languages, flagged, so a row always shows
// the repository's real largest languages: those it excludes of its own can be switched
// back on from the row, and those excluded globally show switched off and locked - they
// are switched on the Languages card, not per repository. excluded is expected to be
// scoped to the repository with ForRepo.
func RankLanguageChips(languages []LanguageShare, limit int, excluded LanguageExclusion) []LanguageShare {
	ranked := make([]LanguageShare, 0, len(languages))
	for _, lang := range languages {
		name := strings.TrimSpace(lang.Language)
		if name == "" || lang.CodeLines <= 0 {
			continue
		}
		ranked = append(ranked, LanguageShare{
			Language:   name,
			CodeLines:  lang.CodeLines,
			CodeLinesF: FormatCodeLines(float64(lang.CodeLines)),
			Excluded:   excluded.Excludes(name),
			Everywhere: excluded.ExcludesEverywhere(name),
		})
	}
	return rankShares(ranked, limit)
}

// rankShares orders languages biggest first, ties by name so the output is stable across
// runs, and caps the list at limit.
func rankShares(ranked []LanguageShare, limit int) []LanguageShare {
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].CodeLines != ranked[j].CodeLines {
			return ranked[i].CodeLines > ranked[j].CodeLines
		}
		return ranked[i].Language < ranked[j].Language
	})

	if limit > 0 && len(ranked) > limit {
		ranked = ranked[:limit]
	}
	return ranked
}

// RepositoryData represents a single repository's data for summary reports
type RepositoryData struct {
	Number int `json:"Number"`
	// Key is the repository's identity across the reports — the stem of its result
	// file — and is what a deselection matches on.
	Key        string `json:"Key"`
	Repository string `json:"Repository"`
	// Org is what the repository is grouped under and its result file is named after: the
	// organization on GitHub, the group on GitLab, the project on Azure and Bitbucket.
	Org string `json:"Org,omitempty"`
	// Organization and Project are the two levels apart, as the CSV lists them. Project is
	// empty on GitHub, and for a GitLab project directly in the scanned group.
	Organization string `json:"Organization,omitempty"`
	Project      string `json:"Project,omitempty"`
	Branch       string `json:"Branch"`
	Lines        int    `json:"Lines"`
	BlankLines   int    `json:"BlankLines"`
	Comments     int    `json:"Comments"`
	CodeLines    int    `json:"CodeLines"`
	LinesF       string `json:"LinesF"`
	BlankLinesF  string `json:"BlankLinesF"`
	CommentsF    string `json:"CommentsF"`
	CodeLinesF   string `json:"CodeLinesF"`
	// TopLanguages are the repository's largest languages, biggest first, excluding the
	// languages held out of its totals. Empty when no by-language result file was found.
	TopLanguages []LanguageShare `json:"TopLanguages,omitempty"`
	// LanguageChips are the languages its row on the results page offers a switch for -
	// see RankLanguageChips. Page-only, so not written to the reports.
	LanguageChips []LanguageShare `json:"-"`
	// Languages names every language the repository has, sorted, and LanguageLines holds
	// each one's code lines - some have none, e.g. files holding only comments. Page-only.
	Languages     []string       `json:"-"`
	LanguageLines map[string]int `json:"-"`
	// FoldersLeftOut are the folders its figures leave out, and FoldersLeftOutCodeLines
	// the code lines they would add.
	FoldersLeftOut          []string `json:"FoldersLeftOut,omitempty"`
	FoldersLeftOutCodeLines int      `json:"FoldersLeftOutCodeLines,omitempty"`
	// PullRequests are the repository's pull requests in the last full months. Nil when the
	// scan did not count them.
	PullRequests *PullRequestCount `json:"PullRequests,omitempty"`
	// Deselected marks a row excluded from the totals. Set only on the results page's
	// table view, where counted and deselected rows are interleaved so a deselected
	// repository keeps its ranked position.
	Deselected bool `json:"Deselected,omitempty"`
}

// CountsCode reports whether a language contributes code lines to the repository. A
// language with none cannot keep a repository counting anything, whatever its switch says.
func (r RepositoryData) CountsCode(language string) bool {
	return r.LanguageLines[language] > 0
}

// PrimaryLanguage returns the repository's largest language, or "" when unknown.
func (r RepositoryData) PrimaryLanguage() string {
	if len(r.TopLanguages) == 0 {
		return ""
	}
	return r.TopLanguages[0].Language
}

// AnalysisResult represents the structure of analysis result files
type AnalysisResult struct {
	NumRepositories int             `json:"NumRepositories"`
	ProjectBranches []ProjectBranch `json:"ProjectBranches"`
}

// ProjectBranch represents a project branch with repository information
type ProjectBranch struct {
	Org          string `json:"Org"`
	ProjectKey   string `json:"ProjectKey"`
	Namespace    string `json:"Namespace,omitempty"` // GitLab only: the project's full path
	RepoSlug     string `json:"RepoSlug"`
	MainBranch   string `json:"MainBranch"`
	SizeRepo     string `json:"SizeRepo"`
	TotalCommits int    `json:"TotalCommits"`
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

// detectPlatformAndReadAnalysis reports which platform produced the results and returns
// the raw inventory. Delegates to the shared platform table; kept as a name the existing
// tests exercise.
func detectPlatformAndReadAnalysis() (string, []byte, error) {
	spec, data, err := DetectPlatform(resultsDirName)
	return spec.Name, data, err
}

// getFirstPartForPlatform returns the leading component of a result file name for a
// platform. Delegates to the shared platform table.
func getFirstPartForPlatform(platform string, branch ProjectBranch, repoSlug string) string {
	spec, ok := PlatformSpecFor(platform)
	if !ok {
		return repoSlug
	}
	return spec.FirstPart(branch)
}

// getRepositoryData collects all repository data from the result files. The layout logic
// lives in repository_reader.go so the results page and these reports cannot disagree
// about it.
func getRepositoryData() ([]RepositoryData, error) {
	return ReadRepositoryData(resultsDirName)
}

// PartitionDeselected splits repositories into those still counted and those the
// user deselected on the results page, renumbering each group from 1 so both render
// as standalone tables. Order within each group is preserved.
func PartitionDeselected(repositories []RepositoryData, deselected DeselectionSet) (kept, removed []RepositoryData) {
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

// DeselectedRecords converts repositories into the persisted deselection records
// used by the reports to describe what was removed.
func DeselectedRecords(repositories []RepositoryData) []DeselectedRepo {
	records := make([]DeselectedRepo, 0, len(repositories))
	for _, repo := range repositories {
		records = append(records, DeselectedRepo{
			Key:    repo.Key,
			Org:    repo.Org,
			Repo:   repo.Repository,
			Branch: repo.Branch,
		})
	}
	return records
}

// WriteRepositoryCSV writes every repository analyzed under directory as CSV, largest first,
// followed by their totals and then by the ones the selection leaves out.
func WriteRepositoryCSV(w io.Writer, directory string, selection ReportSelection) error {
	repositories, err := ReadRepositoryDataWith(directory, selection.Excluded)
	if err != nil {
		return err
	}
	counted, deselected := PartitionDeselected(repositories, DeselectionKeys(selection.Deselected))

	// The top languages occupy fixed columns rather than one packed cell so a spreadsheet
	// can sort or pivot on them.
	header := []string{"#", "Organization", "Project", "Repository", "Branch", "Lines", "Blank Lines", "Comments", "Code Lines"}
	for i := 1; i <= TopLanguagesShown; i++ {
		header = append(header, fmt.Sprintf("Language %d", i), fmt.Sprintf("Language %d Code Lines", i))
	}
	pullRequests := LoadPullRequestReport(directory)
	if pullRequests != nil {
		header = append(header, "PRs per Month", "PRs 12 Months", "PRs Not Counted")
	}
	rows := [][]string{header}
	total := RepositoryData{Repository: fmt.Sprintf("%d repositories", len(counted))}
	for _, repo := range counted {
		rows = append(rows, repositoryCSVRow(repo))
		total.Lines += repo.Lines
		total.BlankLines += repo.BlankLines
		total.Comments += repo.Comments
		total.CodeLines += repo.CodeLines
	}
	totalRow := repositoryCSVRow(total)
	totalRow[0] = "TOTAL"
	totalRow = append(totalRow, pullRequestTotals(pullRequests.Summarize(repositoryKeys(counted)))...)
	rows = append(rows, totalRow)

	// Deselected repositories follow the totals, flagged in the first column so a
	// spreadsheet filter separates them and they can never be mistaken for counted rows.
	for _, repo := range deselected {
		row := repositoryCSVRow(repo)
		row[0] = "DESELECTED"
		rows = append(rows, row)
	}
	return csv.NewWriter(w).WriteAll(rows)
}

// csvText keeps a spreadsheet from running a name as a formula, which it does when the name
// starts with one of these characters, as the folder "@angular" or the branch "=1+1" do.
func csvText(name string) string {
	if name != "" && strings.ContainsRune("=+-@\t\r", rune(name[0])) {
		return "'" + name
	}
	return name
}

// repositoryCSVRow builds one repository's CSV row, padding the language columns so
// every row has the same width regardless of how many languages a repository has.
func repositoryCSVRow(repo RepositoryData) []string {
	row := []string{
		strconv.Itoa(repo.Number),
		csvText(repo.Organization),
		csvText(repo.Project),
		csvText(repo.Repository),
		csvText(repo.Branch),
		strconv.Itoa(repo.Lines),
		strconv.Itoa(repo.BlankLines),
		strconv.Itoa(repo.Comments),
		strconv.Itoa(repo.CodeLines),
	}
	for i := 0; i < TopLanguagesShown; i++ {
		if i < len(repo.TopLanguages) {
			row = append(row, repo.TopLanguages[i].Language, strconv.Itoa(repo.TopLanguages[i].CodeLines))
		} else {
			row = append(row, "", "")
		}
	}
	if repo.PullRequests == nil {
		return row
	}
	if repo.PullRequests.Unavailable != "" {
		return append(row, notAvailable, notAvailable, notAvailable)
	}
	return append(row, pullRequestCells(repo.PullRequests.Total(), repo.PullRequests.ByBots())...)
}

// notAvailable stands where a repository's pull requests could not be read. A zero would
// say that it has none.
const notAvailable = "not available"

// pullRequestTotals are the pull request cells of the totals row: none when the scan did
// not count them.
func pullRequestTotals(summary *PullRequestSummary) []string {
	switch {
	case summary == nil:
		return nil
	case summary.Counted == 0:
		return []string{notAvailable, notAvailable, notAvailable}
	default:
		return pullRequestCells(summary.Total, summary.ByBots)
	}
}

// pullRequestCells writes the monthly average with a decimal, so that a quiet repository
// does not read as having none and the cell stays a number.
func pullRequestCells(total, byBots int) []string {
	return []string{
		strconv.FormatFloat(float64(total)/PullRequestMonths, 'f', 1, 64),
		strconv.Itoa(total),
		strconv.Itoa(byBots),
	}
}

// repositoryKeys returns the keys of these repositories.
func repositoryKeys(repositories []RepositoryData) []string {
	keys := make([]string, 0, len(repositories))
	for _, repo := range repositories {
		keys = append(keys, repo.Key)
	}
	return keys
}
