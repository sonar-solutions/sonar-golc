package getbibucket

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
	"github.com/ktrysmt/go-bitbucket"
)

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

func TestListRepos_SingleReposFilter(t *testing.T) {
	reposRes := &bitbucket.RepositoriesRes{
		Items: []bitbucket.Repository{
			{Slug: "repo1", Mainbranch: bitbucket.RepositoryBranch{Name: "main"}},
			{Slug: "repo2", Mainbranch: bitbucket.RepositoryBranch{Name: "main"}},
			{Slug: "repo3", Mainbranch: bitbucket.RepositoryBranch{Name: "main"}},
		},
	}

	t.Run("collects all matching repos from a comma list", func(t *testing.T) {
		parms := ParamsProjectBitbucket{
			Requested:     utils.NewRequestedRepos("repo1,repo3"),
			Exclusionlist: utils.NewExclusionList(nil, nil),
		}
		excluded, repos := listRepos(parms, "PROJ", reposRes)
		if excluded != 0 {
			t.Errorf("expected none excluded, got %d", excluded)
		}
		if len(repos) != 2 {
			t.Fatalf("expected repo1 and repo3, got %d", len(repos))
		}
		if repos[0].Slug != "repo1" || repos[1].Slug != "repo3" {
			t.Errorf("expected [repo1 repo3], got [%s %s]", repos[0].Slug, repos[1].Slug)
		}
	})

	t.Run("excluded matched repo is skipped not analyzed", func(t *testing.T) {
		parms := ParamsProjectBitbucket{
			Requested:     utils.NewRequestedRepos("repo1,repo2"),
			Exclusionlist: utils.NewExclusionList(nil, []string{"PROJ/repo1"}),
		}
		excluded, repos := listRepos(parms, "PROJ", reposRes)
		if excluded != 1 {
			t.Errorf("expected excluded=1, got %d", excluded)
		}
		if len(repos) != 1 || repos[0].Slug != "repo2" {
			t.Fatalf("expected only repo2, got %+v", repos)
		}
	})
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

func TestGetAuthHeader_Bearer(t *testing.T) {
	tests := []struct {
		users string
	}{
		{""},
		{"XXXXX"},
	}
	for _, tc := range tests {
		got := getAuthHeader(tc.users, "mytoken")
		if got != "Bearer mytoken" {
			t.Errorf("getAuthHeader(%q, ...) = %q, want Bearer token", tc.users, got)
		}
	}
}

func TestGetAuthHeader_Basic(t *testing.T) {
	got := getAuthHeader("alice", "secret")
	expected := "Basic " + base64.StdEncoding.EncodeToString([]byte("alice:secret"))
	if got != expected {
		t.Errorf("expected Basic auth header, got %q", got)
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

func TestGetAllProjectsWithAuth(t *testing.T) {
	response := map[string]interface{}{
		"values":  []Projectc{{Key: "P1", Name: "Project 1"}, {Key: "P2", Name: "Project 2"}},
		"next":    "",
		"pagelen": 100,
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(response)
	}))
	defer ts.Close()

	el := utils.NewExclusionList(nil, nil)
	result, excluded, err := getAllProjectsWithAuth("ws", "token", "", ts.URL+"/", el)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 2 {
		t.Errorf("expected 2 projects, got %d", len(result))
	}
	if excluded != 0 {
		t.Errorf("expected 0 excluded, got %d", excluded)
	}
}

func TestGetAllProjectsWithAuth_ExcludesProjects(t *testing.T) {
	response := map[string]interface{}{
		"values": []Projectc{{Key: "KEEP", Name: "Keep"}, {Key: "EXCL", Name: "Exclude"}},
		"next":   "",
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(response)
	}))
	defer ts.Close()

	el := utils.NewExclusionList([]string{"EXCL"}, nil)
	result, excluded, err := getAllProjectsWithAuth("ws", "token", "", ts.URL+"/", el)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 1 || result[0].Key != "KEEP" {
		t.Errorf("expected [KEEP], got %v", result)
	}
	if excluded != 1 {
		t.Errorf("expected 1 excluded, got %d", excluded)
	}
}

func TestGetAllProjectsWithAuth_HTTPError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer ts.Close()

	el := utils.NewExclusionList(nil, nil)
	_, _, err := getAllProjectsWithAuth("ws", "token", "", ts.URL+"/", el)
	if err == nil {
		t.Error("expected error for HTTP 403")
	}
}

func TestGetAllProjectsWithAuth_Pagination(t *testing.T) {
	var tsURL string

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/page2" {
			json.NewEncoder(w).Encode(map[string]interface{}{
				"values":  []Projectc{{Key: "P2", Name: "Project 2"}},
				"next":    "",
				"pagelen": 1,
			})
		} else {
			json.NewEncoder(w).Encode(map[string]interface{}{
				"values":  []Projectc{{Key: "P1", Name: "Project 1"}},
				"next":    fmt.Sprintf("%s/page2", tsURL),
				"pagelen": 1,
			})
		}
	}))
	tsURL = ts.URL
	defer ts.Close()

	el := utils.NewExclusionList(nil, nil)
	result, _, err := getAllProjectsWithAuth("ws", "token", "", ts.URL+"/", el)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 2 {
		t.Errorf("expected 2 projects across 2 pages, got %d", len(result))
	}
}

func TestGetSpecificProjectsWithAuth(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/workspaces/ws/projects/P1" {
			json.NewEncoder(w).Encode(Projectc{Key: "P1", Name: "Project 1"})
		} else {
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	el := utils.NewExclusionList(nil, nil)
	result, excluded, err := getSepecificProjectsWithAuth("ws", "P1", "token", "", ts.URL+"/", el)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 1 || result[0].Key != "P1" {
		t.Errorf("expected [P1], got %v", result)
	}
	if excluded != 0 {
		t.Errorf("expected 0 excluded, got %d", excluded)
	}
}

func TestGetSpecificProjectsWithAuth_MultipleKeys(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/workspaces/ws/projects/P1":
			json.NewEncoder(w).Encode(Projectc{Key: "P1", Name: "Project 1"})
		case "/workspaces/ws/projects/P2":
			json.NewEncoder(w).Encode(Projectc{Key: "P2", Name: "Project 2"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	el := utils.NewExclusionList(nil, nil)
	result, _, err := getSepecificProjectsWithAuth("ws", "P1, P2", "token", "", ts.URL+"/", el)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 2 {
		t.Errorf("expected 2 projects, got %d", len(result))
	}
}

func TestGetSpecificProjectsWithAuth_HTTPError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer ts.Close()

	el := utils.NewExclusionList(nil, nil)
	_, _, err := getSepecificProjectsWithAuth("ws", "P1", "token", "", ts.URL+"/", el)
	if err == nil {
		t.Error("expected error for HTTP 404")
	}
}

func TestGetSpecificProjectsWithAuth_ExcludedProject(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(Projectc{Key: "EXCL", Name: "Excluded"})
	}))
	defer ts.Close()

	el := utils.NewExclusionList([]string{"EXCL"}, nil)
	result, excluded, err := getSepecificProjectsWithAuth("ws", "EXCL", "token", "", ts.URL+"/", el)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 0 {
		t.Errorf("expected no projects, got %v", result)
	}
	if excluded != 1 {
		t.Errorf("expected 1 excluded, got %d", excluded)
	}
}

func projectOfRepoServer(t *testing.T, repoProjects map[string]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, ok := repoProjects[strings.TrimPrefix(r.URL.Path, "/repositories/ws/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(map[string]Projectc{"project": {Key: key, Name: "Project " + key}})
	}))
}

func TestGetProjectsOfReposWithAuth(t *testing.T) {
	ts := projectOfRepoServer(t, map[string]string{"repo-a": "P1", "repo-b": "P1", "repo-c": "P2"})
	defer ts.Close()

	el := utils.NewExclusionList(nil, nil)
	result, excluded, err := getProjectsOfReposWithAuth("ws", utils.NewRequestedRepos("repo-a, repo-b ,repo-c"), "token", "", ts.URL+"/", el)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 2 || result[0].Key != "P1" || result[1].Key != "P2" {
		t.Errorf("expected [P1 P2] once each, got %v", result)
	}
	if excluded != 0 {
		t.Errorf("expected 0 excluded, got %d", excluded)
	}
}

func TestGetProjectsOfReposWithAuth_SkipsMissingRepo(t *testing.T) {
	ts := projectOfRepoServer(t, map[string]string{"repo-a": "P1"})
	defer ts.Close()

	el := utils.NewExclusionList(nil, nil)
	result, _, err := getProjectsOfReposWithAuth("ws", utils.NewRequestedRepos("missing, repo-a"), "token", "", ts.URL+"/", el)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 1 || result[0].Key != "P1" {
		t.Errorf("expected [P1], got %v", result)
	}
}

func TestGetProjectsOfReposWithAuth_NoneFound(t *testing.T) {
	ts := projectOfRepoServer(t, nil)
	defer ts.Close()

	el := utils.NewExclusionList(nil, nil)
	if _, _, err := getProjectsOfReposWithAuth("ws", utils.NewRequestedRepos("missing"), "token", "", ts.URL+"/", el); err == nil {
		t.Error("expected error when no repository can be fetched")
	}
}

func TestGetProjectsOfReposWithAuth_ExcludedProject(t *testing.T) {
	ts := projectOfRepoServer(t, map[string]string{"repo-a": "EXCL", "repo-b": "EXCL"})
	defer ts.Close()

	el := utils.NewExclusionList([]string{"EXCL"}, nil)
	result, excluded, err := getProjectsOfReposWithAuth("ws", utils.NewRequestedRepos("repo-a,repo-b"), "token", "", ts.URL+"/", el)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 0 {
		t.Errorf("expected no projects, got %v", result)
	}
	if excluded != 1 {
		t.Errorf("expected the project excluded once, got %d", excluded)
	}
}

func TestGetProjectsOfReposWithAuth_SkipsUnusableEntries(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repositories/ws/repo-a":
			json.NewEncoder(w).Encode(map[string]Projectc{"project": {Key: "P1"}})
		case "/repositories/ws/no-project":
			w.Write([]byte(`{}`))
		default:
			w.Write([]byte(`not json`))
		}
	}))
	defer ts.Close()

	el := utils.NewExclusionList(nil, nil)
	result, _, err := getProjectsOfReposWithAuth("ws", utils.NewRequestedRepos("repo-a, ,no-project,bad-json"), "token", "", ts.URL+"/", el)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 1 || result[0].Key != "P1" {
		t.Errorf("expected [P1], got %v", result)
	}
}

func TestGetProjectsOfReposWithAuth_Unreachable(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	base := ts.URL + "/"
	ts.Close()

	el := utils.NewExclusionList(nil, nil)
	if _, _, err := getProjectsOfReposWithAuth("ws", utils.NewRequestedRepos("repo-a"), "token", "", base, el); err == nil {
		t.Error("expected error when the server is unreachable")
	}
}

func TestGetProjectsOfReposWithAuth_InvalidURL(t *testing.T) {
	el := utils.NewExclusionList(nil, nil)
	if _, _, err := getProjectsOfReposWithAuth("ws", utils.NewRequestedRepos("repo-a"), "token", "", "http://bad\x7fhost/", el); err == nil {
		t.Error("expected error for an invalid base URL")
	}
}

func TestGetProjectsToAnalyse(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/workspaces/ws/projects":
			json.NewEncoder(w).Encode(map[string][]Projectc{"values": {{Key: "ALL1"}, {Key: "ALL2"}}})
		case "/workspaces/ws/projects/P1":
			json.NewEncoder(w).Encode(Projectc{Key: "P1"})
		case "/repositories/ws/repo-a":
			json.NewEncoder(w).Encode(map[string]Projectc{"project": {Key: "R1"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tests := []struct {
		name, project, repos string
		want                 []string
	}{
		{"project key wins over repositories", "P1", "repo-a", []string{"P1"}},
		{"repositories only", "", "repo-a", []string{"R1"}},
		{"neither lists the workspace", "", "", []string{"ALL1", "ALL2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			el := utils.NewExclusionList(nil, nil)
			got, _, err := getProjectsToAnalyse("ws", tt.project, utils.NewRequestedRepos(tt.repos), "token", "", ts.URL+"/", el)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			var keys []string
			for _, p := range got {
				keys = append(keys, p.Key)
			}
			if strings.Join(keys, ",") != strings.Join(tt.want, ",") {
				t.Errorf("expected %v, got %v", tt.want, keys)
			}
		})
	}
}

func TestGetProjectsToAnalyse_Errors(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	defer ts.Close()

	el := utils.NewExclusionList(nil, nil)
	for _, repos := range []string{"", "repo-a"} {
		if _, _, err := getProjectsToAnalyse("ws", "", utils.NewRequestedRepos(repos), "token", "", ts.URL+"/", el); err == nil {
			t.Errorf("repos=%q: expected error on HTTP 404", repos)
		}
	}
}

func TestGetCommonParams(t *testing.T) {
	cfg := map[string]interface{}{
		"Users": "me@example.com", "AccessToken": "tok", "Workspace": "ws",
		"Url": "https://api.bitbucket.org/", "Baseapi": "bitbucket.org", "Apiver": "2.0",
		"Organization": "org", "Stats": true, "DefaultBranch": true,
		"Repos": "repo-a", "Branch": "main",
	}
	p := getCommonParams(nil, cfg, nil, nil, 2, nil, "https://api.bitbucket.org/2.0/")
	if p.AccessToken != "tok" || p.Users != "me@example.com" || p.Workspace != "ws" ||
		p.Requested.String() != "repo-a" || p.Excludeproject != 2 {
		t.Errorf("unexpected params: %+v", p)
	}
}

func TestListReposForProject_ArchivedFiltered(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repositories/ws":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"values": []map[string]interface{}{
					{
						"slug":        "repo-archived",
						"full_name":   "ws/repo-archived",
						"is_archived": true,
						"mainbranch":  map[string]string{"name": "main"},
						"project":     map[string]string{"key": "PROJ"},
					},
					{
						"slug":        "repo-active",
						"full_name":   "ws/repo-active",
						"is_archived": false,
						"mainbranch":  map[string]string{"name": "main"},
						"project":     map[string]string{"key": "PROJ"},
					},
				},
				"next": "",
			})
		case "/repositories/ws/repo-active/src/main/":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"values":  []map[string]interface{}{{"path": "README.md", "type": "commit_file"}},
				"pagelen": 100,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	parms := ParamsProjectBitbucket{
		Workspace:        "ws",
		AccessToken:      "token",
		BitbucketURLBase: ts.URL + "/",
		Exclusionlist:    utils.NewExclusionList(nil, nil),
	}

	archivedCount, excluded, repos, err := listReposForProject(parms, "PROJ")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if archivedCount != 1 {
		t.Errorf("expected archivedCount=1, got %d", archivedCount)
	}
	if excluded != 0 {
		t.Errorf("expected excluded=0, got %d", excluded)
	}
	if len(repos) != 1 {
		t.Errorf("expected 1 repo, got %d", len(repos))
	}
}

func TestListReposForProject_SingleReposArchived(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repositories/ws" {
			json.NewEncoder(w).Encode(map[string]interface{}{
				"values": []map[string]interface{}{
					{
						"slug":        "repo-archived",
						"full_name":   "ws/repo-archived",
						"is_archived": true,
						"mainbranch":  map[string]string{"name": "main"},
						"project":     map[string]string{"key": "PROJ"},
					},
				},
				"next": "",
			})
		} else {
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	parms := ParamsProjectBitbucket{
		Workspace:        "ws",
		AccessToken:      "token",
		BitbucketURLBase: ts.URL + "/",
		Exclusionlist:    utils.NewExclusionList(nil, nil),
		Requested:        utils.NewRequestedRepos("repo-archived"),
	}

	archivedCount, excluded, repos, err := listReposForProject(parms, "PROJ")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if archivedCount != 1 {
		t.Errorf("expected archivedCount=1, got %d", archivedCount)
	}
	if excluded != 0 {
		t.Errorf("expected excluded=0, got %d", excluded)
	}
	if len(repos) != 0 {
		t.Errorf("expected 0 repos, got %d", len(repos))
	}
}

// forgetRecords drops what earlier tests recorded for the scan summary.
func forgetRecords(t *testing.T) {
	utils.PersistScanSummary(t.TempDir(), utils.ScanSummary{}, utils.BranchChoice{})
}

// TestReportsWhatCouldNotBeRead checks that a refused project and a mistyped repository are
// recorded, and that an archived repository asked for by name is not taken for a mistyped one.
func TestReportsWhatCouldNotBeRead(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("Results/config", 0o755); err != nil {
		t.Fatal(err)
	}
	forgetRecords(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch path := strings.TrimPrefix(r.URL.Path, "/2.0/"); {
		case path == "workspaces/ws/projects":
			fmt.Fprint(w, `{"values":[{"key":"PRJ"},{"key":"SECRET"}]}`)
		case path == "repositories/ws" && strings.Contains(r.URL.Query().Get("q"), "SECRET"):
			http.Error(w, "no access", http.StatusForbidden)
		case path == "repositories/ws":
			fmt.Fprint(w, `{"values":[{"slug":"web","mainbranch":{"name":"main"}},{"slug":"old","is_archived":true},{"slug":"older","is_archived":true}]}`)
		case path == "repositories/ws/web" || path == "repositories/ws/old":
			fmt.Fprint(w, `{"project":{"key":"PRJ"}}`)
		case path == "repositories/ws/api" || path == "repositories/ws/lib":
			fmt.Fprint(w, `{"project":{"key":"LEFTOUT"}}`)
		case path == "repositories/ws/hidden":
			fmt.Fprint(w, `{"project":{"key":"SECRET"}}`)
		case strings.HasSuffix(path, "/refs/branches"):
			fmt.Fprint(w, `{"values":[{"name":"main"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	exclusions := filepath.Join(t.TempDir(), "exclusions")
	if err := os.WriteFile(exclusions, []byte("LEFTOUT\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	scan := func(repos string) *utils.ScanSummary {
		t.Helper()
		if _, err := GetProjectBitbucketListCloud(map[string]interface{}{
			"Url": srv.URL + "/", "Baseapi": "bitbucket.org", "Apiver": "2.0", "AccessToken": "token",
			"Users": "", "Workspace": "ws", "Organization": "ws", "Project": "", "Repos": repos, "Stats": false,
			"Branch": "", "DefaultBranch": true, "SkipMissingBranch": false,
		}, exclusions); err != nil {
			t.Fatal(err)
		}
		return utils.LoadScanSummary("Results")
	}

	want := []utils.Unlisted{{Kind: "project", Name: "SECRET", Reason: "HTTP 403: no access"}}
	if got := scan(""); !reflect.DeepEqual(got.Unlisted, want) || got.Scanned != 3 || got.Archived != 2 {
		t.Errorf("every repository: summary = %+v, want %v unlisted, 3 scanned and 2 archived", *got, want)
	}
	if got := scan("web, old, typo"); len(got.Unlisted) != 0 || got.Archived != 1 || got.Analyzed != 2 {
		t.Errorf("by name: summary = %+v, want 1 archived and 2 analyzed, the mistyped one included", *got)
	}
	if failed := utils.LoadSkippedRepos("Results"); len(failed) != 1 || failed[0].RepoSlug != "typo" {
		t.Errorf("failed = %+v, want only the mistyped one", failed)
	}
	if got := scan("api, lib, web"); got.Scanned != 1 || len(utils.LoadSkippedRepos("Results")) != 0 {
		t.Errorf("two in an excluded project: summary = %+v, failed = %+v, want web only", *got, utils.LoadSkippedRepos("Results"))
	}
	if got := scan("hidden, web"); !reflect.DeepEqual(got.Unlisted, want) || got.Analyzed != 2 {
		t.Errorf("one in a refused project: summary = %+v, want %v unlisted and web still analyzed", *got, want)
	}
	if failed := utils.LoadSkippedRepos("Results"); len(failed) != 1 || failed[0].Reason != "not found in the projects that could be listed" {
		t.Errorf("failed = %+v, want hidden, without blaming its name", failed)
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

// TestRepositoryBranches lists a workspace whose repositories cover every way to answer the
// question of which branch to count.
func TestRepositoryBranches(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("Results/config", 0o755); err != nil {
		t.Fatal(err)
	}

	forgetRecords(t)
	branches := map[string][]string{
		"usual":      {"release/1-old", "release/1", "main"},
		"no-branch":  {"release/1-old", "trunk"},
		"no-default": {"dev", "master"},
		"empty":      {},
	}
	mainBranch := map[string]string{"usual": "main", "no-branch": "trunk", "no-default": "gone", "empty": "main", "refused": "main"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/2.0/")
		values := []map[string]any{}
		switch path {
		case "workspaces/ws/projects":
			values = append(values, map[string]any{"key": "PRJ", "name": "Project"})
		case "repositories/ws":
			for slug, branch := range mainBranch {
				values = append(values, map[string]any{"slug": slug, "mainbranch": map[string]string{"name": branch}, "project": map[string]string{"key": "PRJ"}})
			}
		default:
			slug := strings.TrimSuffix(strings.TrimPrefix(path, "repositories/ws/"), "/refs/branches")
			names, readable := branches[slug]
			if !readable {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"error":{"message":"Access denied"}}`)
				return
			}
			for _, name := range names {
				if q := r.URL.Query().Get("q"); q == "" || q == fmt.Sprintf("name=%q", name) {
					values = append(values, map[string]any{"name": name})
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"values": values})
	}))
	defer srv.Close()

	for name, tc := range branchCases {
		t.Run(name, func(t *testing.T) {
			picked, err := GetProjectBitbucketListCloud(map[string]interface{}{
				"Url": srv.URL + "/", "Baseapi": "bitbucket.org", "Apiver": "2.0", "AccessToken": "token",
				"Users": "", "Workspace": "ws", "Organization": "ws", "Project": "", "Repos": "", "Stats": false,
				"Branch": tc.choice.Name, "DefaultBranch": tc.choice.Name == "", "SkipMissingBranch": tc.choice.SkipMissing,
			}, "0")
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for _, branch := range picked {
				got[branch.RepoSlug] = branch.MainBranch
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("branches = %v, want %v", got, tc.want)
			}
			// The one that cannot be read is among the analyzed until the reports subtract it.
			summary := utils.LoadScanSummary("Results")
			wantSkipped := 0
			if tc.choice.SkipMissing {
				wantSkipped = 2
			}
			if summary.Scanned != 5 || summary.Empty != 1 || summary.NoBranch != wantSkipped || summary.Analyzed != len(tc.want)+1 {
				t.Errorf("summary = %+v", *summary)
			}
			if failed := utils.LoadSkippedRepos("Results"); len(failed) != 1 || !strings.Contains(failed[0].Reason, "Access denied") {
				t.Errorf("repositories that could not be read = %+v, want the refused one with its reason", failed)
			}
		})
	}
}

// TestGetProjectBitbucketListCloudURLSlash checks that a config.json whose Url lost its
// trailing slash still reaches the API.
func TestGetProjectBitbucketListCloudURLSlash(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("Results/config", 0o755); err != nil {
		t.Fatal(err)
	}

	for _, slash := range []string{"", "/"} {
		var requested []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requested = append(requested, r.URL.Path)
			fmt.Fprint(w, `{"values":[]}`)
		}))

		_, err := GetProjectBitbucketListCloud(map[string]interface{}{
			"Url": srv.URL + slash, "Baseapi": "bitbucket.org", "Apiver": "2.0", "AccessToken": "token",
			"Users": "", "Workspace": "ws", "Organization": "ws", "Project": "", "Repos": "",
			"Branch": "", "DefaultBranch": true, "Stats": false,
		}, "0")
		srv.Close()

		if err != nil {
			t.Errorf("listing with slash %q: %v", slash, err)
		}
		if len(requested) == 0 || requested[0] != "/2.0/workspaces/ws/projects" {
			t.Errorf("requests with slash %q = %v, want /2.0/workspaces/ws/projects first", slash, requested)
		}
	}
}

// TestRefusedCredentialsAreReportedForEverySelection checks that wrong credentials are
// named as the cause however the scan was narrowed down, after a single request and on one
// line, because the web UI only shows the last line of the log. The replies are the ones
// Bitbucket Cloud sends: a wrong token gets a 401, a malformed one a 503 HTML page.
func TestRefusedCredentialsAreReportedForEverySelection(t *testing.T) {
	replies := []struct {
		status int
		body   string
		want   error
	}{
		{http.StatusUnauthorized, "", utils.ErrTokenRejected},
		{http.StatusUnauthorized, `{"type":"error","error":{"message":"Token is invalid"}}`, utils.ErrTokenRejected},
		{http.StatusServiceUnavailable, "<!DOCTYPE html>\n<html><head>\n<meta name=\"details\" content=\"ext_authz_error\">\n</head></html>", errCredentialsNotVerified},
	}
	selections := [][2]string{{"", ""}, {"PRJ", ""}, {"", "repo-a, repo-b"}}

	for _, reply := range replies {
		for _, selection := range selections {
			requests := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				w.WriteHeader(reply.status)
				fmt.Fprint(w, reply.body)
			}))

			_, _, err := getProjectsToAnalyse("ws", selection[0], utils.NewRequestedRepos(selection[1]), "bad", "me@example.com", srv.URL+"/2.0/", utils.NewExclusionList(nil, nil))
			srv.Close()

			if !errors.Is(err, reply.want) {
				t.Errorf("HTTP %d, selection %v: error = %v, want %v", reply.status, selection, err, reply.want)
				continue
			}
			if strings.Contains(err.Error(), "\n") {
				t.Errorf("HTTP %d, selection %v: the error spans several lines: %q", reply.status, selection, err)
			}
			if requests != 1 {
				t.Errorf("HTTP %d, selection %v: sent %d requests, want 1", reply.status, selection, requests)
			}
		}
	}
}

func TestRefusedRequestErrorOtherStatuses(t *testing.T) {
	cases := []struct {
		status     int
		body, want string
	}{
		{http.StatusNotFound, `{"error":{"message":"No workspace with identifier 'ws'."}}`, "HTTP 404: No workspace with identifier 'ws'."},
		{http.StatusBadGateway, "<html>\n<body>Bad\ngateway</body></html>", "HTTP 502: Bad gateway"},
		{http.StatusServiceUnavailable, "", "HTTP 503"},
	}
	for _, tc := range cases {
		err := refusedRequestError(tc.status, []byte(tc.body))
		if err.Error() != tc.want {
			t.Errorf("refusedRequestError(%d) = %q, want %q", tc.status, err, tc.want)
		}
		if isCredentialsError(err) {
			t.Errorf("HTTP %d was blamed on the credentials", tc.status)
		}
	}
}
