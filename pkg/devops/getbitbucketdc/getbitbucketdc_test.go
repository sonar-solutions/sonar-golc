package getbibucketdc

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
	"github.com/briandowns/spinner"
)

// --- Pure logic tests ---

func TestIsProjectAndRepoExcluded(t *testing.T) {
	el := utils.ExclusionList{
		Projects: make(map[string]bool),
		Repos:    map[string]bool{"PROJ/my-repo": true},
	}

	if !isProjectAndRepoExcluded("PROJ/my-repo", el) {
		t.Error("expected PROJ/my-repo to be excluded")
	}
	if isProjectAndRepoExcluded("PROJ/other-repo", el) {
		t.Error("expected PROJ/other-repo to not be excluded")
	}
}

func TestIsProjectAndRepoExcluded_FalseValue(t *testing.T) {
	// An entry with value false should NOT be considered excluded.
	el := utils.ExclusionList{
		Projects: make(map[string]bool),
		Repos:    map[string]bool{"PROJ/repo": false},
	}
	if isProjectAndRepoExcluded("PROJ/repo", el) {
		t.Error("entry with value=false should not be excluded")
	}
}

func TestIsProjectExcluded1(t *testing.T) {
	el := utils.ExclusionList{
		Projects: map[string]bool{"excl-proj": true},
		Repos:    make(map[string]bool),
	}

	if !isProjectExcluded1("excl-proj", el) {
		t.Error("expected excl-proj to be excluded")
	}
	if isProjectExcluded1("other", el) {
		t.Error("expected other to not be excluded")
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

func TestIsRepoExcluded(t *testing.T) {
	// getbitbucketdc's isRepoExcluded takes the full "PROJECT/REPO" composite key.
	el := utils.NewExclusionList(nil, []string{"PROJ/my-repo"})

	if !isRepoExcluded(el, "PROJ/my-repo") {
		t.Error("expected PROJ/my-repo to be excluded")
	}
	if isRepoExcluded(el, "PROJ/other") {
		t.Error("expected PROJ/other to not be excluded")
	}
}

func TestLoadOrCreateExclusionList_Zero(t *testing.T) {
	el, err := loadOrCreateExclusionList("0")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(el.Projects) != 0 || len(el.Repos) != 0 {
		t.Error("expected empty exclusion list for '0'")
	}
}

func TestLoadOrCreateExclusionList_MissingFile(t *testing.T) {
	_, err := loadOrCreateExclusionList("/nonexistent/path/excl.txt")
	if err == nil {
		t.Error("expected error for missing file")
	}
}

// --- HTTP-dependent tests ---

func TestFetchBranches(t *testing.T) {
	branches := []Branch{
		{ID: "refs/heads/main", Name: "main", IsDefault: true},
		{ID: "refs/heads/develop", Name: "develop", IsDefault: false},
	}
	response := BranchResponse{
		Size:       2,
		Limit:      100,
		IsLastPage: true,
		Values:     branches,
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(response)
	}))
	defer ts.Close()

	result, err := fetchBranches(ts.URL+"/branches", "test-token")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Values) != 2 {
		t.Errorf("expected 2 branches, got %d", len(result.Values))
	}
	if !result.IsLastPage {
		t.Error("expected IsLastPage=true")
	}
}

func TestFetchAllBranches_SinglePage(t *testing.T) {
	response := BranchResponse{
		IsLastPage: true,
		Values: []Branch{
			{Name: "main", IsDefault: true},
			{Name: "develop", IsDefault: false},
		},
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(response)
	}))
	defer ts.Close()

	result, err := fetchAllBranches(ts.URL+"/branches", "token")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 2 {
		t.Errorf("expected 2 branches, got %d", len(result))
	}
}

func TestFetchAllBranches_Pagination(t *testing.T) {
	var tsURL string

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := r.URL.Query().Get("start")
		if start == "1" {
			json.NewEncoder(w).Encode(BranchResponse{
				IsLastPage: true,
				Values:     []Branch{{Name: "develop"}},
			})
		} else {
			json.NewEncoder(w).Encode(BranchResponse{
				IsLastPage:    false,
				NextPageStart: 1,
				Values:        []Branch{{Name: "main"}},
			})
		}
		_ = tsURL
	}))
	tsURL = ts.URL
	defer ts.Close()

	result, err := fetchAllBranches(ts.URL+"/branches", "token")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 2 {
		t.Errorf("expected 2 branches across 2 pages, got %d", len(result))
	}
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

// TestPickBranches covers every way a repository can answer the question of which branch to
// count. "release/1" used to be matched by "release/1-old" too.
func TestPickBranches(t *testing.T) {
	answers := map[string]string{
		"usual":      `{"isLastPage":true,"values":[{"displayId":"release/1-old"},{"displayId":"release/1"},{"displayId":"main","isDefault":true}]}`,
		"no-branch":  `{"isLastPage":true,"values":[{"displayId":"release/1-old"},{"displayId":"trunk","isDefault":true}]}`,
		"no-default": `{"isLastPage":true,"values":[{"displayId":"dev"},{"displayId":"master"}]}`,
		"empty":      `{"isLastPage":true,"values":[]}`,
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slug := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/projects/PRJ/repos/"), "/branches")
		answer, ok := answers[slug]
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			answer = `{"errors":[{"message":"You are not permitted to access this resource"}]}`
		}
		fmt.Fprint(w, answer)
	}))
	defer ts.Close()

	var repos []Repo
	for _, slug := range []string{"usual", "no-branch", "no-default", "empty", "refused"} {
		repos = append(repos, Repo{Slug: slug, Name: slug})
	}
	for name, tc := range branchCases {
		t.Run(name, func(t *testing.T) {
			picked, empty := pickBranches("PRJ", repos, "org", branchAPI{url: ts.URL, token: "token"}, tc.choice)
			got := map[string]string{}
			for _, branch := range picked {
				got[branch.RepoSlug] = branch.MainBranch
			}
			if !reflect.DeepEqual(got, tc.want) || empty != 1 {
				t.Errorf("pickBranches() = %v and %d empty, want %v and 1", got, empty, tc.want)
			}
		})
	}
}

func TestFetchAllRepos_Pagination(t *testing.T) {
	// Verifies that multi-page repo fetches build each next-page URL from the
	// base URL, not by appending ?start=N to the already-paginated URL.
	callCount := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		start := r.URL.Query().Get("start")
		// Any call beyond page 1 must carry exactly one start= param.
		if callCount > 1 && start == "" {
			t.Errorf("call %d: expected start query param, got none (url: %s)", callCount, r.URL.String())
		}
		if r.URL.RawQuery != "" && r.URL.RawQuery != fmt.Sprintf("start=%s", start) {
			t.Errorf("call %d: malformed query string %q — likely appended ?start= to prior paginated URL", callCount, r.URL.RawQuery)
		}
		if start == "1" {
			json.NewEncoder(w).Encode(RepoResponse{
				IsLastPage: true,
				Values:     []Repo{{Slug: "repo-b", Name: "repo-b", Project: struct{ Key string `json:"key"` }{Key: "PROJ"}}},
			})
		} else {
			json.NewEncoder(w).Encode(RepoResponse{
				IsLastPage:    false,
				NextPageStart: 1,
				Values:        []Repo{{Slug: "repo-a", Name: "repo-a", Project: struct{ Key string `json:"key"` }{Key: "PROJ"}}},
			})
		}
	}))
	defer ts.Close()

	el := &utils.ExclusionList{Projects: map[string]bool{}, Repos: map[string]bool{}}
	repos, archived, excluded, err := fetchAllRepos(ts.URL+"/repos", "token", el)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(repos) != 2 {
		t.Errorf("expected 2 repos across 2 pages, got %d", len(repos))
	}
	if archived != 0 || excluded != 0 {
		t.Errorf("expected no archived/excluded repos, got archived=%d excluded=%d", archived, excluded)
	}
}

func TestFetchAllRepos_CountsArchivedAndExcluded(t *testing.T) {
	// One archived repo (skipped + counted), one excluded repo (skipped + counted),
	// and one analyzable repo returned.
	proj := func(k string) struct {
		Key string `json:"key"`
	} {
		return struct {
			Key string `json:"key"`
		}{Key: k}
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(RepoResponse{
			IsLastPage: true,
			Values: []Repo{
				{Slug: "archived-repo", Name: "archived-repo", Archived: true, Project: proj("PROJ")},
				{Slug: "excluded-repo", Name: "excluded-repo", Project: proj("PROJ")},
				{Slug: "live-repo", Name: "live-repo", Project: proj("PROJ")},
			},
		})
	}))
	defer ts.Close()

	el := &utils.ExclusionList{
		Projects: map[string]bool{},
		Repos:    map[string]bool{"PROJ/excluded-repo": true},
	}
	repos, archived, excluded, err := fetchAllRepos(ts.URL+"/repos", "token", el)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if archived != 1 || excluded != 1 {
		t.Errorf("archived=%d excluded=%d, want 1 and 1", archived, excluded)
	}
	if len(repos) != 1 || repos[0].Slug != "live-repo" {
		t.Errorf("expected only the live repo returned, got %d repos", len(repos))
	}
}

func TestFetchAllRepos_FetchError(t *testing.T) {
	// An unreachable endpoint must surface the fetch error rather than silently
	// returning an empty repo list.
	el := &utils.ExclusionList{Projects: map[string]bool{}, Repos: map[string]bool{}}
	if _, _, _, err := fetchAllRepos("http://127.0.0.1:0/repos", "token", el); err == nil {
		t.Error("expected an error from an unreachable server, got nil")
	}
}

func TestFetchAllProjects_Pagination(t *testing.T) {
	// Verifies that multi-page project fetches build each next-page URL from the
	// base URL, not by appending ?start=N to the already-paginated URL.
	callCount := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		start := r.URL.Query().Get("start")
		if r.URL.RawQuery != "" && r.URL.RawQuery != fmt.Sprintf("start=%s", start) {
			t.Errorf("call %d: malformed query string %q — likely appended ?start= to prior paginated URL", callCount, r.URL.RawQuery)
		}
		if start == "1" {
			json.NewEncoder(w).Encode(ProjectResponse{
				IsLastPage: true,
				Values:     []Project{{Key: "PROJ-B", Name: "Project B"}},
			})
		} else {
			json.NewEncoder(w).Encode(ProjectResponse{
				IsLastPage:    false,
				NextPageStart: 1,
				Values:        []Project{{Key: "PROJ-A", Name: "Project A"}},
			})
		}
	}))
	defer ts.Close()

	el := &utils.ExclusionList{Projects: map[string]bool{}, Repos: map[string]bool{}}
	projects, err := fetchAllProjects(ts.URL+"/projects", "token", el)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(projects) != 2 {
		t.Errorf("expected 2 projects across 2 pages, got %d", len(projects))
	}
}

// newTestSpinner returns a spinner suitable for tests (never started visibly).
func newTestSpinner() *spinner.Spinner {
	return spinner.New(spinner.CharSets[35], 100*time.Millisecond)
}

// TestReportsWhatCouldNotBeRead checks that a refused project and a mistyped repository are
// recorded for the reports.
func TestReportsWhatCouldNotBeRead(t *testing.T) {
	utils.PersistScanSummary(t.TempDir(), utils.ScanSummary{}, utils.BranchChoice{}) // forget what earlier tests recorded
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/PROJ/repos/web" {
			fmt.Fprint(w, `{"slug":"web","name":"web","project":{"key":"PROJ"}}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	el := &utils.ExclusionList{Projects: map[string]bool{}, Repos: map[string]bool{}}
	config := map[string]interface{}{"Project": "PROJ", "Repos": "web, typo", "AccessToken": "token"}
	if _, repos, err := determineProjectsAndRepos(config, el, ts.URL, newTestSpinner()); err != nil || len(repos) != 1 {
		t.Fatalf("repos = %v, err = %v, want web only", repos, err)
	}
	GetReposProject([]Project{{Key: "SECRET"}}, ParamsReposProjectDC{URL: ts.URL + "/", BitbucketURLBase: ts.URL + "/", Spin: newTestSpinner()}, el)

	base := t.TempDir()
	utils.PersistScanSummary(base, utils.ScanSummary{}, utils.BranchChoice{})
	if failed := utils.LoadSkippedRepos(base); len(failed) != 1 || failed[0].RepoSlug != "typo" {
		t.Errorf("failed = %+v, want the mistyped repository", failed)
	}
	if got := utils.LoadScanSummary(base).Unlisted; len(got) != 1 || got[0].Kind != "project" || got[0].Name != "SECRET" {
		t.Errorf("unlisted = %+v, want the refused project", got)
	}
}

func TestDetermineProjectsAndRepos_CommaSeparatedDedup(t *testing.T) {
	// Count how many times each repo slug is fetched so we can assert that a
	// duplicate name ("repo1,repo1") is only requested once.
	hits := map[string]int{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// URL shape: /{project}/repos/{repo}
		slug := r.URL.Path[len("/PROJ/repos/"):]
		hits[slug]++
		json.NewEncoder(w).Encode(Repo{
			Slug: slug, Name: slug,
			Project: struct {
				Key string `json:"key"`
			}{Key: "PROJ"},
		})
	}))
	defer ts.Close()

	platformConfig := map[string]interface{}{
		"Project":     "PROJ",
		"Repos":       "repo1, repo1 ,repo2",
		"AccessToken": "token",
	}
	el := &utils.ExclusionList{Projects: map[string]bool{}, Repos: map[string]bool{}}

	_, repos, err := determineProjectsAndRepos(platformConfig, el, ts.URL, newTestSpinner())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("expected 2 unique repos, got %d", len(repos))
	}
	if hits["repo1"] != 1 {
		t.Errorf("expected repo1 to be fetched exactly once (dedup), got %d", hits["repo1"])
	}
	if hits["repo2"] != 1 {
		t.Errorf("expected repo2 to be fetched once, got %d", hits["repo2"])
	}
}

func TestDetermineProjectsAndRepos_AllUnresolvedErrors(t *testing.T) {
	// Server returns an empty object for every repo → empty Name → fetchOneRepos
	// errors → every requested repo is skipped. determineProjectsAndRepos must
	// then fail loudly rather than silently returning nothing.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer ts.Close()

	platformConfig := map[string]interface{}{
		"Project":     "PROJ",
		"Repos":       "ghost1,ghost2",
		"AccessToken": "token",
	}
	el := &utils.ExclusionList{Projects: map[string]bool{}, Repos: map[string]bool{}}

	_, repos, err := determineProjectsAndRepos(platformConfig, el, ts.URL, newTestSpinner())
	if err == nil {
		t.Fatalf("expected an error when no requested repos resolve, got nil (repos=%v)", repos)
	}
	if len(repos) != 0 {
		t.Errorf("expected no repos, got %d", len(repos))
	}
}

func TestDetermineProjectsAndRepos_ExcludedRepoSkipped(t *testing.T) {
	// repo1 is excluded; repo2 resolves. Result: only repo2, no error.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slug := r.URL.Path[len("/PROJ/repos/"):]
		json.NewEncoder(w).Encode(Repo{
			Slug: slug, Name: slug,
			Project: struct {
				Key string `json:"key"`
			}{Key: "PROJ"},
		})
	}))
	defer ts.Close()

	platformConfig := map[string]interface{}{
		"Project":     "PROJ",
		"Repos":       "repo1,repo2",
		"AccessToken": "token",
	}
	el := &utils.ExclusionList{Projects: map[string]bool{}, Repos: map[string]bool{"PROJ/repo1": true}}

	_, repos, err := determineProjectsAndRepos(platformConfig, el, ts.URL, newTestSpinner())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(repos) != 1 || repos[0].Slug != "repo2" {
		t.Fatalf("expected only repo2, got %+v", repos)
	}
}

// TestGetProjectBitbucketListServerURLSlash lists a repository through every API call of
// the default flow, with the server URL written with and without its trailing slash. The
// fake server only answers well-formed paths, so one badly joined URL loses the repository.
func TestGetProjectBitbucketListServerURLSlash(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("Results/config", 0o755); err != nil {
		t.Fatal(err)
	}

	for _, contextPath := range []string{"", "/bitbucket"} {
		api := contextPath + "/rest/api/1.0/projects"
		answers := map[string]string{
			api:                              `{"isLastPage":true,"values":[{"key":"PRJ","name":"Project"}]}`,
			api + "/PRJ/repos":               `{"isLastPage":true,"values":[{"slug":"repo","name":"repo"}]}`,
			api + "/PRJ/repos/repo":          `{"slug":"repo","name":"repo"}`,
			api + "/PRJ/repos/repo/branches": `{"isLastPage":true,"values":[{"displayId":"main","isDefault":true}]}`,
			api + "/PRJ/repos/repo/browse":   `{"isLastPage":true,"children":{"size":1,"values":[{"path":{"components":["a.go"],"name":"a.go"},"type":"FILE","size":42}]}}`,
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			answer, ok := answers[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, answer)
		}))
		defer srv.Close()

		for _, slash := range []string{"", "/"} {
			for _, selection := range [][2]string{{"", ""}, {"PRJ", "repo"}} {
				serverURL := srv.URL + contextPath + slash
				t.Run(fmt.Sprintf("%s%s project=%q", contextPath, slash, selection[0]), func(t *testing.T) {
					got, err := GetProjectBitbucketList(map[string]interface{}{
						"Url": serverURL, "Baseapi": "rest/api/", "Apiver": "1.0", "AccessToken": "token",
						"Organization": "org", "Project": selection[0], "Repos": selection[1],
						"Branch": "", "DefaultBranch": true,
					}, "0")
					if err != nil {
						t.Fatalf("listing %s: %v", serverURL, err)
					}
					if len(got) != 1 || got[0].RepoSlug != "repo" || got[0].MainBranch != "main" {
						t.Errorf("listing %s = %+v, want the one repository on main", serverURL, got)
					}
				})
			}
		}
	}
}

// TestRefusedRequestStopsTheListing guards against paging through an error reply. Bitbucket
// answers a refused request with JSON, which used to be read as an empty page with more to
// come, so a mistyped token made GoLC repeat the same request forever.
func TestRefusedRequestStopsTheListing(t *testing.T) {
	const refusal = `{"errors":[{"context":null,"message":"Authentication failed","exceptionName":null}]}`
	el := &utils.ExclusionList{Projects: map[string]bool{}, Repos: map[string]bool{}}

	listings := map[string]func(url string) error{
		"projects": func(url string) error { _, err := fetchAllProjects(url, "bad", el); return err },
		"repos":    func(url string) error { _, _, _, err := fetchAllRepos(url, "bad", el); return err },
		"branches": func(url string) error { _, err := fetchAllBranches(url, "bad"); return err },
	}
	for name, list := range listings {
		for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError} {
			t.Run(fmt.Sprintf("%s %d", name, status), func(t *testing.T) {
				requests := 0
				ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests++
					if requests > 1 {
						// Ends the loop if it ever comes back, so the test fails instead of hanging.
						fmt.Fprint(w, `{"isLastPage":true}`)
						return
					}
					w.WriteHeader(status)
					fmt.Fprint(w, refusal)
				}))
				defer ts.Close()

				err := list(ts.URL)
				if err == nil {
					t.Fatal("a refused request must be an error")
				}
				if requests != 1 {
					t.Errorf("sent %d requests, want 1", requests)
				}
				if want := fmt.Sprintf("HTTP %d: Authentication failed", status); !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want it to contain %q", err, want)
				}
				if got := errors.Is(err, utils.ErrTokenRejected); got != (status == http.StatusUnauthorized) {
					t.Errorf("reported as a rejected token = %v for HTTP %d", got, status)
				}
			})
		}
	}
}

// TestRejectedTokenIsReportedForEverySelection checks that the reason reaches the user
// whichever way the scan was narrowed down, after a single request.
func TestRejectedTokenIsReportedForEverySelection(t *testing.T) {
	el := &utils.ExclusionList{Projects: map[string]bool{}, Repos: map[string]bool{}}
	for _, selection := range [][2]string{{"", ""}, {"PRJ", ""}, {"PRJ", "repo-a, repo-b"}} {
		requests := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, "<html>Unauthorized</html>")
		}))

		_, _, err := determineProjectsAndRepos(map[string]interface{}{
			"Project": selection[0], "Repos": selection[1], "AccessToken": "bad",
		}, el, ts.URL, newTestSpinner())
		ts.Close()

		if !errors.Is(err, utils.ErrTokenRejected) {
			t.Errorf("selection %v: error = %v, want the rejected token", selection, err)
		}
		if requests != 1 {
			t.Errorf("selection %v: sent %d requests, want 1", selection, requests)
		}
	}
}
