package utils

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ScanSummary records the per-run repository breakdown produced during the
// analysis-discovery phase of a platform scan (Azure, GitHub, GitLab, Bitbucket
// Cloud/DC). It is surfaced in the ResultsAll web page and the global PDF report
// so a large org-wide scan makes clear how many repositories were analyzed versus
// filtered out (archived/disabled, empty, excluded, or without the branch the user named).
//
// By construction Scanned == Analyzed + Archived + Empty + Excluded + NoBranch + Skipped,
// so the breakdown always reconciles regardless of each platform's internal counting.
//
// Analyzed is every repository the scan set out to count. The ones that failed, while
// reading their branches or later while cloning or counting, are listed in SkippedRepo and
// the reports subtract them. Skipped counts repositories left out for any other reason.
type ScanSummary struct {
	Platform string `json:"Platform"`
	Scanned  int    `json:"Scanned"`
	Analyzed int    `json:"Analyzed"`
	Archived int    `json:"Archived"`
	Empty    int    `json:"Empty"`
	Excluded int    `json:"Excluded"`
	Skipped  int    `json:"Skipped"`
	// NoBranch counts the repositories skipped because they do not have Branch.
	NoBranch int `json:"NoBranch,omitempty"`
	// Branch is the branch the user named. Empty when the default branches were counted.
	Branch string `json:"Branch,omitempty"`
	// OtherBranch lists the repositories counted on their default branch because they do
	// not have Branch.
	OtherBranch []OtherBranchRepo `json:"OtherBranch,omitempty"`
}

// NewScanSummary builds a ScanSummary from a platform's per-run counts. It exists
// so every platform shares one field mapping instead of repeating the struct
// literal; Scanned is left to SaveScanSummary to derive.
func NewScanSummary(platform string, analyzed, archived, empty, excluded, skipped int) ScanSummary {
	return ScanSummary{
		Platform: platform,
		Analyzed: analyzed,
		Archived: archived,
		Empty:    empty,
		Excluded: excluded,
		Skipped:  skipped,
	}
}

// ScanSummaryPath returns the canonical location of the scan-summary file for a
// given base Results directory.
func ScanSummaryPath(baseResultsDir string) string {
	return filepath.Join(baseResultsDir, "config", "analysis_summary.json")
}

// SaveScanSummary writes the scan summary under <baseResultsDir>/config. The
// Scanned total is (re)derived from the category counts so the persisted
// breakdown always reconciles. The file is always overwritten so a clean re-run
// clears any stale summary from a previous analysis.
func SaveScanSummary(baseResultsDir string, summary ScanSummary) error {
	summary.Scanned = summary.Analyzed + summary.Archived + summary.Empty + summary.Excluded + summary.NoBranch + summary.Skipped

	path := ScanSummaryPath(baseResultsDir)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(summary, "", "    ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

// PersistScanSummary saves the scan summary and logs (rather than propagates) any
// error. A failed summary write must never abort an otherwise-successful scan, so
// every platform funnels through this helper instead of repeating the same
// save-and-log boilerplate. What BranchChoice.Pick and RecordNotCounted recorded is added to
// it, and the repositories it only counts are named in files beside it.
func PersistScanSummary(baseResultsDir string, summary ScanSummary, choice BranchChoice) {
	records := takeDiscoveryRecords()
	summary.Branch = choice.Name
	summary.Analyzed += len(records.failed)
	for _, repo := range records.notCounted {
		if repo.Reason == NotCountedNoBranch {
			summary.NoBranch++
		}
	}
	summary.OtherBranch = records.otherBranch
	sort.SliceStable(summary.OtherBranch, func(i, j int) bool {
		return strings.ToLower(summary.OtherBranch[i].Repository) < strings.ToLower(summary.OtherBranch[j].Repository)
	})

	if err := SaveScanSummary(baseResultsDir, summary); err != nil {
		NewLogger().Errorf("❌ Error saving scan summary: %v", err)
	}
	if err := SaveNotCountedRepos(baseResultsDir, records.notCounted); err != nil {
		NewLogger().Errorf("❌ Error saving the repositories not counted: %v", err)
	}
	if err := SaveSkippedRepos(baseResultsDir, records.failed); err != nil {
		NewLogger().Errorf("❌ Error saving the repositories that could not be read: %v", err)
	}
}

// NothingToAnalyzeReason explains a scan that found no repository to analyze, from the
// summary it saved. Empty when the summary does not tell.
func NothingToAnalyzeReason(baseResultsDir string) string {
	summary := LoadScanSummary(baseResultsDir)
	if summary == nil {
		return ""
	}
	failed := len(LoadSkippedRepos(baseResultsDir))
	switch {
	case summary.NoBranch > 0 && failed > 0:
		return fmt.Sprintf("Branch %q was not found in %d of the repositories, and the branches of the other %d could not be read", summary.Branch, summary.NoBranch, failed)
	case summary.NoBranch > 0:
		// "Checked", because a project whose repositories could not be listed is only in the log.
		return fmt.Sprintf("Branch %q was not found in any repository (%d checked). Check its name, or choose to count the default branch instead", summary.Branch, summary.NoBranch)
	case failed > 0:
		return fmt.Sprintf("The branches of the repositories found could not be read (%d failed). Check that the token can read their code", failed)
	default:
		return ""
	}
}

// LoadScanSummary reads the scan summary for a base Results directory. A missing
// or unreadable file yields nil (not an error): reports should render fine on
// older result sets that predate this feature.
func LoadScanSummary(baseResultsDir string) *ScanSummary {
	data, err := os.ReadFile(ScanSummaryPath(baseResultsDir))
	if err != nil {
		return nil
	}
	var summary ScanSummary
	if err := json.Unmarshal(data, &summary); err != nil {
		return nil
	}
	return &summary
}
