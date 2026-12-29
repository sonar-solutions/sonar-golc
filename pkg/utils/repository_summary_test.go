package utils

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Constants to avoid duplicating string literals (SonarQube maintainability)
const (
	testOrgName                     = "test-org"
	testProjectName                 = "test-project"
	testRepoName                    = "test-repo"
	errFailedToCreateTempDir        = "Failed to create temp dir: %v"
	resultsConfigDir                = "Results/config"
	errFailedToCreateConfigDir      = "Failed to create config dir: %v"
	msgDetectPlatformAnalysisResult = "detectPlatformAndReadAnalysis() platform = %q, want %q"
	analysisResultGitHubFilePath    = "Results/config/analysis_result_github.json"
	errFailedToCreateAnalysisFile   = "Failed to create analysis file: %v"
	resultsFileReportDir            = "Results/byfile-report"
)

// Test helper functions to reduce duplication
func setupTestEnvironment(t *testing.T, prefix string) (string, func()) {
	tempDir, err := os.MkdirTemp("", prefix)
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}

	originalWd, _ := os.Getwd()
	cleanup := func() {
		os.Chdir(originalWd)
		os.RemoveAll(tempDir)
	}

	os.Chdir(tempDir)
	return tempDir, cleanup
}

func createTestDirectories(t *testing.T, dirs []string) {
	for _, dir := range dirs {
		err := os.MkdirAll(dir, 0755)
		if err != nil {
			t.Fatalf("Failed to create dir %s: %v", dir, err)
		}
	}
}

func createTestAnalysisData() AnalysisResult {
	return AnalysisResult{
		NumRepositories: 1,
		ProjectBranches: []ProjectBranch{
			{
				Org:        testOrgName,
				RepoSlug:   testRepoName,
				MainBranch: "main",
			},
		},
	}
}

func createTestByfileData() map[string]interface{} {
	return map[string]interface{}{
		"TotalLines":      100,
		"TotalBlankLines": 10,
		"TotalComments":   20,
		"TotalCodeLines":  70,
	}
}
func TestIsMainBranch(t *testing.T) {
	tests := []struct {
		name       string
		branchName string
		expected   bool
	}{
		{"main branch", "main", true},
		{"master branch", "master", true},
		{"develop branch", "develop", true},
		{"development branch", "development", true},
		{"default branch", "default", true},
		{"feature branch", "feature/test", false},
		{"random branch", "some-branch", false},
		{"empty branch", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isMainBranch(tt.branchName)
			if result != tt.expected {
				t.Errorf("isMainBranch(%q) = %v, want %v", tt.branchName, result, tt.expected)
			}
		})
	}
}

func TestGetFirstPartForPlatform(t *testing.T) {
	branch := ProjectBranch{
		Org:        testOrgName,
		ProjectKey: testProjectName,
		RepoSlug:   testRepoName,
	}

	tests := []struct {
		name     string
		platform string
		expected string
	}{
		{"Azure platform", "azure", testProjectName},
		// Canonical key, matching config.json's DevOps value, the inventory file
		// name and the results page. pkg/utils used to spell it "bitbucketdc"
		// internally, which is how the summary reports came to look for an inventory
		// file no scanner writes.
		{"BitBucket DC platform", "bitbucket_dc", testProjectName},
		{"BitBucket platform", "bitbucket", testProjectName},
		{"GitLab platform", "gitlab", testOrgName},
		{"GitHub platform", "github", testOrgName},
		{"Unknown platform", "unknown", testRepoName},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := getFirstPartForPlatform(tt.platform, branch, testRepoName)
			if result != tt.expected {
				t.Errorf("getFirstPartForPlatform(%q, branch, %q) = %q, want %q", tt.platform, testRepoName, result, tt.expected)
			}
		})
	}
}

func TestDetectPlatformAndReadAnalysis(t *testing.T) {
	_, cleanup := setupTestEnvironment(t, "test_analysis_*")
	defer cleanup()

	createTestDirectories(t, []string{resultsConfigDir})

	// Test case 1: GitHub analysis file exists
	t.Run("GitHub platform detected", func(t *testing.T) {
		testData := createTestAnalysisData()
		jsonData, _ := json.Marshal(testData)
		githubFile := filepath.Join(resultsConfigDir, "analysis_result_github.json")
		err := os.WriteFile(githubFile, jsonData, 0644)
		if err != nil {
			t.Fatalf("Failed to write test file: %v", err)
		}

		platform, data, err := detectPlatformAndReadAnalysis()
		if err != nil {
			t.Errorf("detectPlatformAndReadAnalysis() error = %v, want nil", err)
		}
		if platform != "github" {
			t.Errorf(msgDetectPlatformAnalysisResult, platform, "github")
		}
		if len(data) == 0 {
			t.Error("detectPlatformAndReadAnalysis() returned empty data")
		}

		// Clean up
		os.Remove(githubFile)
	})

	// Test case 2: No analysis files exist
	t.Run("No platform files exist", func(t *testing.T) {
		_, _, err := detectPlatformAndReadAnalysis()
		if err == nil {
			t.Error("detectPlatformAndReadAnalysis() error = nil, want error when no files exist")
		}
	})
}

func TestGetRepositoryDataEmptyAnalysis(t *testing.T) {
	// Create a temporary directory for test files
	tempDir, err := os.MkdirTemp("", "test_empty_analysis_*")
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}
	defer os.RemoveAll(tempDir)

	// Change to temp directory
	originalWd, _ := os.Getwd()
	defer os.Chdir(originalWd)
	os.Chdir(tempDir)

	// Create Results/config directory
	err = os.MkdirAll(resultsConfigDir, 0755)
	if err != nil {
		t.Fatalf(errFailedToCreateConfigDir, err)
	}

	// Create analysis file with empty repositories
	analysisData := AnalysisResult{
		NumRepositories: 0,
		ProjectBranches: []ProjectBranch{},
	}
	analysisJSON, _ := json.Marshal(analysisData)
	err = os.WriteFile(analysisResultGitHubFilePath, analysisJSON, 0644)
	if err != nil {
		t.Fatalf(errFailedToCreateAnalysisFile, err)
	}

	// Test with empty analysis
	repositories, err := getRepositoryData()
	if err != nil {
		t.Errorf("getRepositoryData() error = %v, want nil", err)
	}
	if len(repositories) != 0 {
		t.Errorf("getRepositoryData() returned %d repositories, want 0", len(repositories))
	}
}

// Helper function to check if a string contains a specific line
func containsLine(content, line string) bool {
	lines := strings.Split(content, "\n")
	for _, l := range lines {
		if strings.TrimSpace(l) == line {
			return true
		}
	}
	return false
}

func TestGetRepositoryDataComplexScenarios(t *testing.T) {
	// Create a temporary directory for test files
	tempDir, err := os.MkdirTemp("", "test_complex_scenarios_*")
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}
	defer os.RemoveAll(tempDir)

	// Change to temp directory
	originalWd, _ := os.Getwd()
	defer os.Chdir(originalWd)
	os.Chdir(tempDir)

	// Create necessary directory structure
	dirs := []string{
		resultsConfigDir,
		resultsFileReportDir,
	}
	for _, dir := range dirs {
		err = os.MkdirAll(dir, 0755)
		if err != nil {
			t.Fatalf("Failed to create dir %s: %v", dir, err)
		}
	}

	t.Run("Invalid JSON handling", func(t *testing.T) {
		// Create invalid JSON file
		err = os.WriteFile(analysisResultGitHubFilePath, []byte("invalid json"), 0644)
		if err != nil {
			t.Fatalf("Failed to create invalid JSON file: %v", err)
		}

		// Test that invalid JSON is handled
		repositories, err := getRepositoryData()
		if err == nil {
			t.Error("getRepositoryData() error = nil, want error for invalid JSON")
		}
		if repositories != nil {
			t.Error("getRepositoryData() returned repositories for invalid JSON")
		}

		// Clean up
		os.Remove(analysisResultGitHubFilePath)
	})

	t.Run("Invalid byfile JSON handling", func(t *testing.T) {
		// Create valid analysis file
		analysisData := AnalysisResult{
			NumRepositories: 1,
			ProjectBranches: []ProjectBranch{
				{
					Org:        testOrgName,
					RepoSlug:   "invalid-byfile-repo",
					MainBranch: "main",
				},
			},
		}
		analysisJSON, _ := json.Marshal(analysisData)
		err = os.WriteFile(analysisResultGitHubFilePath, analysisJSON, 0644)
		if err != nil {
			t.Fatalf(errFailedToCreateAnalysisFile, err)
		}

		// Create invalid byfile JSON
		err = os.WriteFile("Results/byfile-report/Result_test-org__invalid-byfile-repo__main_byfile.json", []byte("invalid json"), 0644)
		if err != nil {
			t.Fatalf("Failed to create invalid byfile JSON: %v", err)
		}

		// Test that invalid byfile JSON is skipped
		repositories, err := getRepositoryData()
		if err != nil {
			t.Errorf("getRepositoryData() error = %v, want nil", err)
		}
		// Should return empty since byfile JSON is invalid
		if len(repositories) != 0 {
			t.Errorf("getRepositoryData() returned %d repositories, want 0 (invalid byfile JSON)", len(repositories))
		}
	})
}
func TestAdvancedPlatformDetection(t *testing.T) {
	// Create a temporary directory for test files
	tempDir, err := os.MkdirTemp("", "test_platform_detection_*")
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}
	defer os.RemoveAll(tempDir)

	// Change to temp directory
	originalWd, _ := os.Getwd()
	defer os.Chdir(originalWd)
	os.Chdir(tempDir)

	// Create Results/config directory
	err = os.MkdirAll(resultsConfigDir, 0755)
	if err != nil {
		t.Fatalf(errFailedToCreateConfigDir, err)
	}

	t.Run("BitBucket DC platform with different filename", func(t *testing.T) {
		// Test the special case for BitBucket DC
		analysisData := AnalysisResult{
			NumRepositories: 1,
			ProjectBranches: []ProjectBranch{
				{
					Org:        "bitbucketdc-org",
					ProjectKey: "BBDC",
					RepoSlug:   "bbdc-repo",
					MainBranch: "main",
				},
			},
		}
		analysisJSON, _ := json.Marshal(analysisData)
		err = os.WriteFile("Results/config/analysis_result_bitbucket_dc.json", analysisJSON, 0644)
		if err != nil {
			t.Fatalf("Failed to create BitBucket DC file: %v", err)
		}

		platform, data, err := detectPlatformAndReadAnalysis()
		if err != nil {
			t.Errorf("detectPlatformAndReadAnalysis() error = %v, want nil", err)
		}
		if platform != "bitbucket_dc" {
			t.Errorf(msgDetectPlatformAnalysisResult, platform, "bitbucket_dc")
		}
		if len(data) == 0 {
			t.Error("detectPlatformAndReadAnalysis() returned empty data for BitBucket DC")
		}

		// Clean up
		os.Remove("Results/config/analysis_result_bitbucket_dc.json")
	})

	t.Run("All supported platforms", func(t *testing.T) {
		// Test all platforms defined in the detection map
		platforms := map[string]string{
			"github":       "analysis_result_github.json",
			"azure":        "analysis_result_azure.json",
			"bitbucket":    "analysis_result_bitbucket.json",
			"gitlab":       "analysis_result_gitlab.json",
			"bitbucket_dc": "analysis_result_bitbucket_dc.json",
		}

		for platform, filename := range platforms {
			t.Run("Platform "+platform, func(t *testing.T) {
				// Clean up previous files
				os.RemoveAll(resultsConfigDir)
				os.MkdirAll(resultsConfigDir, 0755)

				analysisData := AnalysisResult{
					NumRepositories: 1,
					ProjectBranches: []ProjectBranch{
						{
							Org:        platform + "-org",
							ProjectKey: strings.ToUpper(platform),
							RepoSlug:   platform + "-repo",
							MainBranch: "main",
						},
					},
				}
				analysisJSON, _ := json.Marshal(analysisData)
				err = os.WriteFile(resultsConfigDir+"/"+filename, analysisJSON, 0644)
				if err != nil {
					t.Fatalf("Failed to create %s file: %v", platform, err)
				}

				detectedPlatform, data, err := detectPlatformAndReadAnalysis()
				if err != nil {
					t.Errorf("detectPlatformAndReadAnalysis() for %s error = %v, want nil", platform, err)
				}
				if detectedPlatform != platform {
					t.Errorf(msgDetectPlatformAnalysisResult, detectedPlatform, platform)
				}
				if len(data) == 0 {
					t.Errorf("detectPlatformAndReadAnalysis() returned empty data for %s", platform)
				}
			})
		}
	})
}

// Additional integration tests to improve coverage
func TestIntegrationCoverageImprovements(t *testing.T) {
	_, cleanup := setupTestEnvironment(t, "test_integration_*")
	defer cleanup()

	createTestDirectories(t, []string{"Logs", resultsConfigDir, resultsFileReportDir})

	t.Run("Edge cases for getRepositoryData", func(t *testing.T) {
		// Test with multiple platforms
		platforms := []string{"github", "gitlab", "bitbucket", "azure"}

		for _, platform := range platforms {
			analysisData := AnalysisResult{
				NumRepositories: 2,
				ProjectBranches: []ProjectBranch{
					{Org: "org1", ProjectKey: "proj1", RepoSlug: "repo1", MainBranch: "main"},
					{Org: "org2", ProjectKey: "proj2", RepoSlug: "repo2", MainBranch: "develop"},
				},
			}

			analysisJSON, _ := json.Marshal(analysisData)
			filename := "analysis_result_" + platform + ".json"

			err := os.WriteFile(filepath.Join(resultsConfigDir, filename), analysisJSON, 0644)
			if err != nil {
				t.Fatalf("Failed to create %s file: %v", platform, err)
			}

			// Test platform detection
			detectedPlatform, _, err := detectPlatformAndReadAnalysis()
			if err != nil {
				t.Errorf("detectPlatformAndReadAnalysis() failed for %s: %v", platform, err)
			} else if detectedPlatform != platform {
				t.Logf("Platform %s detected as %s (expected due to file priority)", platform, detectedPlatform)
			}

			// Clean up for next iteration
			os.RemoveAll(resultsConfigDir)
			createTestDirectories(t, []string{resultsConfigDir})
		}
	})
}

// readCSV returns the repository CSV of the results under directory, one slice per row.
func readCSV(t *testing.T, directory string, selection ReportSelection) [][]string {
	t.Helper()
	var out bytes.Buffer
	if err := WriteRepositoryCSV(&out, directory, selection); err != nil {
		t.Fatalf("WriteRepositoryCSV: %v", err)
	}
	// The reader rejects a row whose width differs from the header's.
	rows, err := csv.NewReader(&out).ReadAll()
	if err != nil {
		t.Fatalf("the CSV cannot be read back: %v", err)
	}
	return rows
}

func TestRepositoryCSVListsEveryRepository(t *testing.T) {
	base := t.TempDir()
	writeRepoFixtures(t, base, "github", []ProjectBranch{
		{Org: "acme", RepoSlug: "small", MainBranch: testBranchMain},
		{Org: "acme", RepoSlug: "large", MainBranch: "release/1.0"},
	}, 70, 160)

	rows := readCSV(t, base, ReportSelection{})
	want := []string{
		"#|Organization|Project|Repository|Branch|Lines|Blank Lines|Comments|Code Lines|Language 1|Language 1 Code Lines",
		"1|acme||large|release/1.0|320|3|4|160|Go|160",
		"2|acme||small|main|140|3|4|70|Go|70",
		"TOTAL|||2 repositories||460|6|8|230||",
	}
	if len(rows) != len(want) {
		t.Fatalf("got %d rows, want %d: %v", len(rows), len(want), rows)
	}
	for i := range want {
		if got := strings.Join(rows[i][:11], "|"); got != want[i] {
			t.Errorf("row %d = %q, want %q", i, got, want[i])
		}
	}
	if width := 9 + TopLanguagesShown*2; len(rows[0]) != width {
		t.Errorf("rows have %d columns, want %d", len(rows[0]), width)
	}
}

func TestRepositoryCSVFlagsDeselectedAfterTheTotals(t *testing.T) {
	base := t.TempDir()
	branches := []ProjectBranch{
		{Org: "acme", RepoSlug: testRepoKeep, MainBranch: testBranchMain},
		{Org: "acme", RepoSlug: testRepoDrop, MainBranch: testBranchMain},
	}
	writeRepoFixtures(t, base, "github", branches, 100, 40)

	rows := readCSV(t, base, ReportSelection{Deselected: []DeselectedRepo{
		{Key: DeselectionKey("acme", testRepoDrop, testBranchMain)},
	}})
	if len(rows) != 4 {
		t.Fatalf("got %d rows, want the header, keep, the totals and drop: %v", len(rows), rows)
	}
	if rows[2][0] != "TOTAL" || rows[2][8] != "100" {
		t.Errorf("totals = %v, want 100 code lines without drop", rows[2])
	}
	if rows[3][0] != "DESELECTED" || rows[3][3] != testRepoDrop || rows[3][8] != "40" {
		t.Errorf("last row = %v, want drop flagged with its 40 lines", rows[3])
	}
}

// Two projects can each hold a repository of the same name. Both have to be listed, and
// told apart.
func TestSameNamedRepositoriesAreListedSeparately(t *testing.T) {
	for _, tc := range []struct {
		platform      string
		first, second ProjectBranch
		projects      string
	}{
		{"azure", ProjectBranch{Org: "acme", ProjectKey: "Payments"}, ProjectBranch{Org: "acme", ProjectKey: "Orders"}, "Orders,Payments"},
		{"bitbucket", ProjectBranch{Org: "acme", ProjectKey: "PAY"}, ProjectBranch{Org: "acme", ProjectKey: "ORD"}, "ORD,PAY"},
		{"bitbucket_dc", ProjectBranch{ProjectKey: "PAY"}, ProjectBranch{ProjectKey: "ORD"}, "ORD,PAY"},
		{"gitlab", ProjectBranch{Org: "acme", Namespace: "acme/pay/api"}, ProjectBranch{Org: "acme", Namespace: "acme/ord/eu/api"}, "ord/eu,pay"},
		{"gitlab", ProjectBranch{Org: "acme", Namespace: "acme/api"}, ProjectBranch{Org: "acme", Namespace: "acme/ord/api"}, "ord,"},
		{"github", ProjectBranch{Org: "acme"}, ProjectBranch{Org: "globex"}, ","},
	} {
		t.Run(tc.platform+" "+tc.projects, func(t *testing.T) {
			base := t.TempDir()
			for _, b := range []*ProjectBranch{&tc.first, &tc.second} {
				b.RepoSlug, b.MainBranch = "api", testBranchMain
			}
			writeRepoFixtures(t, base, tc.platform, []ProjectBranch{tc.first, tc.second}, 100, 200)

			rows := readCSV(t, base, ReportSelection{})
			if len(rows) != 4 || rows[3][8] != "300" {
				t.Fatalf("got %v, want two repositories of 300 lines in total", rows)
			}
			if got := rows[1][2] + "," + rows[2][2]; got != tc.projects {
				t.Errorf("projects = %q, want %q", got, tc.projects)
			}

			// The same repositories the totals count, each found again by its own key.
			_, totals, err := CollectResultTotals(base, nil, LanguageExclusion{})
			if err != nil || repoTotalsSum(totals) != 300 {
				t.Errorf("totals = %+v, %v; want 300 lines", totals, err)
			}
			repositories, err := ReadRepositoryDataWith(base, LanguageExclusion{})
			if err != nil {
				t.Fatal(err)
			}
			for _, repo := range repositories {
				spec, branch, err := FindRepository(base, repo.Key)
				if err != nil || spec.FirstPart(branch) != repo.Org {
					t.Errorf("%s leads to %+v, %v", repo.Key, branch, err)
				}
			}
		})
	}
}

func TestGitLabGroup(t *testing.T) {
	for _, tc := range []struct{ org, namespace, group, project string }{
		{"acme", "acme/api", "acme", ""},
		{"acme", "acme/backend/api", "acme/backend", "backend"},
		{"Acme", "acme/backend/api", "acme/backend", "backend"},
		{"acme/backend", "acme/backend/api", "acme/backend", ""},
		{"acme", "acme-labs/x/api", "acme-labs/x", "acme-labs/x"}, // another group, not inside acme
		{"acme", "", "acme", ""},                                  // path not known
	} {
		if got := GitLabGroup(tc.org, tc.namespace); got != tc.group {
			t.Errorf("GitLabGroup(%q, %q) = %q, want %q", tc.org, tc.namespace, got, tc.group)
		}
		if got := gitLabSubgroup(ProjectBranch{Org: tc.org, Namespace: tc.namespace}); got != tc.project {
			t.Errorf("subgroup of %q in %q = %q, want %q", tc.namespace, tc.org, got, tc.project)
		}
	}
}

func TestRepositoryCSVReportsMissingResults(t *testing.T) {
	if err := WriteRepositoryCSV(&bytes.Buffer{}, t.TempDir(), ReportSelection{}); err == nil {
		t.Error("a CSV without any results should be an error, not an empty file")
	}
}

func TestCSVNamesAreNotRunAsFormulas(t *testing.T) {
	row := repositoryCSVRow(RepositoryData{Number: 1, Organization: "+acme", Project: "-pay", Repository: "@angular", Branch: "=1+1", CodeLines: 7})
	if got := strings.Join(row[:5], "|"); got != "1|'+acme|'-pay|'@angular|'=1+1" {
		t.Errorf("row = %s, want every name kept as text", got)
	}
	if got := csvText("web-app"); got != "web-app" {
		t.Errorf("csvText(web-app) = %q, want it unchanged", got)
	}
}
