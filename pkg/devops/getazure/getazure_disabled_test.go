package getazure

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
	"github.com/google/uuid"
	"github.com/microsoft/azure-devops-go-api/azuredevops/git"
)

// newDisabledReposParams builds the minimal params fetchDisabledRepoIDs needs,
// pointing ApiURL at the given test server.
func newDisabledReposParams(apiURL string) ParamsProjectAzure {
	return ParamsProjectAzure{
		ApiURL:      apiURL,
		AccessToken: "token",
	}
}

func TestFetchDisabledRepoIDs_ParsesDisabledFlag(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"value":[
			{"id":"AAAAAAAA-1111-2222-3333-444444444444","isDisabled":true},
			{"id":"BBBBBBBB-1111-2222-3333-444444444444","isDisabled":false},
			{"id":"CCCCCCCC-1111-2222-3333-444444444444"}
		]}`))
	}))
	defer ts.Close()

	disabled := fetchDisabledRepoIDs(context.Background(), newDisabledReposParams(ts.URL), "PROJ")

	if len(disabled) != 1 {
		t.Fatalf("expected exactly 1 disabled repo, got %d: %v", len(disabled), disabled)
	}
	// IDs are keyed lowercase so lookups from git.GitRepository UUIDs match.
	if !disabled["aaaaaaaa-1111-2222-3333-444444444444"] {
		t.Errorf("disabled repo id not found (case-insensitive): %v", disabled)
	}
}

func TestFetchDisabledRepoIDs_BadEndpointIsEmpty(t *testing.T) {
	// A control character in the URL makes request construction fail, exercising
	// the early-return warning path without any network call.
	if disabled := fetchDisabledRepoIDs(context.Background(), newDisabledReposParams("http://\x7f-bad"), "PROJ"); len(disabled) != 0 {
		t.Errorf("expected empty set when the request cannot be built, got %v", disabled)
	}
}

func TestFetchDisabledRepoIDs_Non200IsEmpty(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer ts.Close()

	if disabled := fetchDisabledRepoIDs(context.Background(), newDisabledReposParams(ts.URL), "PROJ"); len(disabled) != 0 {
		t.Errorf("expected empty set on non-200 response, got %v", disabled)
	}
}

func TestFetchDisabledRepoIDs_BadJSONIsEmpty(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("{not json"))
	}))
	defer ts.Close()

	if disabled := fetchDisabledRepoIDs(context.Background(), newDisabledReposParams(ts.URL), "PROJ"); len(disabled) != 0 {
		t.Errorf("expected empty set on malformed JSON, got %v", disabled)
	}
}

// TestListReposForProject_CountsDisabled is the core #74 assertion: a disabled
// (archived-equivalent) repo is counted as archived and dropped from the analyzed
// set, while a normal repo is returned.
func TestListReposForProject_CountsDisabled(t *testing.T) {
	disabledID := uuid.New()
	enabledID := uuid.New()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"value":[{"id":"%s","isDisabled":true},{"id":"%s","isDisabled":false}]}`, disabledID, enabledID)
	}))
	defer ts.Close()

	disabledName, enabledName := "disabled-repo", "live-repo"
	fc := &fakeGitClient{
		repos: &[]git.GitRepository{
			{Id: &disabledID, Name: &disabledName},
			{Id: &enabledID, Name: &enabledName},
		},
	}

	parms := ParamsProjectAzure{
		ApiURL:        ts.URL,
		AccessToken:   "token",
		Exclusionlist: &utils.ExclusionList{Projects: map[string]bool{}, Repos: map[string]bool{}},
	}

	archived, excluded, repos, err := listReposForProject(context.Background(), parms, "PROJ", fc)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if archived != 1 {
		t.Errorf("archived = %d, want 1 (the disabled repo)", archived)
	}
	if excluded != 0 {
		t.Errorf("excluded = %d, want 0", excluded)
	}
	if len(repos) != 1 || *repos[0].Name != enabledName {
		t.Errorf("expected only the live repo returned, got %d repos", len(repos))
	}
}

// TestListReposForProject_Excluded covers the exclusion filter alongside the archived one.
func TestListReposForProject_Excluded(t *testing.T) {
	excludedID := uuid.New()
	otherID := uuid.New()

	// No repos are disabled here; the REST endpoint returns an empty set.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"value":[]}`))
	}))
	defer ts.Close()

	excludedName, otherName := "excluded-repo", "other-repo"
	fc := &fakeGitClient{
		repos: &[]git.GitRepository{
			{Id: &excludedID, Name: &excludedName},
			{Id: &otherID, Name: &otherName},
		},
	}

	parms := ParamsProjectAzure{
		ApiURL:      ts.URL,
		AccessToken: "token",
		Exclusionlist: &utils.ExclusionList{
			Projects: map[string]bool{},
			Repos:    map[string]bool{"PROJ/" + excludedName: true},
		},
	}

	archived, excluded, repos, err := listReposForProject(context.Background(), parms, "PROJ", fc)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if archived != 0 || excluded != 1 {
		t.Errorf("archived=%d excluded=%d, want 0/1", archived, excluded)
	}
	if len(repos) != 1 || *repos[0].Name != otherName {
		t.Errorf("expected only %s, got %d repos", otherName, len(repos))
	}
}
