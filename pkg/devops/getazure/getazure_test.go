package getazure

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
	"github.com/briandowns/spinner"
	"github.com/google/uuid"
	"github.com/microsoft/azure-devops-go-api/azuredevops/core"
	"github.com/microsoft/azure-devops-go-api/azuredevops/git"
)

func strPtr(s string) *string { return &s }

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

// fakeGitClient embeds git.Client, so it satisfies the whole interface, and only answers
// the calls that list repositories and branches. Any other call panics, which is the signal
// that a test reached code it should not.
type fakeGitClient struct {
	git.Client
	repos *[]git.GitRepository
	// refused is the project whose repositories cannot be listed.
	refused string
	// branches are the branches of each repository, by ID, one slice per page.
	branches map[string][][]string
	// broken are the repositories whose branches cannot be read.
	broken map[string]error
}

func (f *fakeGitClient) GetRepositories(_ context.Context, a git.GetRepositoriesArgs) (*[]git.GitRepository, error) {
	if *a.Project == f.refused {
		return nil, errors.New("access denied")
	}
	return f.repos, nil
}

func (f *fakeGitClient) GetRefs(_ context.Context, a git.GetRefsArgs) (*git.GetRefsResponseValue, error) {
	if err := f.broken[*a.RepositoryId]; err != nil {
		return nil, err
	}
	page := 0
	if a.ContinuationToken != nil {
		page, _ = strconv.Atoi(*a.ContinuationToken)
	}
	answer := &git.GetRefsResponseValue{}
	pages := f.branches[*a.RepositoryId]
	if page < len(pages) {
		for _, name := range pages[page] {
			answer.Value = append(answer.Value, git.GitRef{Name: strPtr(REF + name)})
		}
	}
	if page+1 < len(pages) {
		answer.ContinuationToken = strconv.Itoa(page + 1)
	}
	return answer, nil
}

func quietSpinner() *spinner.Spinner {
	spin := spinner.New(spinner.CharSets[35], 100*time.Millisecond)
	spin.Writer = io.Discard
	return spin
}

// TestGetRepoAnalyseBranches runs one project through every way a repository can answer the
// question of which branch to count.
func TestGetRepoAnalyseBranches(t *testing.T) {
	size := uint64(512)
	fc := &fakeGitClient{branches: map[string][][]string{}, broken: map[string]error{}}
	var repos []git.GitRepository
	add := func(name, defaultBranch string, pages ...[]string) string {
		id := uuid.New()
		repo := git.GitRepository{Id: &id, Name: strPtr(name), Size: &size}
		if defaultBranch != "" {
			repo.DefaultBranch = strPtr(REF + defaultBranch)
		}
		repos = append(repos, repo)
		fc.branches[id.String()] = pages
		return id.String()
	}
	add("usual", "main", []string{"main", "release/1-old"}, []string{"release/1"})
	add("no-branch", "trunk", []string{"trunk", "release/1-old"})
	add("no-default", "", []string{"dev", "master"})
	add("empty", "")
	fc.broken[add("broken", "main", []string{"main"})] = errors.New("access denied")
	fc.repos = &repos

	for name, tc := range branchCases {
		t.Run(name, func(t *testing.T) {
			branches, empty, found, excluded, archived, err := getRepoAnalyse(context.Background(), ParamsProjectAzure{
				Projects:      []core.TeamProjectReference{{Name: strPtr("proj1")}},
				Organization:  "org",
				Exclusionlist: utils.NewExclusionList(nil, nil),
				Spin:          quietSpinner(),
				Choice:        tc.choice,
			}, fc)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for _, branch := range branches {
				got[branch.RepoSlug] = branch.MainBranch
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("branches = %v, want %v", got, tc.want)
			}
			if empty != 1 || found != 5 || excluded != 0 || archived != 0 {
				t.Errorf("empty=%d found=%d excluded=%d archived=%d, want 1/5/0/0", empty, found, excluded, archived)
			}
		})
	}
}

// TestReportsWhatCouldNotBeRead checks that a refused project and a mistyped repository are
// recorded for the reports, and that the rest is still analyzed.
func TestReportsWhatCouldNotBeRead(t *testing.T) {
	utils.PersistScanSummary(t.TempDir(), utils.ScanSummary{}, utils.BranchChoice{}) // forget what earlier tests recorded
	id := uuid.New()
	size := uint64(512)
	fc := &fakeGitClient{
		repos:    &[]git.GitRepository{{Id: &id, Name: strPtr("web"), Size: &size, DefaultBranch: strPtr(REF + "main")}},
		branches: map[string][][]string{id.String(): {{"main"}}},
	}
	scan := func(repos string, projects ...string) *utils.ScanSummary {
		t.Helper()
		params := ParamsProjectAzure{
			Exclusionlist: utils.NewExclusionList(nil, nil), Spin: quietSpinner(), Requested: utils.NewRequestedRepos(repos),
		}
		for _, project := range projects {
			params.Projects = append(params.Projects, core.TeamProjectReference{Name: strPtr(project)})
		}
		branches, _, _, _, _, err := getRepoAnalyse(context.Background(), params, fc)
		if err != nil || len(branches) != 1 {
			t.Fatalf("branches = %v, err = %v, want web only", branches, err)
		}
		base := t.TempDir()
		utils.PersistScanSummary(base, utils.ScanSummary{}, utils.BranchChoice{})
		if failed := utils.LoadSkippedRepos(base); (repos == "") != (len(failed) == 0) || repos != "" && failed[0].RepoSlug != "typo" {
			t.Errorf("Repos=%q: failed = %+v", repos, failed)
		}
		return utils.LoadScanSummary(base)
	}
	if got := scan("web, typo", "open"); len(got.Unlisted) != 0 {
		t.Errorf("unlisted = %v, want none", got.Unlisted)
	}
	fc.refused = "secret"
	want := []utils.Unlisted{{Kind: "project", Name: "secret", Reason: "access denied"}}
	for _, repos := range []string{"", "web, typo"} {
		if got := scan(repos, "secret", "open"); !reflect.DeepEqual(got.Unlisted, want) {
			t.Errorf("Repos=%q: unlisted = %v, want %v", repos, got.Unlisted, want)
		}
	}
}

func TestDefaultBranchName(t *testing.T) {
	for name, tc := range map[string]struct {
		repo *git.GitRepository
		want string
	}{
		"not set":  {&git.GitRepository{}, ""},
		"prefixed": {&git.GitRepository{DefaultBranch: strPtr("refs/heads/feature/x")}, "feature/x"},
	} {
		if got := defaultBranchName(tc.repo); got != tc.want {
			t.Errorf("%s: defaultBranchName() = %q, want %q", name, got, tc.want)
		}
	}
}

func TestIsRepoExcluded(t *testing.T) {
	el := utils.NewExclusionList(nil, []string{"PROJ/my-repo", "OTHER/other-repo"})

	tests := []struct {
		projectKey string
		repoKey    string
		want       bool
	}{
		{"PROJ", "my-repo", true},
		{"OTHER", "other-repo", true},
		{"PROJ", "other-repo", false},
		{"NONE", "my-repo", false},
	}
	for _, tc := range tests {
		got := isRepoExcluded(el, tc.projectKey, tc.repoKey)
		if got != tc.want {
			t.Errorf("isRepoExcluded(%q, %q) = %v, want %v", tc.projectKey, tc.repoKey, got, tc.want)
		}
	}
}

func TestIsProjectExcluded(t *testing.T) {
	el := utils.NewExclusionList([]string{"excl-proj"}, nil)

	if !isProjectExcluded(el, "excl-proj") {
		t.Error("expected excl-proj to be excluded")
	}
	if isProjectExcluded(el, "other") {
		t.Error("expected other to not be excluded")
	}
}

func TestFindLargestRepository(t *testing.T) {
	branches := []ProjectBranch{
		{RepoSlug: "repo-a", MainBranch: "main", LargestSize: 100},
		{RepoSlug: "repo-b", MainBranch: "develop", LargestSize: 5000},
		{RepoSlug: "repo-c", MainBranch: "feature", LargestSize: 200},
	}

	var totalSize int64
	branch, slug := findLargestRepository(branches, &totalSize)

	if slug != "repo-b" {
		t.Errorf("expected repo-b, got %q", slug)
	}
	if branch != "develop" {
		t.Errorf("expected develop, got %q", branch)
	}
	if totalSize != 5300 {
		t.Errorf("expected totalSize=5300, got %d", totalSize)
	}
}

func TestFindLargestRepository_Empty(t *testing.T) {
	var totalSize int64
	branch, slug := findLargestRepository(nil, &totalSize)
	if slug != "" || branch != "" {
		t.Errorf("expected empty strings for nil input, got %q %q", slug, branch)
	}
	if totalSize != 0 {
		t.Errorf("expected totalSize=0, got %d", totalSize)
	}
}

func TestFindLargestRepository_SingleEntry(t *testing.T) {
	branches := []ProjectBranch{
		{RepoSlug: "only-repo", MainBranch: "main", LargestSize: 42},
	}

	var totalSize int64
	branch, slug := findLargestRepository(branches, &totalSize)

	if slug != "only-repo" {
		t.Errorf("expected only-repo, got %q", slug)
	}
	if branch != "main" {
		t.Errorf("expected main, got %q", branch)
	}
	if totalSize != 42 {
		t.Errorf("expected totalSize=42, got %d", totalSize)
	}
}

func TestLoadExclusionFileOrCreateNew_Zero(t *testing.T) {
	el, err := loadExclusionFileOrCreateNew("0")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(el.Projects) != 0 || len(el.Repos) != 0 {
		t.Error("expected empty exclusion list for '0'")
	}
}

func TestLoadExclusionFileOrCreateNew_MissingFile(t *testing.T) {
	_, err := loadExclusionFileOrCreateNew("/nonexistent/path/excl.txt")
	if err == nil {
		t.Error("expected error for missing file")
	}
}

func TestAzureAPIURLWithAndWithoutTrailingSlash(t *testing.T) {
	cases := map[string]string{
		"https://dev.azure.com":        "https://dev.azure.com/DefaultCollection",
		"https://dev.azure.com/":       "https://dev.azure.com/DefaultCollection",
		"https://ado.example.com/tfs":  "https://ado.example.com/tfs/DefaultCollection",
		"https://ado.example.com/tfs/": "https://ado.example.com/tfs/DefaultCollection",
	}
	for serverURL, want := range cases {
		cfg := map[string]interface{}{"Url": serverURL, "Organization": "DefaultCollection"}
		if got := azureAPIURL(cfg); got != want {
			t.Errorf("azureAPIURL(%q) = %q, want %q", serverURL, got, want)
		}
	}
}
