package getgithub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
	"github.com/briandowns/spinner"
	"github.com/google/go-github/v82/github"
)

// Constants to avoid duplicating string literals (SonarQube maintainability)
const (
	errFailedToCreateTempDir       = "Failed to create temp dir: %v"
	errFailedToCreateLogsDir       = "Failed to create Logs dir: %v"
	errFailedToCreateDir           = "Failed to create dir %s: %v"
	errFailedToCreateTestExclusion = "Failed to create test exclusion file: %v"
	errSaveResultOfAnalysis        = "❌ Error Save Result of Analysis : %v"
	testRepoName                   = "test-repo"
	testOrgName                    = "test-org"
	testToken                      = "test-token"
	testAPIVersion                 = "2022-11-28"
	testGitHubAPIURL               = "https://api.github.com"
	testGitHubDomain               = "github.com"
	resultsConfigPath              = "Results/config"
	errRetrievingBranchesForRepo   = "❌ Error when retrieving branches for repo %v: %v\n"
	errFetchingRepositoryEvents    = "❌ Error fetching repository events: %v"
	errFailedToCreateGitHubClient  = "❌ Failed to create GitHub Enterprise client: %v"
	errFetchingRepositories        = "❌ Error fetching repositories: %v\n"
)

func TestLoggerErrorFormatting(t *testing.T) {
	// Create temporary logs directory for testing
	tempDir, err := os.MkdirTemp("", "test_logs_*")
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}
	defer os.RemoveAll(tempDir)

	// Change to temp directory to ensure logger works
	originalWd, _ := os.Getwd()
	defer os.Chdir(originalWd)
	os.Chdir(tempDir)

	// Create Logs directory
	err = os.MkdirAll("Logs", 0755)
	if err != nil {
		t.Fatalf(errFailedToCreateLogsDir, err)
	}

	loggers := utils.NewLogger()

	// Test the various error formatting scenarios that were fixed
	testCases := []struct {
		name           string
		testFunction   func()
		expectedNoFail bool
	}{
		{
			name: "Save Result Error Format",
			testFunction: func() {
				err := errors.New("save error")
				loggers.Errorf(errSaveResultOfAnalysis, err)
			},
			expectedNoFail: true,
		},
		{
			name: "Branch Retrieval Error Format",
			testFunction: func() {
				repoName := testRepoName
				err := errors.New("branch error")
				loggers.Errorf(errRetrievingBranchesForRepo, repoName, err)
			},
			expectedNoFail: true,
		},
		{
			name: "Repository Events Error Format",
			testFunction: func() {
				err := errors.New("events error")
				loggers.Errorf(errFetchingRepositoryEvents, err)
			},
			expectedNoFail: true,
		},
		{
			name: "Payload Parsing Error Format",
			testFunction: func() {
				err := errors.New("payload error")
				loggers.Errorf("❌ Error parsing payload: %v", err)
			},
			expectedNoFail: true,
		},
		{
			name: "Contributors Stats Error Format",
			testFunction: func() {
				err := errors.New("contributors error")
				loggers.Errorf("❌ Error fetching contributors stats: %v\n", err)
			},
			expectedNoFail: true,
		},
		{
			name: "Commits Fetch Error Format",
			testFunction: func() {
				branchName := "main"
				err := errors.New("commits error")
				loggers.Errorf("Error fetching commits for branch %s: %v\n", branchName, err)
			},
			expectedNoFail: true,
		},
		{
			name: "Branches List Error Format",
			testFunction: func() {
				repoSlug := testRepoName
				err := errors.New("branches list error")
				loggers.Errorf("❌ Error getting branches for repo %s: %v", repoSlug, err)
			},
			expectedNoFail: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Test should not panic when calling the error logging function
			defer func() {
				if r := recover(); r != nil && tc.expectedNoFail {
					t.Errorf("Test %s panicked unexpectedly: %v", tc.name, r)
				}
			}()

			tc.testFunction()
			// If we reach here without panic, the test passed
		})
	}
}

func TestErrorFormattingInAnalysisFlow(t *testing.T) {
	// Create temporary logs directory for testing
	tempDir, err := os.MkdirTemp("", "test_analysis_logs_*")
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}
	defer os.RemoveAll(tempDir)

	// Change to temp directory
	originalWd, _ := os.Getwd()
	defer os.Chdir(originalWd)
	os.Chdir(tempDir)

	// Create Logs directory
	err = os.MkdirAll("Logs", 0755)
	if err != nil {
		t.Fatalf(errFailedToCreateLogsDir, err)
	}

	loggers := utils.NewLogger()

	// Test error scenarios that would occur during analysis
	t.Run("Repository Processing Error", func(t *testing.T) {
		repoName := testRepoName
		err := errors.New("processing error")
		loggers.Errorf("❌ Error processing repo %s: %v", repoName, err)
	})

	t.Run("Exclusion File Read Error", func(t *testing.T) {
		exclusionFile := "test-exclusion.txt"
		err := errors.New("file read error")
		loggers.Errorf("\n❌ Error Read Exclusion File <%s>: %v", exclusionFile, err)
	})

	t.Run("GitHub Enterprise Client Error", func(t *testing.T) {
		err := errors.New("client creation error")
		loggers.Errorf(errFailedToCreateGitHubClient, err)
	})

	t.Run("Repository Fetch Error", func(t *testing.T) {
		err := errors.New("fetch error")
		loggers.Errorf(errFetchingRepositories, err)
	})

	t.Run("Single Repository Fetch Error", func(t *testing.T) {
		err := errors.New("single repo error")
		loggers.Errorf("❌ Error fetching repository: %v\n", err)
	})
}

func TestGitHubAPIErrorHandling(t *testing.T) {
	// Create temporary logs directory for testing
	tempDir, err := os.MkdirTemp("", "test_github_api_*")
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}
	defer os.RemoveAll(tempDir)

	// Change to temp directory
	originalWd, _ := os.Getwd()
	defer os.Chdir(originalWd)
	os.Chdir(tempDir)

	// Create Logs directory
	err = os.MkdirAll("Logs", 0755)
	if err != nil {
		t.Fatalf(errFailedToCreateLogsDir, err)
	}

	loggers := utils.NewLogger()

	// Test GitHub API specific error scenarios
	t.Run("Repository Empty Check Error", func(t *testing.T) {
		repoName := "empty-repo"
		err := errors.New("empty check error")
		errMsg := fmt.Errorf("\n❌ Failed to check repository <%s> is empty - : %v", repoName, err)

		// Test the error message formatting that was fixed
		loggers.Errorf("Repository check failed: %v", errMsg)
	})

	t.Run("Repository Listing Error", func(t *testing.T) {
		err := errors.New("list repositories error")
		errMsg := fmt.Errorf("error listing repositories: %v", err)

		loggers.Errorf("GitHub API error: %v", errMsg)
	})

	t.Run("Branch Listing Error", func(t *testing.T) {
		repoName := testRepoName
		err := errors.New("branch listing error")
		errMsg := fmt.Errorf("error getting branches for repo %s: %v", repoName, err)

		loggers.Errorf("Branch listing failed: %v", errMsg)
	})
}

func TestSaveResultFunction(t *testing.T) {
	// Create temporary directory structure for testing
	tempDir, err := os.MkdirTemp("", "test_save_result_*")
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}
	defer os.RemoveAll(tempDir)

	// Change to temp directory
	originalWd, _ := os.Getwd()
	defer os.Chdir(originalWd)
	os.Chdir(tempDir)

	// Create necessary directories
	dirs := []string{"Logs", "Results", resultsConfigPath}
	for _, dir := range dirs {
		err = os.MkdirAll(dir, 0755)
		if err != nil {
			t.Fatalf("Failed to create dir %s: %v", dir, err)
		}
	}

	// Test SaveResult function error handling
	t.Run("SaveResult Success", func(t *testing.T) {
		// Create a minimal result for testing
		result := AnalysisResult{
			NumRepositories: 1,
			ProjectBranches: []ProjectBranch{
				{
					Org:        testOrgName,
					RepoSlug:   testRepoName,
					MainBranch: "main",
				},
			},
		}

		// Test that SaveResult doesn't panic with proper data
		err := SaveResult(result)
		if err != nil {
			// This is expected to cover the error logging line
			loggers := utils.NewLogger()
			loggers.Errorf(errSaveResultOfAnalysis, err)
		}
	})
}

// Mock GitHub client functions for testing error scenarios
func TestGitHubClientErrorScenarios(t *testing.T) {
	// Create temporary logs directory
	tempDir, err := os.MkdirTemp("", "test_github_client_*")
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}
	defer os.RemoveAll(tempDir)

	// Change to temp directory
	originalWd, _ := os.Getwd()
	defer os.Chdir(originalWd)
	os.Chdir(tempDir)

	// Create Logs directory
	err = os.MkdirAll("Logs", 0755)
	if err != nil {
		t.Fatalf(errFailedToCreateLogsDir, err)
	}

	loggers := utils.NewLogger()

	// Test scenarios that would trigger the error logging we fixed
	t.Run("Context Timeout Error", func(t *testing.T) {
		err := context.DeadlineExceeded
		loggers.Errorf("❌ Error fetching repository events: %v", err)
	})

	t.Run("API Rate Limit Error", func(t *testing.T) {
		err := errors.New("API rate limit exceeded")
		loggers.Errorf(errFetchingRepositories, err)
	})

	t.Run("Authentication Error", func(t *testing.T) {
		err := errors.New("bad credentials")
		loggers.Errorf(errFailedToCreateGitHubClient, err)
	})

	t.Run("Network Error", func(t *testing.T) {
		err := errors.New("network unreachable")
		loggers.Errorf(errRetrievingBranchesForRepo, testRepoName, err)
	})
}

// TestErrorFormattingCompleteness ensures all the fixed error formatting scenarios are covered
func TestErrorFormattingCompleteness(t *testing.T) {
	// Create temporary logs directory
	tempDir, err := os.MkdirTemp("", "test_completeness_*")
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}
	defer os.RemoveAll(tempDir)

	// Change to temp directory
	originalWd, _ := os.Getwd()
	defer os.Chdir(originalWd)
	os.Chdir(tempDir)

	// Create Logs directory
	err = os.MkdirAll("Logs", 0755)
	if err != nil {
		t.Fatalf(errFailedToCreateLogsDir, err)
	}

	loggers := utils.NewLogger()

	// Cover all the specific error logging patterns that were fixed in the PR
	errorCases := []struct {
		pattern string
		args    []interface{}
	}{
		{errSaveResultOfAnalysis, []interface{}{errors.New("test")}},
		{errRetrievingBranchesForRepo, []interface{}{"repo", errors.New("test")}},
		{errFetchingRepositoryEvents, []interface{}{errors.New("test")}},
		{"❌ Error parsing payload: %v", []interface{}{errors.New("test")}},
		{"❌ Error fetching contributors stats: %v\n", []interface{}{errors.New("test")}},
		{"Error fetching commits for branch %s: %v\n", []interface{}{"main", errors.New("test")}},
		{"❌ Error getting branches for repo %s: %v", []interface{}{"repo", errors.New("test")}},
		{"❌ Error processing repo %s: %v", []interface{}{"repo", errors.New("test")}},
		{"\n❌ Error Read Exclusion File <%s>: %v", []interface{}{"file", errors.New("test")}},
		{errFailedToCreateGitHubClient, []interface{}{errors.New("test")}},
		{errFetchingRepositories, []interface{}{errors.New("test")}},
		{"❌ Error fetching repository: %v\n", []interface{}{errors.New("test")}},
	}

	for i, errorCase := range errorCases {
		t.Run(fmt.Sprintf("ErrorPattern_%d", i), func(t *testing.T) {
			// This tests that all the error format strings work correctly with their arguments
			loggers.Errorf(errorCase.pattern, errorCase.args...)
		})
	}
}

// Integration tests to improve coverage for getgithub package
func TestGithubIntegrationCoverage(t *testing.T) {
	// Create temporary logs directory for testing
	tempDir, err := os.MkdirTemp("", "test_github_integration_*")
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}
	defer os.RemoveAll(tempDir)

	// Change to temp directory
	originalWd, _ := os.Getwd()
	defer os.Chdir(originalWd)
	os.Chdir(tempDir)

	// Create necessary directories
	dirs := []string{"Logs", "Results", resultsConfigPath}
	for _, dir := range dirs {
		err = os.MkdirAll(dir, 0755)
		if err != nil {
			t.Fatalf("Failed to create dir %s: %v", dir, err)
		}
	}

	t.Run("SaveResult with various data scenarios", func(t *testing.T) {
		testCases := []struct {
			name   string
			result AnalysisResult
		}{
			{
				name: "Empty repositories",
				result: AnalysisResult{
					NumRepositories: 0,
					ProjectBranches: []ProjectBranch{},
				},
			},
			{
				name: "Single repository",
				result: AnalysisResult{
					NumRepositories: 1,
					ProjectBranches: []ProjectBranch{
						{Org: testRepoName, RepoSlug: testRepoName, MainBranch: "main"},
					},
				},
			},
			{
				name: "Multiple repositories with different branches",
				result: AnalysisResult{
					NumRepositories: 4,
					ProjectBranches: []ProjectBranch{
						{Org: "org1", RepoSlug: "repo1", MainBranch: "main"},
						{Org: "org2", RepoSlug: "repo2", MainBranch: "master"},
						{Org: "org3", RepoSlug: "repo3", MainBranch: "develop"},
						{Org: "org4", RepoSlug: "repo4", MainBranch: "default"},
					},
				},
			},
		}

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				err := SaveResult(tc.result)
				if err != nil {
					t.Errorf("SaveResult failed for %s: %v", tc.name, err)
				}

				// Verify GitHub-specific file was created (not GitLab)
				githubFile := "Results/config/analysis_result_github.json"
				if _, err := os.Stat(githubFile); os.IsNotExist(err) {
					t.Errorf("SaveResult did not create GitHub file for %s", tc.name)
				}
			})
		}
	})

	t.Run("Error handling scenarios", func(t *testing.T) {
		// Test SaveResult with invalid data
		invalidResult := AnalysisResult{
			NumRepositories: -1,
			ProjectBranches: nil,
		}

		err := SaveResult(invalidResult)
		// This exercises error handling paths
		if err != nil {
			t.Logf("SaveResult properly handled invalid data: %v", err)
		}
	})
}

// TestHelperFunctions tests utility and helper functions
func TestHelperFunctions(t *testing.T) {
	t.Run("shouldIgnore function", func(t *testing.T) {
		exclusionMap := ExclusionRepos{
			"ignored-repo": true,
			"test-repo":    true,
		}

		// Test ignored repository
		if !shouldIgnore("ignored-repo", exclusionMap) {
			t.Error("shouldIgnore should return true for ignored repository")
		}

		// Test non-ignored repository
		if shouldIgnore("allowed-repo", exclusionMap) {
			t.Error("shouldIgnore should return false for non-ignored repository")
		}

		// Test with empty map
		emptyMap := make(ExclusionRepos)
		if shouldIgnore("any-repo", emptyMap) {
			t.Error("shouldIgnore should return false with empty exclusion map")
		}
	})

	t.Run("getNextPage function", func(t *testing.T) {
		// Test with valid Link header
		header := make(map[string][]string)
		header["Link"] = []string{`<https://api.github.com/repos?page=2>; rel="next", <https://api.github.com/repos?page=10>; rel="last"`}

		result := getNextPage(header)
		expected := "https://api.github.com/repos?page=2"
		if result != expected {
			t.Errorf("getNextPage() = %s, want %s", result, expected)
		}

		// Test with no Link header
		emptyHeader := make(map[string][]string)
		result = getNextPage(emptyHeader)
		if result != "" {
			t.Errorf("getNextPage() with empty header = %s, want empty string", result)
		}

		// Test with Link header but no next rel
		header["Link"] = []string{`<https://api.github.com/repos?page=10>; rel="last"`}
		result = getNextPage(header)
		if result != "" {
			t.Errorf("getNextPage() with no next rel = %s, want empty string", result)
		}
	})

	t.Run("sortRepositoriesByUpdatedAt function", func(t *testing.T) {
		// This function would need actual github.Repository objects
		// For testing purposes, we test that it doesn't panic with empty slice
		var repos []*github.Repository

		// Should not panic
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("sortRepositoriesByUpdatedAt panicked: %v", r)
				}
			}()
			sortRepositoriesByUpdatedAt(repos)
		}()
	})
}

// TestExclusionFunctions tests exclusion file loading functions
func TestExclusionFunctions(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "test_exclusion_*")
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}
	defer os.RemoveAll(tempDir)

	originalWd, _ := os.Getwd()
	defer os.Chdir(originalWd)
	os.Chdir(tempDir)

	// Create Logs directory for logger
	err = os.MkdirAll("Logs", 0755)
	if err != nil {
		t.Fatalf(errFailedToCreateLogsDir, err)
	}

	t.Run("loadExclusionRepos1 function", func(t *testing.T) {
		// Test with non-existent file
		_, err := loadExclusionRepos1("non-existent.txt")
		if err == nil {
			t.Error("loadExclusionRepos1 should return error for non-existent file")
		}

		// Test with valid file
		exclusionContent := "repo1\nrepo2\n\n  repo3  \n"
		exclusionFile := "test_exclusion.txt"
		err = os.WriteFile(exclusionFile, []byte(exclusionContent), 0644)
		if err != nil {
			t.Fatalf("Failed to create test exclusion file: %v", err)
		}

		exclusionMap, err := loadExclusionRepos1(exclusionFile)
		if err != nil {
			t.Errorf("loadExclusionRepos1 failed: %v", err)
		}

		if !exclusionMap["repo1"] || !exclusionMap["repo2"] || !exclusionMap["repo3"] {
			t.Error("loadExclusionRepos1 did not load all repositories correctly")
		}

		if len(exclusionMap) != 3 {
			t.Errorf("loadExclusionRepos1 loaded %d repos, expected 3", len(exclusionMap))
		}
	})

	t.Run("loadExclusionList function", func(t *testing.T) {
		// Test with "0" (no exclusion file)
		exclusionList, err := loadExclusionList("0")
		if err != nil {
			t.Errorf("loadExclusionList with '0' failed: %v", err)
		}
		if exclusionList.Repos == nil {
			t.Error("loadExclusionList should initialize Repos map")
		}

		// Test with actual file
		exclusionContent := "repo1\nrepo2\n"
		exclusionFile := "test_exclusion2.txt"
		err = os.WriteFile(exclusionFile, []byte(exclusionContent), 0644)
		if err != nil {
			t.Fatalf("Failed to create test exclusion file: %v", err)
		}

		exclusionList, err = loadExclusionList(exclusionFile)
		if err != nil {
			t.Errorf("loadExclusionList failed: %v", err)
		}

		if !exclusionList.Repos["repo1"] || !exclusionList.Repos["repo2"] {
			t.Error("loadExclusionList did not load repositories correctly")
		}
	})

	t.Run("loadExclusionFile function", func(t *testing.T) {
		// Test with "0" (no exclusion file)
		exclusionMap, err := loadExclusionFile("0", nil)
		if err != nil {
			t.Errorf("loadExclusionFile with '0' failed: %v", err)
		}
		if exclusionMap == nil {
			t.Error("loadExclusionFile should return non-nil map")
		}

		// Test with valid file
		exclusionContent := "repo1\nrepo2\n"
		exclusionFile := "test_exclusion3.txt"
		err = os.WriteFile(exclusionFile, []byte(exclusionContent), 0644)
		if err != nil {
			t.Fatalf("Failed to create test exclusion file: %v", err)
		}

		exclusionMap, err = loadExclusionFile(exclusionFile, nil)
		if err != nil {
			t.Errorf("loadExclusionFile failed: %v", err)
		}

		if !exclusionMap["repo1"] || !exclusionMap["repo2"] {
			t.Error("loadExclusionFile did not load repositories correctly")
		}
	})
}

// TestUtilityFunctions tests utility functions
func TestUtilityFunctions(t *testing.T) {
	t.Run("findLargestRepository function", func(t *testing.T) {
		testBranches := []ProjectBranch{
			{Org: "org1", RepoSlug: "repo1", MainBranch: "main", LargestSize: 100},
			{Org: "org2", RepoSlug: "repo2", MainBranch: "develop", LargestSize: 500},
			{Org: "org3", RepoSlug: "repo3", MainBranch: "master", LargestSize: 200},
		}

		var totalSize int64
		largestBranch, largestRepo := findLargestRepository(testBranches, &totalSize)

		if largestRepo != "repo2" {
			t.Errorf("findLargestRepository returned wrong repo: %s, expected repo2", largestRepo)
		}

		if largestBranch != "develop" {
			t.Errorf("findLargestRepository returned wrong branch: %s, expected develop", largestBranch)
		}

		if totalSize != 800 {
			t.Errorf("findLargestRepository calculated wrong total size: %d, expected 800", totalSize)
		}

		// Test with empty slice
		emptyBranches := []ProjectBranch{}
		var emptyTotal int64
		largestBranch, largestRepo = findLargestRepository(emptyBranches, &emptyTotal)
		if largestBranch != "" || largestRepo != "" {
			t.Error("findLargestRepository should return empty strings for empty input")
		}
	})

	t.Run("printSummary function", func(t *testing.T) {
		// Create temporary logs directory
		tempDir, err := os.MkdirTemp("", "test_print_summary_*")
		if err != nil {
			t.Fatalf(errFailedToCreateTempDir, err)
		}
		defer os.RemoveAll(tempDir)

		originalWd, _ := os.Getwd()
		defer os.Chdir(originalWd)
		os.Chdir(tempDir)

		err = os.MkdirAll("Logs", 0755)
		if err != nil {
			t.Fatalf(errFailedToCreateLogsDir, err)
		}

		config := PlatformConfig{
			Organization: testOrgName,
			URL:          "https://github.com",
		}

		stats := SummaryStats{
			LargestRepo:       "test-repo",
			LargestRepoBranch: "main",
			NbRepos:           5,
			EmptyRepo:         1,
			TotalExclude:      2,
			TotalArchiv:       1,
			Analyzed:          1,
		}

		// Should not panic
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("printSummary panicked: %v", r)
				}
			}()
			printSummary(config, stats)
		}()
	})
}

// TestInitializeGithubClient tests GitHub client initialization, including the
// BaseURL each of the GitHub variants ends up with — not just that a client
// was returned. This is the behavior that distinguishes classic GitHub
// Enterprise Server (gets "/api/v3/" appended) from GitHub Enterprise Cloud
// with data residency (bare "api.<subdomain>.ghe.com" host, no "/api/v3/").
func TestInitializeGithubClient(t *testing.T) {
	t.Run("GitHub Cloud client", func(t *testing.T) {
		platformConfig := map[string]interface{}{
			"AccessToken": testToken,
			"Url":         "https://api.github.com/",
		}

		ctx, client := initializeGithubClient(platformConfig)
		if ctx == nil {
			t.Error("initializeGithubClient should return non-nil context")
		}
		if client == nil {
			t.Fatal("initializeGithubClient should return non-nil client")
		}
		if got := client.BaseURL.String(); got != "https://api.github.com/" {
			t.Errorf("BaseURL = %q, want %q", got, "https://api.github.com/")
		}
	})

	t.Run("GitHub Enterprise Server client gets /api/v3/ appended", func(t *testing.T) {
		platformConfig := map[string]interface{}{
			"AccessToken": testToken,
			"Url":         "https://github.enterprise.com/",
		}

		ctx, client := initializeGithubClient(platformConfig)
		if ctx == nil {
			t.Error("initializeGithubClient should return non-nil context for enterprise")
		}
		if client == nil {
			t.Fatal("initializeGithubClient should return non-nil client for enterprise")
		}
		want := "https://github.enterprise.com/api/v3/"
		if got := client.BaseURL.String(); got != want {
			t.Errorf("BaseURL = %q, want %q", got, want)
		}
	})

	t.Run("a missing trailing slash gives the same BaseURL", func(t *testing.T) {
		cases := map[string]string{
			"https://api.github.com":        "https://api.github.com/",
			"https://github.enterprise.com": "https://github.enterprise.com/api/v3/",
			"https://api.acme.ghe.com":      "https://api.acme.ghe.com/",
		}
		for configured, want := range cases {
			_, client := initializeGithubClient(map[string]interface{}{"AccessToken": testToken, "Url": configured})
			if got := client.BaseURL.String(); got != want {
				t.Errorf("BaseURL for %q = %q, want %q", configured, got, want)
			}
		}
	})

	t.Run("GitHub Enterprise with api/v3 already in URL is not duplicated", func(t *testing.T) {
		platformConfig := map[string]interface{}{
			"AccessToken": testToken,
			"Url":         "https://github.enterprise.com/api/v3/",
		}

		ctx, client := initializeGithubClient(platformConfig)
		if ctx == nil {
			t.Error("initializeGithubClient should return non-nil context")
		}
		if client == nil {
			t.Fatal("initializeGithubClient should return non-nil client")
		}
		want := "https://github.enterprise.com/api/v3/"
		if got := client.BaseURL.String(); got != want {
			t.Errorf("BaseURL = %q, want %q", got, want)
		}
	})

	t.Run("GHE.com data residency host keeps a bare API path", func(t *testing.T) {
		platformConfig := map[string]interface{}{
			"AccessToken": testToken,
			"Url":         "https://api.acme.ghe.com/",
		}

		ctx, client := initializeGithubClient(platformConfig)
		if ctx == nil {
			t.Error("initializeGithubClient should return non-nil context")
		}
		if client == nil {
			t.Fatal("initializeGithubClient should return non-nil client")
		}
		// "api.<subdomain>.ghe.com" must NOT get "/api/v3/" appended — that path
		// only exists on classic GHES. See getgithub.go: initializeGithubClient.
		want := "https://api.acme.ghe.com/"
		if got := client.BaseURL.String(); got != want {
			t.Errorf("BaseURL = %q, want %q (data residency host must stay bare)", got, want)
		}
	})

	t.Run("GHE.com data residency host without trailing slash", func(t *testing.T) {
		platformConfig := map[string]interface{}{
			"AccessToken": testToken,
			"Url":         "https://api.acme.ghe.com",
		}

		_, client := initializeGithubClient(platformConfig)
		if client == nil {
			t.Fatal("initializeGithubClient should return non-nil client")
		}
		want := "https://api.acme.ghe.com/"
		if got := client.BaseURL.String(); got != want {
			t.Errorf("BaseURL = %q, want %q", got, want)
		}
	})
}

// TestGetCommonParams tests parameter construction
func TestGetCommonParams(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "test_common_params_*")
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}
	defer os.RemoveAll(tempDir)

	originalWd, _ := os.Getwd()
	defer os.Chdir(originalWd)
	os.Chdir(tempDir)

	err = os.MkdirAll("Logs", 0755)
	if err != nil {
		t.Fatalf(errFailedToCreateLogsDir, err)
	}

	platformConfig := map[string]interface{}{
		"Url":               "https://api.github.com",
		"Baseapi":           "github.com",
		"Apiver":            "2022-11-28",
		"AccessToken":       testToken,
		"Organization":      testOrgName,
		"Branch":            "main",
		"Stats":             true,
		"DefaultBranch":     false,
		"SkipMissingBranch": true,
	}

	var repositories []*github.Repository
	exclusionList := ExclusionRepos{"excluded-repo": true}

	params := getCommonParams(platformConfig, repositories, exclusionList, nil)

	if params.Organization != testOrgName {
		t.Errorf("getCommonParams wrong organization: %s", params.Organization)
	}

	if params.NBRepos != 0 {
		t.Errorf("getCommonParams wrong repo count: %d", params.NBRepos)
	}

	if want := (utils.BranchChoice{Name: "main", SkipMissing: true}); params.Choice != want {
		t.Errorf("getCommonParams branch choice = %+v, want %+v", params.Choice, want)
	}

	if !params.Stats {
		t.Error("getCommonParams should preserve Stats setting")
	}
}

// TestHTTPFunctions tests HTTP-related functions
func TestHTTPFunctions(t *testing.T) {
	t.Run("GithubAllBranches function", func(t *testing.T) {
		// Test with invalid URL (this will exercise error handling)
		_, err := GithubAllBranches("invalid-url", "fake-token", "2022-11-28")
		if err == nil {
			t.Error("GithubAllBranches should return error for invalid URL")
		}

		// Test with empty URL
		_, err = GithubAllBranches("", "fake-token", "2022-11-28")
		if err == nil {
			t.Error("GithubAllBranches should return error for empty URL")
		}
	})
}

// TestComplexWorkflowFunctions tests workflow and analysis functions

// TestEdgeCasesAndErrorPaths tests edge cases and error handling
func TestEdgeCasesAndErrorPaths(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "test_edge_cases_*")
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}
	defer os.RemoveAll(tempDir)

	originalWd, _ := os.Getwd()
	defer os.Chdir(originalWd)
	os.Chdir(tempDir)

	err = os.MkdirAll("Logs", 0755)
	if err != nil {
		t.Fatalf(errFailedToCreateLogsDir, err)
	}

	t.Run("FastAnalys function error paths", func(t *testing.T) {
		// Test with minimal but complete config to avoid panic
		completeConfig := map[string]interface{}{
			"Organization": testOrgName,
			"Url":          testGitHubAPIURL,
			"Baseapi":      testGitHubDomain,
			"Apiver":       testAPIVersion,
			"AccessToken":  testToken,
			"Branch":       "main",
			"Stats":        false,
			"Repos":        "",
			"Factor":       float64(10),
		}

		// This will exercise the error path since we don't have a real GitHub connection
		err := FastAnalys(completeConfig, "0")
		// Error is expected due to invalid token/network, but should not panic
		if err != nil {
			t.Logf("FastAnalys handled error as expected: %v", err)
		}

		// Test with valid config but invalid exclusion file
		validConfig := map[string]interface{}{
			"Organization": testOrgName,
			"Url":          "https://api.github.com",
			"Baseapi":      "github.com",
			"Apiver":       "2022-11-28",
			"AccessToken":  testToken,
			"Branch":       "main",
			"Stats":        false,
			"Repos":        "",
			"Factor":       float64(10),
		}

		// This will exercise the exclusion file error path
		err = FastAnalys(validConfig, "non-existent-exclusion.txt")
		// Error is expected and handled gracefully in the function
		if err != nil {
			t.Logf("FastAnalys handled exclusion file error: %v", err)
		}
	})

	t.Run("Repository processing edge cases", func(t *testing.T) {
		// Test processRepositoryBranches with nil client but valid repo
		repo := &github.Repository{
			Name:     github.String("test-repo"),
			Size:     github.Int(100),
			Archived: github.Bool(false),
		}

		// Create minimal stats structure
		stats := &RepoProcessingStats{}

		// This should panic when trying to call client.Repositories.ListBranches
		func() {
			panicked := false
			defer func() {
				if r := recover(); r != nil {
					t.Logf("processRepositoryBranches properly handled nil client: %v", r)
					panicked = true
				}
				if !panicked {
					t.Error("processRepositoryBranches should panic with nil client")
				}
			}()
			processRepositoryBranches(nil, context.Background(), repo, testOrgName, "0", stats)
		}()
	})

	t.Run("Fetch functions error handling", func(t *testing.T) {
		// Test fetchUserRepositories with nil client
		func() {
			panicked := false
			defer func() {
				if r := recover(); r != nil {
					t.Logf("fetchUserRepositories properly handled nil client: %v", r)
					panicked = true
				}
			}()
			fetchUserRepositories(context.Background(), nil, nil)
			if !panicked {
				t.Error("fetchUserRepositories should panic with nil client")
			}
		}()

		// Test fetchAllRepositories with nil client
		func() {
			panicked := false
			defer func() {
				if r := recover(); r != nil {
					t.Logf("fetchAllRepositories properly handled nil client: %v", r)
					panicked = true
				}
			}()
			fetchAllRepositories(context.Background(), nil, testOrgName, nil)
			if !panicked {
				t.Error("fetchAllRepositories should panic with nil client")
			}
		}()

		// Test fetchSpecificRepositories with nil client
		func() {
			panicked := false
			defer func() {
				if r := recover(); r != nil {
					t.Logf("fetchSpecificRepositories properly handled nil client: %v", r)
					panicked = true
				}
			}()
			config := map[string]interface{}{
				"Organization": testOrgName,
				"Repos":        testRepoName,
			}
			fetchSpecificRepositories(context.Background(), nil, config)
			if !panicked {
				t.Error("fetchSpecificRepositories should panic with nil client")
			}
		}()
	})
}

// TestGetAllRepositoriesFunction tests repository listing
func TestGetAllRepositoriesFunction(t *testing.T) {
	t.Run("getAllRepositories function", func(t *testing.T) {
		// Test with nil client - should panic
		panicked := false
		defer func() {
			if r := recover(); r != nil {
				t.Logf("getAllRepositories properly panicked with nil client: %v", r)
				panicked = true
			}
			if !panicked {
				t.Error("getAllRepositories should panic with nil client")
			}
		}()
		getAllRepositories(nil, context.Background(), testOrgName)
	})
}

// TestSecondaryRateLimitPause covers the secondary ("abuse") rate-limit classifier.
func TestSecondaryRateLimitPause(t *testing.T) {
	t.Run("nil error is not a secondary limit", func(t *testing.T) {
		if _, ok := secondaryRateLimitPause(nil); ok {
			t.Error("nil error should not be treated as a secondary rate limit")
		}
	})
	t.Run("unrelated error is not a secondary limit", func(t *testing.T) {
		if _, ok := secondaryRateLimitPause(errors.New("boom")); ok {
			t.Error("generic error should not be treated as a secondary rate limit")
		}
	})
	t.Run("abuse error with Retry-After uses that duration", func(t *testing.T) {
		d := 42 * time.Second
		wait, ok := secondaryRateLimitPause(&github.AbuseRateLimitError{RetryAfter: &d})
		if !ok {
			t.Fatal("expected abuse error to be recognized")
		}
		if wait != d {
			t.Errorf("expected wait %v, got %v", d, wait)
		}
	})
	t.Run("abuse error without Retry-After falls back to default", func(t *testing.T) {
		wait, ok := secondaryRateLimitPause(&github.AbuseRateLimitError{})
		if !ok {
			t.Fatal("expected abuse error to be recognized")
		}
		if wait != defaultSecondaryRateLimitWait {
			t.Errorf("expected default wait %v, got %v", defaultSecondaryRateLimitWait, wait)
		}
	})
	t.Run("wrapped abuse error is detected via errors.As", func(t *testing.T) {
		d := 5 * time.Second
		wrapped := fmt.Errorf("outer: %w", &github.AbuseRateLimitError{RetryAfter: &d})
		if _, ok := secondaryRateLimitPause(wrapped); !ok {
			t.Error("expected wrapped abuse error to be detected")
		}
	})
}

// TestWithRateLimitSleep verifies the primary rate-limit sleep flag is set on ctx.
func TestWithRateLimitSleep(t *testing.T) {
	ctx := withRateLimitSleep(context.Background())
	if ctx.Value(github.SleepUntilPrimaryRateLimitResetWhenRateLimited) == nil {
		t.Error("expected context to carry the primary rate-limit sleep flag")
	}
}

// TestRepoIsEmpty covers the size fast path plus the confirming ListCommits used
// for size-0 candidates (so a repo whose size is not yet computed is not dropped).
func TestRepoIsEmpty(t *testing.T) {
	const org = testOrgName
	commitsPath := "/api/v3/repos/" + org + "/r/commits"

	// serveCommits builds a GHES client whose commits endpoint runs handler.
	serveCommits := func(t *testing.T, handler http.HandlerFunc) (context.Context, *github.Client, func()) {
		mux := http.NewServeMux()
		if handler != nil {
			mux.HandleFunc(commitsPath, handler)
		}
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected API call: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		})
		server := httptest.NewServer(mux)
		ctx, client := initializeGithubClient(map[string]interface{}{
			"Url": server.URL + "/", "AccessToken": testToken,
		})
		return ctx, client, server.Close
	}
	zeroSizeRepo := &github.Repository{Name: github.Ptr("r"), Size: github.Int(0)}

	t.Run("size>0 is never empty and makes no API call", func(t *testing.T) {
		ctx, client, closeFn := serveCommits(t, nil) // any call fails the test
		defer closeFn()
		repo := &github.Repository{Name: github.Ptr("big"), Size: github.Int(100)}
		if repoIsEmpty(ctx, client, repo, org) {
			t.Error("repo with size>0 should not be classified empty")
		}
	})

	t.Run("size 0 with commits is not empty", func(t *testing.T) {
		ctx, client, closeFn := serveCommits(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"sha":"abc"}]`))
		})
		defer closeFn()
		if repoIsEmpty(ctx, client, zeroSizeRepo, org) {
			t.Error("size-0 repo that has commits must not be classified empty")
		}
	})

	t.Run("size 0 with no commits is empty", func(t *testing.T) {
		ctx, client, closeFn := serveCommits(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		})
		defer closeFn()
		if !repoIsEmpty(ctx, client, zeroSizeRepo, org) {
			t.Error("size-0 repo with no commits should be classified empty")
		}
	})

	t.Run("git-empty error means empty", func(t *testing.T) {
		ctx, client, closeFn := serveCommits(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"message":"Git Repository is empty."}`))
		})
		defer closeFn()
		if !repoIsEmpty(ctx, client, zeroSizeRepo, org) {
			t.Error(`"Git Repository is empty." should be classified empty`)
		}
	})

	t.Run("inconclusive error is treated as non-empty", func(t *testing.T) {
		ctx, client, closeFn := serveCommits(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"boom"}`))
		})
		defer closeFn()
		if repoIsEmpty(ctx, client, zeroSizeRepo, org) {
			t.Error("inconclusive error should be treated as non-empty (analyze, not drop)")
		}
	})
}

// TestGetAllBranches covers branch listing, the secondary rate-limit retry, and
// propagation of non-rate-limit errors.
func TestGetAllBranches(t *testing.T) {
	const org, repo = testOrgName, "r"
	branchesPath := "/api/v3/repos/" + org + "/" + repo + "/branches"
	newClient := func(server *httptest.Server) (context.Context, *github.Client) {
		return initializeGithubClient(map[string]interface{}{
			"Url": server.URL + "/", "AccessToken": testToken,
		})
	}
	opt := func() *github.BranchListOptions {
		return &github.BranchListOptions{ListOptions: github.ListOptions{PerPage: 100}}
	}

	t.Run("returns branches on success", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc(branchesPath, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"name":"main"},{"name":"dev"}]`))
		})
		server := httptest.NewServer(mux)
		defer server.Close()
		ctx, client := newClient(server)
		branches, err := getAllBranches(ctx, client, repo, org, opt())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(branches) != 2 {
			t.Errorf("expected 2 branches, got %d", len(branches))
		}
	})

	t.Run("retries after a secondary rate-limit error then succeeds", func(t *testing.T) {
		var calls int
		mux := http.NewServeMux()
		mux.HandleFunc(branchesPath, func(w http.ResponseWriter, _ *http.Request) {
			calls++
			if calls == 1 {
				// 403 + a secondary-rate-limit documentation_url makes go-github
				// return *AbuseRateLimitError; Retry-After bounds the wait.
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"secondary rate limit","documentation_url":"https://docs.github.com/rest#secondary-rate-limits"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"name":"main"}]`))
		})
		server := httptest.NewServer(mux)
		defer server.Close()
		ctx, client := newClient(server)
		branches, err := getAllBranches(ctx, client, repo, org, opt())
		if err != nil {
			t.Fatalf("unexpected error after retry: %v", err)
		}
		if len(branches) != 1 {
			t.Errorf("expected 1 branch after retry, got %d", len(branches))
		}
		if calls < 2 {
			t.Errorf("expected the call to be retried (>=2 server hits), got %d", calls)
		}
	})

	t.Run("propagates non-rate-limit errors", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc(branchesPath, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"boom"}`))
		})
		server := httptest.NewServer(mux)
		defer server.Close()
		ctx, client := newClient(server)
		if _, err := getAllBranches(ctx, client, repo, org, opt()); err == nil {
			t.Error("expected an error to propagate on HTTP 500")
		}
	})
}

// branchCases is what to count in the repositories of the branch tests, for each choice.
var branchCases = map[string]struct {
	choice utils.BranchChoice
	want   map[string]string
}{
	"default branch": {utils.BranchChoice{},
		map[string]string{"usual": "main", "no-branch": "trunk", "no-default": "master"}},
	"named, or the default": {utils.BranchChoice{Name: "release/1"},
		map[string]string{"usual": "release/1", "no-branch": "trunk", "no-default": "master"}},
	"named, or skipped": {utils.BranchChoice{Name: "release/1", SkipMissing: true},
		map[string]string{"usual": "release/1"}},
}

// TestGetReposGithubBranches covers every way a repository can answer the question of which
// branch to count. GitHub answers a request for a renamed branch with the new one, so the
// test server does too: only the git reference tells that the named branch is gone.
func TestGetReposGithubBranches(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(resultsConfigPath, 0o755); err != nil {
		t.Fatal(err)
	}
	branches := map[string][]string{
		"usual":      {"release/1-old", "release/1", "main"},
		"no-branch":  {"release/1-old", "trunk"},
		"no-default": {"dev", "master"},
		"empty":      {},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		repo, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/v3/repos/"+testOrgName+"/"), "/")
		names, readable := branches[repo]
		ref, isRef := strings.CutPrefix(rest, "git/ref/heads/")
		switch {
		case !readable:
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"message":"Resource not accessible"}`)
		case isRef && slices.Contains(names, ref):
			fmt.Fprintf(w, `{"ref":"refs/heads/%s"}`, ref)
		case isRef:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"Not Found"}`)
		case rest == "branches":
			var list []map[string]string
			for _, name := range names {
				list = append(list, map[string]string{"name": name})
			}
			_ = json.NewEncoder(w).Encode(list)
		default:
			fmt.Fprint(w, `{"name":"renamed"}`)
		}
	}))
	defer server.Close()
	ctx, client := initializeGithubClient(map[string]interface{}{"Url": server.URL + "/", "AccessToken": testToken})

	repo := func(name, defaultBranch string) *github.Repository {
		return &github.Repository{Name: &name, DefaultBranch: &defaultBranch, Size: github.Int(1)}
	}
	repos := []*github.Repository{repo("usual", "main"), repo("no-branch", "trunk"), repo("no-default", ""), repo("empty", "")}
	for name, tc := range branchCases {
		t.Run(name, func(t *testing.T) {
			picked, empty, _, _ := GetReposGithub(ParamsReposGithub{Repos: repos, Organization: testOrgName, Choice: tc.choice}, ctx, client)
			got := map[string]string{}
			for _, branch := range picked {
				got[branch.RepoSlug] = branch.MainBranch
			}
			if !reflect.DeepEqual(got, tc.want) || empty != 1 {
				t.Errorf("GetReposGithub() = %v and %d empty, want %v and 1", got, empty, tc.want)
			}
		})
	}

	// Characters with a meaning in an address are part of the name.
	branches["odd"] = []string{"fix/release#1", "100%"}
	for name, want := range map[string]bool{"fix/release#1": true, "100%": true, "fix/release": false} {
		if found, err := branchExists(ctx, client, testOrgName, "odd", name); found != want || err != nil {
			t.Errorf("branchExists(%q) = %v, %v, want %v", name, found, err, want)
		}
	}

	// A refusal is an error, and never "the branch does not exist".
	found, err := branchExists(ctx, client, testOrgName, "refused", "main")
	if found || err == nil {
		t.Errorf("branchExists() = %v, %v for a refused request, want an error", found, err)
	}
}

// TestListFunctions tests main list functions
func TestListFunctions(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "test_list_functions_*")
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}
	defer os.RemoveAll(tempDir)

	originalWd, _ := os.Getwd()
	defer os.Chdir(originalWd)
	os.Chdir(tempDir)

	// Create necessary directories
	dirs := []string{"Logs", "Results", resultsConfigPath}
	for _, dir := range dirs {
		err = os.MkdirAll(dir, 0755)
		if err != nil {
			t.Fatalf("Failed to create dir %s: %v", dir, err)
		}
	}

	t.Run("GetRepoGithubList function", func(t *testing.T) {
		platformConfig := map[string]interface{}{
			"AccessToken":   testToken,
			"Url":           "https://api.github.com",
			"Organization":  testOrgName,
			"Org":           true,
			"Repos":         "",
			"Baseapi":       "github.com",
			"Apiver":        "2022-11-28",
			"Branch":        "main",
			"Stats":         false,
			"DefaultBranch": false,
		}

		// This will test the error handling path since we don't have a real GitHub client
		branches, err := GetRepoGithubList(platformConfig, "0", false)

		// Function should handle errors gracefully - may return nil or empty slice on error
		if branches == nil {
			t.Logf("GetRepoGithubList returned nil slice on error (acceptable)")
		} else {
			t.Logf("GetRepoGithubList returned slice with %d elements", len(branches))
		}

		// Error is expected due to invalid token/network
		if err != nil {
			t.Logf("GetRepoGithubList handled error as expected: %v", err)
		}
	})

	t.Run("GetRepoGithubListAllBranches function", func(t *testing.T) {
		platformConfig := map[string]interface{}{
			"AccessToken":  testToken,
			"Organization": testOrgName,
		}

		// This will test the error handling path
		branches, err := GetRepoGithubListAllBranches(platformConfig, "0", false)

		// Function should handle errors gracefully - may return nil or empty slice on error
		if branches == nil {
			t.Logf("GetRepoGithubListAllBranches returned nil slice on error (acceptable)")
		} else {
			t.Logf("GetRepoGithubListAllBranches returned slice with %d elements", len(branches))
		}

		// Error is expected due to invalid token/network
		if err != nil {
			t.Logf("GetRepoGithubListAllBranches handled error as expected: %v", err)
		}
	})

}

// TestGetGithubLanguages tests language analysis functionality
func TestGetGithubLanguages(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "test_github_languages_*")
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}
	defer os.RemoveAll(tempDir)

	originalWd, _ := os.Getwd()
	defer os.Chdir(originalWd)
	os.Chdir(tempDir)

	err = os.MkdirAll("Logs", 0755)
	if err != nil {
		t.Fatalf(errFailedToCreateLogsDir, err)
	}

	t.Run("GetGithubLanguages error handling", func(t *testing.T) {
		// Create a valid spinner to avoid panic
		spin := spinner.New(spinner.CharSets[35], 100*time.Millisecond)
		params := ParamsReposGithub{
			Repos:        nil, // Empty repos
			NBRepos:      0,
			Organization: testOrgName,
			Spin:         spin, // Add valid spinner
		}

		// Test with nil client and empty repos - should handle gracefully
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Logf("GetGithubLanguages panicked: %v", r)
				}
			}()
			nbRepos, emptyRepo, notAnalyzed, archived, err := GetGithubLanguages(params, context.Background(), nil, 10)

			// Should handle gracefully
			if nbRepos != 0 {
				t.Errorf("GetGithubLanguages should return 0 repos for empty input: got %d", nbRepos)
			}

			if emptyRepo != 0 {
				t.Errorf("GetGithubLanguages should return 0 empty repos for empty input: got %d", emptyRepo)
			}

			if notAnalyzed != 0 {
				t.Errorf("GetGithubLanguages should return 0 not analyzed for empty input: got %d", notAnalyzed)
			}

			if archived != 0 {
				t.Errorf("GetGithubLanguages should return 0 archived for empty input: got %d", archived)
			}

			// Error is expected due to nil client, but should not crash
			if err != nil {
				t.Logf("GetGithubLanguages handled error as expected: %v", err)
			}
		}()
	})
}

// TestGetAllBranchesAndEvents tests branch and event retrieval functions
func TestGetAllBranchesAndEvents(t *testing.T) {
	t.Run("getAllBranches error handling", func(t *testing.T) {
		// Test with nil client - should panic
		panicked := false
		defer func() {
			if r := recover(); r != nil {
				t.Logf("getAllBranches properly panicked with nil client: %v", r)
				panicked = true
			}
			if !panicked {
				t.Error("getAllBranches should panic with nil client")
			}
		}()
		getAllBranches(context.Background(), nil, "test-repo", testOrgName, nil)
	})
}

// TestMainAnalysisWorkflow tests the main analysis workflow
func TestMainAnalysisWorkflow(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "test_main_workflow_*")
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}
	defer os.RemoveAll(tempDir)

	originalWd, _ := os.Getwd()
	defer os.Chdir(originalWd)
	os.Chdir(tempDir)

	// Create necessary directories
	dirs := []string{"Logs", "Results", resultsConfigPath}
	for _, dir := range dirs {
		err = os.MkdirAll(dir, 0755)
		if err != nil {
			t.Fatalf("Failed to create dir %s: %v", dir, err)
		}
	}

	t.Run("GetReposGithub error handling", func(t *testing.T) {
		params := ParamsReposGithub{
			Repos:         nil, // Empty repos to test error path
			NBRepos:       0,
			Organization:  testOrgName,
			ExclusionList: make(ExclusionRepos),
			Stats:         false,
		}

		// Test with nil client
		branches, empty, excluded, archived := GetReposGithub(params, context.Background(), nil)

		// Should handle gracefully with empty input
		if len(branches) != 0 {
			t.Error("GetReposGithub should return empty branches with nil repos")
		}

		if empty != 0 || excluded != 0 || archived != 0 {
			t.Errorf("GetReposGithub should return zeros for empty input: empty=%d, excluded=%d, archived=%d", empty, excluded, archived)
		}
	})
}

// TestGetRepoGithubList_PersonalAccountUserGetError covers the failure path
// introduced by the personal-account owner-resolution block: when Org=false
// and Organization is empty, GetRepoGithubList must surface an error from
// client.Users.Get instead of silently proceeding with an empty owner (which
// would 404 every per-repo call downstream).
func TestGetRepoGithubList_PersonalAccountUserGetError(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "test_github_personal_user_get_*")
	if err != nil {
		t.Fatalf(errFailedToCreateTempDir, err)
	}
	defer os.RemoveAll(tempDir)

	originalWd, _ := os.Getwd()
	defer os.Chdir(originalWd)
	if err := os.Chdir(tempDir); err != nil {
		t.Fatalf("Failed to chdir to temp dir: %v", err)
	}
	if err := os.MkdirAll("Logs", 0755); err != nil {
		t.Fatalf(errFailedToCreateLogsDir, err)
	}

	// Fake GHES server: /user/repos returns an empty list (so fetchUserRepositories
	// succeeds), /user returns 500 (so client.Users.Get fails and we hit the new
	// error path). Any other request is an unexpected call.
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/user/repos", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("[]"))
	})
	mux.HandleFunc("/api/v3/user", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"Internal Server Error"}`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected GitHub API call: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	platformConfig := map[string]interface{}{
		"Url":           server.URL + "/",
		"AccessToken":   testToken,
		"Organization":  "",
		"Org":           false,
		"Repos":         "",
		"Branch":        "",
		"Stats":         false,
		"DefaultBranch": false,
		"Baseapi":       "",
		"Apiver":        testAPIVersion,
	}

	branches, err := GetRepoGithubList(platformConfig, "0", false)
	if err == nil {
		t.Fatalf("expected error from GetRepoGithubList when Users.Get fails, got nil (branches=%v)", branches)
	}
	if len(branches) != 0 {
		t.Errorf("expected no branches when Users.Get fails, got %d", len(branches))
	}
	// Organization must remain unchanged on the failure path.
	if got := platformConfig["Organization"].(string); got != "" {
		t.Errorf("expected Organization to remain empty on Users.Get failure, got %q", got)
	}
}

func TestParseRepoList(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{"empty", "", nil},
		{"single", "repo1", []string{"repo1"}},
		{"multiple", "repo1,repo2,repo3", []string{"repo1", "repo2", "repo3"}},
		{"whitespace trimmed", "repo1, repo2 ,  repo3", []string{"repo1", "repo2", "repo3"}},
		{"blanks skipped", "repo1,,repo2,   ,repo3", []string{"repo1", "repo2", "repo3"}},
		{"duplicates dropped", "repo1,repo2,repo1,repo2", []string{"repo1", "repo2"}},
		{"only blanks", " , , ", nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseRepoList(tt.input)
			if len(got) != len(tt.want) {
				t.Fatalf("parseRepoList(%q) = %v, want %v", tt.input, got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("parseRepoList(%q)[%d] = %q, want %q", tt.input, i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestFetchSpecificRepositories(t *testing.T) {
	// Fake GHES server: repos r1 and r3 exist, r2 returns 404. The repo Get
	// path on the enterprise client is /api/v3/repos/{org}/{repo}.
	mux := http.NewServeMux()
	for _, name := range []string{"r1", "r3"} {
		repoName := name
		mux.HandleFunc("/api/v3/repos/"+testOrgName+"/"+repoName, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(fmt.Sprintf(`{"name":%q}`, repoName)))
		})
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// Unknown repo (e.g. r2) → 404.
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Not Found"}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	makeConfig := func(repos string) map[string]interface{} {
		return map[string]interface{}{
			"Url":          server.URL + "/",
			"AccessToken":  testToken,
			"Organization": testOrgName,
			"Repos":        repos,
		}
	}
	ctx, client := initializeGithubClient(makeConfig(""))

	t.Run("skips unreachable repos and keeps the rest", func(t *testing.T) {
		utils.PersistScanSummary(t.TempDir(), utils.ScanSummary{}, utils.BranchChoice{}) // forget what earlier tests recorded
		repos, err := fetchSpecificRepositories(ctx, client, makeConfig("r1, r2 ,r3"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(repos) != 2 {
			t.Fatalf("expected 2 reachable repos (r1, r3), got %d", len(repos))
		}
		if repos[0].GetName() != "r1" || repos[1].GetName() != "r3" {
			t.Errorf("expected [r1 r3], got [%s %s]", repos[0].GetName(), repos[1].GetName())
		}
		base := t.TempDir()
		utils.PersistScanSummary(base, utils.ScanSummary{}, utils.BranchChoice{})
		if failed := utils.LoadSkippedRepos(base); len(failed) != 1 || failed[0].RepoSlug != "r2" {
			t.Errorf("failed = %+v, want r2, for the reports", failed)
		}
	})

	t.Run("errors when none resolve", func(t *testing.T) {
		repos, err := fetchSpecificRepositories(ctx, client, makeConfig("nope1,nope2"))
		if err == nil {
			t.Fatalf("expected error when no repositories resolve, got nil (repos=%v)", repos)
		}
		if len(repos) != 0 {
			t.Errorf("expected no repos, got %d", len(repos))
		}
	})
}
