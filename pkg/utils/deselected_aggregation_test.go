package utils

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// writeByLanguageResult writes one repository's by-language result file, the input
// the global report is aggregated from.
func writeByLanguageResult(t *testing.T, dir, fileName string, langs []LanguageData1) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(FileData{Results: langs})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, fileName), data, 0644); err != nil {
		t.Fatal(err)
	}
}

func TestCollectResultTotalsExcludesDeselectedRepos(t *testing.T) {
	base := t.TempDir()
	byLang := filepath.Join(base, "bylanguage-report")

	writeByLanguageResult(t, byLang, "Result_org__keep__main.json", []LanguageData1{
		{Language: "Go", CodeLines: 100},
		{Language: "JSON", CodeLines: 900}, // held out of the headline total
	})
	writeByLanguageResult(t, byLang, "Result_org__drop__main.json", []LanguageData1{
		{Language: "Go", CodeLines: 50},
		{Language: testLangJava, CodeLines: 25},
	})

	deselected := DeselectionSet{DeselectionKey("org", testRepoDrop, testBranchMain): true}
	totals, repoTotals, err := collectResultTotals(base, deselected, DefaultLanguageExclusion())
	if err != nil {
		t.Fatalf("collectResultTotals: %v", err)
	}

	// The deselected repository must contribute to neither the language breakdown...
	if totals[testLangJava] != 0 {
		t.Errorf("Java = %d, want 0: the only Java came from the deselected repo", totals[testLangJava])
	}
	if totals["Go"] != 100 {
		t.Errorf("Go = %d, want 100 (deselected repo's 50 must not count)", totals["Go"])
	}
	// ...nor the per-repository totals that drive the largest-repo figure.
	if len(repoTotals) != 1 {
		t.Fatalf("got %d repo totals, want 1", len(repoTotals))
	}
	if repoTotals[0].Repo != testRepoKeep {
		t.Errorf("repo = %q, want keep", repoTotals[0].Repo)
	}
	// JSON is excluded from a repository's contribution, as everywhere else.
	if repoTotals[0].CodeLines != 100 {
		t.Errorf("CodeLines = %d, want 100 (JSON excluded)", repoTotals[0].CodeLines)
	}
	if repoTotals[0].Key != DeselectionKey("org", testRepoKeep, testBranchMain) {
		t.Errorf("Key = %q, want %q", repoTotals[0].Key, DeselectionKey("org", testRepoKeep, testBranchMain))
	}
}

func TestCollectResultTotalsWithNilSetCountsEverything(t *testing.T) {
	base := t.TempDir()
	byLang := filepath.Join(base, "bylanguage-report")

	writeByLanguageResult(t, byLang, "Result_org__a__main.json", []LanguageData1{{Language: "Go", CodeLines: 10}})
	writeByLanguageResult(t, byLang, "Result_org__b__main.json", []LanguageData1{{Language: "Go", CodeLines: 20}})

	totals, repoTotals, err := collectResultTotals(base, nil, DefaultLanguageExclusion())
	if err != nil {
		t.Fatalf("collectResultTotals: %v", err)
	}
	if totals["Go"] != 30 {
		t.Errorf("Go = %d, want 30", totals["Go"])
	}
	if len(repoTotals) != 2 {
		t.Errorf("got %d repo totals, want 2", len(repoTotals))
	}
}

func TestCollectLanguageTotalsUnchangedByDeselectionFeature(t *testing.T) {
	// collectLanguageTotals is the pre-existing entry point; it must keep counting
	// every result file regardless of any persisted selection.
	base := t.TempDir()
	byLang := filepath.Join(base, "bylanguage-report")
	writeByLanguageResult(t, byLang, "Result_org__a__main.json", []LanguageData1{{Language: "Go", CodeLines: 7}})

	if err := SaveDeselectedRepos(base, []DeselectedRepo{
		{Key: DeselectionKey("org", "a", testBranchMain), Repo: "a"},
	}); err != nil {
		t.Fatal(err)
	}

	totals, err := collectLanguageTotals(base)
	if err != nil {
		t.Fatalf("collectLanguageTotals: %v", err)
	}
	if totals["Go"] != 7 {
		t.Errorf("Go = %d, want 7: collectLanguageTotals must not apply a selection", totals["Go"])
	}
}

func TestRepositoryCSVHonoursDeselectionForSubgroupOrg(t *testing.T) {
	// Regression test for the key-divergence bug: a GitLab subgroup org ("group/subgroup")
	// and a slashed branch ("release/1.0") both put a path separator in a key component.
	// The results page and this generator built their file paths separately, so the key
	// they derived diverged and a repository deselected on the page stayed counted here.
	dir := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	for _, sub := range []string{
		"Results/config", "Results/byfile-report",
	} {
		if err := os.MkdirAll(sub, 0755); err != nil {
			t.Fatal(err)
		}
	}

	const (
		org    = "group/subgroup"
		branch = "release/1.0"
	)
	invJSON, _ := json.Marshal(AnalysisResult{
		NumRepositories: 2,
		ProjectBranches: []ProjectBranch{
			{Org: org, RepoSlug: testRepoKeep, MainBranch: branch},
			{Org: org, RepoSlug: testRepoDrop, MainBranch: branch},
		},
	})
	if err := os.WriteFile("Results/config/analysis_result_gitlab.json", invJSON, 0644); err != nil {
		t.Fatal(err)
	}

	// File names are spelled out as the reporters actually write them —
	// strings.Replace(OutputName, "/", "_", -1) — and deliberately NOT built by calling
	// SanitizeResultComponent. Deriving the fixture from the function under test would
	// make this pass for any substitution rule, including one that never finds the file.
	const (
		onDiskOrg    = "group_subgroup"
		onDiskBranch = "release_1.0"
	)
	writeByFile := func(repo string, code int) {
		name := fmt.Sprintf("Result_%s__%s__%s_byfile.json", onDiskOrg, repo, onDiskBranch)
		body, _ := json.Marshal(map[string]int{
			"TotalLines": code * 2, "TotalBlankLines": 1, "TotalComments": 2, "TotalCodeLines": code,
		})
		if err := os.WriteFile(filepath.Join("Results/byfile-report", name), body, 0644); err != nil {
			t.Fatal(err)
		}
	}
	writeByFile(testRepoKeep, 100)
	writeByFile(testRepoDrop, 40)

	// The key the results page would submit for the deselected repository.
	pageKey := DeselectionKeyForRepo("gitlab", org, testRepoDrop, branch)
	if err := SaveDeselectedRepos("Results", []DeselectedRepo{
		{Key: pageKey, Org: org, Repo: testRepoDrop, Branch: branch},
	}); err != nil {
		t.Fatal(err)
	}

	// Both repositories must be found at all — separators mapped to "_" is what makes
	// the file names resolve.
	rows := readCSV(t, "Results", ReportSelection{Deselected: LoadDeselectedRepos("Results")})
	if len(rows) != 4 {
		t.Fatalf("got %v, want both repositories (subgroup file names must resolve)", rows)
	}
	if rows[2][8] != "100" {
		t.Errorf("total = %s code lines, want 100: the deselected repo is still counted", rows[2][8])
	}
	if rows[3][0] != "DESELECTED" || rows[3][3] != testRepoDrop {
		t.Errorf("last row = %v, want drop flagged as deselected", rows[3])
	}
}
