package utils

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestRequestedRepos(t *testing.T) {
	for _, tc := range []struct {
		list, name string
		want       bool
	}{
		{"", "repo1", true},
		{"repo1", "repo1", true},
		{"repo1", "repo2", false},
		{"repo1, repo2 ,,  repo3", "repo2", true},
		{"repo1, repo2 ,,  repo3", "repo3", true},
		{"repo1, repo2 ,,  repo3", "", false},
		{"repo10", "repo1", false},
		{" , ", "repo1", false},
	} {
		requested := NewRequestedRepos(tc.list)
		if got := requested.Wants(tc.name); got != tc.want {
			t.Errorf("%q asks for %q = %v, want %v", tc.list, tc.name, got, tc.want)
		}
		if requested.All() != (tc.list == "") || requested.String() != tc.list {
			t.Errorf("%q: All = %v, String = %q", tc.list, requested.All(), requested)
		}
	}
}

func TestMissingRepositoriesAreSavedWithTheSummary(t *testing.T) {
	takeDiscoveryRecords()
	requested := NewRequestedRepos("web, typo, locked, typo")
	requested.Wants("web")
	RecordFailedRepo(RepoRef{Org: "acme", Name: "locked"}, "", errors.New("HTTP 403:\n  no access"))
	requested.RecordMissing(0)
	NewRequestedRepos("").RecordMissing(0)
	RecordUnlisted("group", "mistyped", errors.New("GET https://gitlab.example.com/api/v4/groups/mistyped: 404\nGroup Not Found"))

	base := t.TempDir()
	PersistScanSummary(base, NewScanSummary("gitlab", 1, 0, 0, 0, 0), BranchChoice{})
	wantFailed := []SkippedRepo{
		{ProjectKey: "acme", RepoSlug: "locked", Reason: "HTTP 403: no access"},
		{RepoSlug: "typo", Reason: errRepoNotFound.Error()},
	}
	if got := LoadSkippedRepos(base); !reflect.DeepEqual(got, wantFailed) {
		t.Errorf("failed = %+v, want %+v", got, wantFailed)
	}
	// The group is named, but adds nothing to the counts: how many it has is unknown.
	got := LoadScanSummary(base)
	if want := []Unlisted{{"group", "mistyped", "404 Group Not Found"}}; !reflect.DeepEqual(got.Unlisted, want) || got.Scanned != 3 || got.Analyzed != 3 {
		t.Errorf("summary = %+v, want %v unlisted and 3 repositories", *got, want)
	}
}

func TestRenderUnlistedSection(t *testing.T) {
	render := func(summary *ScanSummary) string {
		pdf := newSectionPDF(t)
		renderUnlistedSection(pdf, pdf.UnicodeTranslatorFromDescriptor(""), summary, 15, 180)
		return pdfSectionText(t, pdf)
	}
	for _, summary := range []*ScanSummary{nil, {}} {
		if text := render(summary); strings.Contains(text, "Incomplete") {
			t.Errorf("%+v: the section should be left out", summary)
		}
	}
	text := render(&ScanSummary{Unlisted: []Unlisted{{"group", "mistyped", "404 Group Not Found"}}})
	for _, want := range []string{"Incomplete Total: 1 group could not be listed", "GROUP", "mistyped", "404 Group Not Found"} {
		if !strings.Contains(text, want) {
			t.Errorf("the section does not show %q", want)
		}
	}
}

func TestReasonForLeavesTheAddressOut(t *testing.T) {
	for in, want := range map[string]string{
		`Get "https://example.com/a?b=c": dial tcp: no such host`:    "dial tcp: no such host",
		"GET https://api.github.com/repos/a/b: 404 Not Found []":     "404 Not Found []",
		`cannot read its branches: Get "https://example.com/x": EOF`: "cannot read its branches: EOF",
		"HTTP 403: no access": "HTTP 403: no access",
	} {
		if got := reasonFor(errors.New(in)); got != want {
			t.Errorf("reasonFor(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMissingRepositoryMayBeInAProjectNotRead(t *testing.T) {
	takeDiscoveryRecords()
	NewRequestedRepos("a").RecordMissing(1)
	RecordUnlisted("project", "secret", errors.New("HTTP 403"))
	NewRequestedRepos("b").RecordMissing(1)
	failed := takeDiscoveryRecords().failed
	if len(failed) != 2 || failed[0].Reason != errNotInCountedProjects.Error() || failed[1].Reason != errNotInListedProjects.Error() {
		t.Errorf("failed = %+v, want a excluded and b not listed as the possible reasons", failed)
	}
}
