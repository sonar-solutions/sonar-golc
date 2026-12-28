package utils

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// resultsDirName is the results tree the reports have always read from, relative to the
// binary's working directory.
const resultsDirName = "Results"

// The results page and the report generators each used to carry their own copy of
// "find the inventory, work out the result file names, read them". The copies drifted:
// they disagreed about the platform key for Bitbucket Data Center, about what to do when
// a project key is missing, and about whether to sanitize path components. That drift
// produced real bugs — a repository deselected on the page stayed counted in the PDF, and
// the summary reports were never generated for Bitbucket Data Center at all.
//
// This file is the single description of that layout. Both callers read through it, so a
// disagreement between them is no longer expressible.

// PlatformSpec describes where one DevOps platform's analysis inventory lives and how its
// per-repository result files are named.
type PlatformSpec struct {
	// Name is the canonical platform key, matching the DevOps value in config.json and
	// the suffix of the inventory file. Using one string for both is what removes the old
	// "bitbucketdc" versus "bitbucket_dc" mismatch.
	Name string

	// firstPart derives the leading component of a result file name. GitHub and GitLab
	// group by organization; Azure and Bitbucket group by project key.
	firstPart func(ProjectBranch) string

	// singleComponent marks the `file` platform, whose results are named
	// Result_<Repo>.json with no organization or branch.
	singleComponent bool
}

// platformSpecs is ordered, and detection takes the first match. Order matters when a
// Results directory holds inventories from more than one platform — a re-scan against a
// different platform without clearing Results — because an unordered lookup would pick
// randomly and the reports could then describe a different platform than the page.
var platformSpecs = []PlatformSpec{
	{Name: "github", firstPart: func(b ProjectBranch) string { return b.Org }},
	{Name: "gitlab", firstPart: func(b ProjectBranch) string { return b.Org }},
	{Name: "bitbucket", firstPart: projectKeyOrOrg},
	{Name: "bitbucket_dc", firstPart: projectKeyOrOrg},
	{Name: "azure", firstPart: projectKeyOrRepo},
	{Name: "file", firstPart: func(b ProjectBranch) string { return b.RepoSlug }, singleComponent: true},
}

// projectKeyOrOrg is the Bitbucket rule: group by project key, falling back to the
// organization. The fallback matters because an empty first component produces a file name
// that matches nothing, so the repository would silently vanish from the reports.
func projectKeyOrOrg(b ProjectBranch) string {
	if b.ProjectKey != "" {
		return b.ProjectKey
	}
	return b.Org
}

// projectKeyOrRepo is the Azure rule: group by project key, falling back to the repository
// name for the same reason.
func projectKeyOrRepo(b ProjectBranch) string {
	if b.ProjectKey != "" {
		return b.ProjectKey
	}
	return b.RepoSlug
}

// PlatformSpecFor returns the spec for a platform key.
func PlatformSpecFor(name string) (PlatformSpec, bool) {
	for _, spec := range platformSpecs {
		if spec.Name == name {
			return spec, true
		}
	}
	return PlatformSpec{}, false
}

// InventoryPath returns the analysis inventory file for this platform.
func (p PlatformSpec) InventoryPath(baseResultsDir string) string {
	return filepath.Join(baseResultsDir, "config", "analysis_result_"+p.Name+".json")
}

// FirstPart returns the leading component of this repository's result file name — the
// organization for GitHub and GitLab, the project key for Azure and Bitbucket.
func (p PlatformSpec) FirstPart(b ProjectBranch) string {
	if p.firstPart == nil {
		return b.Org
	}
	return p.firstPart(b)
}

// resultStem returns the result file name without its extension or role suffix.
// Components are sanitized so a GitLab subgroup or a `release/1.0` branch cannot turn the
// name into a nested path — and so that the name matches what the reporters wrote.
func (p PlatformSpec) resultStem(b ProjectBranch) string {
	if p.singleComponent {
		return "Result_" + SanitizeResultComponent(b.RepoSlug)
	}
	return "Result_" + SanitizeResultComponent(p.FirstPart(b)) +
		keySeparator + SanitizeResultComponent(b.RepoSlug) +
		keySeparator + SanitizeResultComponent(b.MainBranch)
}

// ByFilePath returns this repository's per-file result document.
func (p PlatformSpec) ByFilePath(baseResultsDir string, b ProjectBranch) string {
	return filepath.Join(baseResultsDir, "byfile-report", p.resultStem(b)+"_byfile.json")
}

// ByLanguagePath returns this repository's per-language result document.
func (p PlatformSpec) ByLanguagePath(baseResultsDir string, b ProjectBranch) string {
	return filepath.Join(baseResultsDir, "bylanguage-report", p.resultStem(b)+".json")
}

// DeselectionKey returns the key a deselection matches on, derived from the inventory
// fields through the same rules that name the files.
func (p PlatformSpec) DeselectionKey(b ProjectBranch) string {
	return DeselectionKeyForRepo(p.Name, p.FirstPart(b), b.RepoSlug, b.MainBranch)
}

// DetectPlatform finds which platform produced the results under baseResultsDir and
// returns its spec together with the raw inventory bytes.
func DetectPlatform(baseResultsDir string) (PlatformSpec, []byte, error) {
	for _, spec := range platformSpecs {
		if data, err := os.ReadFile(spec.InventoryPath(baseResultsDir)); err == nil {
			return spec, data, nil
		}
	}
	return PlatformSpec{}, nil, fmt.Errorf("no analysis result file found for any supported platform")
}

// PreferredBranches collapses an inventory to one entry per repository, preferring a
// main/master/default branch. An all-branches scan records several entries per repository,
// and the summaries report one row each.
//
// When no branch is a recognised main branch, the first one encountered wins. That is
// arbitrary but it is the long-standing behaviour, and changing which branch's line counts
// get reported is not something a repository-layout refactor should do quietly.
//
// The original spelling nested this inside a second, wider condition. The two were
// equivalent — the inner test is implied by the outer one in all eight combinations, so it
// never changed the outcome — and flattening it to the outer test alone is what this is.
func PreferredBranches(branches []ProjectBranch) map[string]ProjectBranch {
	preferred := make(map[string]ProjectBranch, len(branches))
	for _, branch := range branches {
		if _, seen := preferred[branch.RepoSlug]; !seen || isMainBranch(branch.MainBranch) {
			preferred[branch.RepoSlug] = branch
		}
	}
	return preferred
}

// ReadRepositoryData collects every analyzed repository from the result files under
// baseResultsDir, largest first, counted under the language selection persisted there.
func ReadRepositoryData(baseResultsDir string) ([]RepositoryData, error) {
	return ReadRepositoryDataWith(baseResultsDir, LoadLanguageExclusion(baseResultsDir))
}

// ReadRepositoryDataWith collects every analyzed repository, largest first, with each
// repository's CodeLines and top languages leaving out the excluded languages.
//
// A repository whose result documents are missing or unreadable is skipped rather than
// failing the whole read: one unreadable file should not cost the user the entire report.
func ReadRepositoryDataWith(baseResultsDir string, excluded LanguageExclusion) ([]RepositoryData, error) {
	spec, inventory, err := DetectPlatform(baseResultsDir)
	if err != nil {
		return nil, fmt.Errorf("error reading analysis result file: %w", err)
	}

	var analysis AnalysisResult
	if err := json.Unmarshal(inventory, &analysis); err != nil {
		return nil, fmt.Errorf("error decoding JSON analysis result file for platform %s: %w", spec.Name, err)
	}

	var repositories []RepositoryData
	for _, branch := range PreferredBranches(analysis.ProjectBranches) {
		repo, ok := readRepository(baseResultsDir, spec, branch, excluded)
		if !ok {
			continue
		}
		repositories = append(repositories, repo)
	}

	// Largest first, ties broken by key. The tiebreak matters: sort.Slice gives no
	// ordering guarantee for equal elements and the input arrives from a map, so
	// repositories with the same size — commonly several at zero — could be ordered
	// differently between runs, Go versions or callers. That turns every report diff into
	// noise and makes row numbers move for no reason.
	sort.Slice(repositories, func(i, j int) bool {
		if repositories[i].CodeLines != repositories[j].CodeLines {
			return repositories[i].CodeLines > repositories[j].CodeLines
		}
		return repositories[i].Key < repositories[j].Key
	})
	for i := range repositories {
		repositories[i].Number = i + 1
	}
	return repositories, nil
}

// fileTotals are the figures at the top of a by-file result.
type fileTotals struct {
	TotalLines      int
	TotalBlankLines int
	TotalComments   int
	TotalCodeLines  int
}

// readFileTotals reads a by-file result's totals without the files that follow them. Those
// can run to hundreds of megabytes over a large organization, and the results page reads
// every repository's totals again on each change to the selection.
func readFileTotals(path string) (fileTotals, error) {
	var totals fileTotals
	file, err := os.Open(path)
	if err != nil {
		return totals, err
	}
	defer file.Close()

	fields := map[string]*int{
		"TotalLines":      &totals.TotalLines,
		"TotalBlankLines": &totals.TotalBlankLines,
		"TotalComments":   &totals.TotalComments,
		"TotalCodeLines":  &totals.TotalCodeLines,
	}
	decoder := json.NewDecoder(file)
	if _, err := decoder.Token(); err != nil { // the opening brace
		return totals, err
	}
	for len(fields) > 0 && decoder.More() {
		name, err := decoder.Token()
		if err != nil {
			return totals, err
		}
		key, _ := name.(string)
		target, wanted := fields[key]
		if !wanted {
			var skipped json.RawMessage
			if err := decoder.Decode(&skipped); err != nil {
				return totals, err
			}
			continue
		}
		if err := decoder.Decode(target); err != nil {
			return totals, err
		}
		delete(fields, key)
	}
	if len(fields) > 0 {
		return totals, fmt.Errorf("%s: totals missing, the file is incomplete", path)
	}
	return totals, nil
}

// readRepository builds one repository's row from its result documents, reporting ok=false
// when they cannot be read.
func readRepository(baseResultsDir string, spec PlatformSpec, branch ProjectBranch, excluded LanguageExclusion) (RepositoryData, bool) {
	report, err := readFileTotals(spec.ByFilePath(baseResultsDir, branch))
	if err != nil {
		return RepositoryData{}, false
	}

	// The repository counts under the global set plus its own exclusions.
	key := spec.DeselectionKey(branch)
	scoped := excluded.ForRepo(key)

	// What the repository leaves out by folder comes off every figure first, as if those
	// files had not been scanned; the languages held out of the total come off after.
	cut := scoped.Folders()
	cutTotal := cut.Total()
	report.TotalLines -= cutTotal.Lines
	report.TotalBlankLines -= cutTotal.BlankLines
	report.TotalComments -= cutTotal.Comments
	report.TotalCodeLines -= cutTotal.CodeLines

	// The per-language document answers three questions from one parse: how much of the
	// total is the languages held out of it, which languages are the largest, and which
	// languages the repository has at all.
	codeLines := report.TotalCodeLines
	var topLanguages, chips []LanguageShare
	var languages []string
	lines := make(map[string]int)
	if langData, err := os.ReadFile(spec.ByLanguagePath(baseResultsDir, branch)); err == nil {
		var byLang struct {
			Results []LanguageShare `json:"Results"`
		}
		if json.Unmarshal(langData, &byLang) == nil {
			for i := range byLang.Results {
				byLang.Results[i].CodeLines -= cut.CodeLines(byLang.Results[i].Language)
			}
			for _, r := range byLang.Results {
				if scoped.Excludes(r.Language) {
					codeLines -= r.CodeLines
				}
				if r.Language != "" {
					languages = append(languages, r.Language)
					lines[r.Language] += r.CodeLines
				}
			}
			sort.Strings(languages)
			topLanguages = RankTopLanguages(byLang.Results, TopLanguagesShown, scoped)
			chips = RankLanguageChips(byLang.Results, TopLanguagesShown, scoped)
		}
	}

	// Org carries the naming component rather than the raw inventory Org, so that on Azure
	// and Bitbucket it names the project the repository is actually grouped under. For
	// GitHub and GitLab the two are the same value.
	org := spec.FirstPart(branch)
	if spec.singleComponent {
		org = ""
	}

	return RepositoryData{
		Key:           key,
		Repository:    branch.RepoSlug,
		Org:           org,
		Branch:        branch.MainBranch,
		Lines:         report.TotalLines,
		BlankLines:    report.TotalBlankLines,
		Comments:      report.TotalComments,
		CodeLines:     codeLines,
		LinesF:        FormatCodeLines(float64(report.TotalLines)),
		BlankLinesF:   FormatCodeLines(float64(report.TotalBlankLines)),
		CommentsF:     FormatCodeLines(float64(report.TotalComments)),
		CodeLinesF:    FormatCodeLines(float64(codeLines)),
		TopLanguages:  topLanguages,
		LanguageChips: chips,
		Languages:     languages,
		LanguageLines: lines,

		FoldersLeftOut:          cut.Folders,
		FoldersLeftOutCodeLines: cut.CountedCodeLines(scoped),
	}, true
}
