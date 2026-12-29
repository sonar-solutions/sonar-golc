package utils

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestBranchChoiceFromConfig(t *testing.T) {
	for name, tc := range map[string]struct {
		config map[string]interface{}
		want   BranchChoice
	}{
		"default branch":           {map[string]interface{}{"DefaultBranch": true, "Branch": "dev", "SkipMissingBranch": true}, BranchChoice{}},
		"named, or the default":    {map[string]interface{}{"DefaultBranch": false, "Branch": " dev "}, BranchChoice{Name: "dev"}},
		"named, or skipped":        {map[string]interface{}{"DefaultBranch": false, "Branch": "dev", "SkipMissingBranch": true}, BranchChoice{Name: "dev", SkipMissing: true}},
		"nothing set, the default": {map[string]interface{}{}, BranchChoice{}},
	} {
		if got := BranchChoiceFromConfig(tc.config); got != tc.want {
			t.Errorf("%s: got %+v, want %+v", name, got, tc.want)
		}
	}
}

func TestPickBranch(t *testing.T) {
	refused := errors.New("HTTP 403: Access denied")
	named, skip := BranchChoice{Name: "dev"}, BranchChoice{Name: "dev", SkipMissing: true}
	unreadable := func(has, list error, defaultBranch string) BranchFuncs {
		return BranchFuncs{
			Default: func() (string, error) { return defaultBranch, nil },
			Has:     func(string) (bool, error) { return false, has },
			List:    func() ([]string, error) { return nil, list },
		}
	}
	for name, tc := range map[string]struct {
		choice  BranchChoice
		source  BranchSource
		want    string
		wantErr error
	}{
		"default":                          {BranchChoice{}, BranchList{"trunk", []string{"main", "trunk"}}, "trunk", nil},
		"no default: main":                 {BranchChoice{}, BranchList{"", []string{"a", "master", "main"}}, "main", nil},
		"no default: master":               {BranchChoice{}, BranchList{"", []string{"a", "master"}}, "master", nil},
		"no default: the first":            {BranchChoice{}, BranchList{"", []string{"b", "a"}}, "b", nil},
		"default that does not exist":      {BranchChoice{}, BranchList{"gone", []string{"main"}}, "main", nil},
		"no branches":                      {BranchChoice{}, BranchList{}, "", ErrNoBranches},
		"named":                            {named, BranchList{"main", []string{"main", "dev"}}, "dev", nil},
		"similar names do not match":       {named, BranchList{"main", []string{"main", "dev-2", "Dev"}}, "main", nil},
		"named and missing, skipped":       {skip, BranchList{"main", []string{"main"}}, "", ErrBranchNotFound},
		"named and missing, no branches":   {skip, BranchList{}, "", ErrNoBranches},
		"looking for the name is refused":  {named, unreadable(refused, nil, "main"), "", refused},
		"looking for a default is refused": {BranchChoice{}, unreadable(nil, refused, ""), "", refused},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := tc.choice.Pick(RepoRef{Name: "repo"}, tc.source)
			if got != tc.want || !errors.Is(err, tc.wantErr) {
				t.Errorf("Pick() = %q, %v, want %q, %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
	takeDiscoveryRecords()
}

// Whatever happens to a repository reaches the summary, and the summary always adds up.
func TestPickedBranchesAreSavedWithTheSummary(t *testing.T) {
	takeDiscoveryRecords() // whatever another test recorded
	refused := BranchFuncs{Has: func(string) (bool, error) { return false, errors.New("HTTP 403:\n Access denied") }}

	for _, skip := range []bool{false, true} {
		base := t.TempDir()
		choice := BranchChoice{Name: "dev", SkipMissing: skip}
		analyzed, empty := 0, 0
		for name, source := range map[string]BranchSource{
			"has-it": BranchList{"main", []string{"main", "dev"}}, "Zoo": BranchList{"main", []string{"main"}},
			"alpha": BranchList{"trunk", []string{"trunk"}}, "blank": BranchList{}, "locked": refused,
		} {
			_, err := choice.Pick(RepoRef{Org: "acme", Name: name}, source)
			if err == nil {
				analyzed++
			}
			if errors.Is(err, ErrNoBranches) {
				empty++
			}
		}
		PersistScanSummary(base, NewScanSummary("github", analyzed, 0, empty, 0, 0), choice)

		got := LoadScanSummary(base)
		if got.Scanned != 5 || got.Empty != 1 || got.Branch != "dev" {
			t.Errorf("skip=%v: summary = %+v, want 5 scanned, 1 empty, branch dev", skip, *got)
		}
		wantOther := []OtherBranchRepo{{"acme", "alpha", "trunk"}, {"acme", "Zoo", "main"}}
		wantNoBranch, wantAnalyzed := 0, 4
		if skip {
			wantOther, wantNoBranch, wantAnalyzed = nil, 2, 2
		}
		if got.NoBranch != wantNoBranch || got.Analyzed != wantAnalyzed || !reflect.DeepEqual(got.OtherBranch, wantOther) {
			t.Errorf("skip=%v: summary = %+v, want NoBranch %d, Analyzed %d, OtherBranch %v", skip, *got, wantNoBranch, wantAnalyzed, wantOther)
		}
		failed := LoadSkippedRepos(base)
		if len(failed) != 1 || failed[0].RepoSlug != "locked" || failed[0].Reason != "cannot read its branches: HTTP 403: Access denied" {
			t.Errorf("skip=%v: failed = %+v, want locked with its reason on one line", skip, failed)
		}
	}
}

func TestNothingToAnalyzeReason(t *testing.T) {
	failed := []SkippedRepo{{ProjectKey: "acme", RepoSlug: "locked", Reason: "HTTP 403"}}
	groups := []Unlisted{{"group", "a", "HTTP 404"}, {"group", "b", "HTTP 404"}}
	for name, tc := range map[string]struct {
		summary *ScanSummary
		failed  []SkippedRepo
		want    string
	}{
		"no summary":             {nil, nil, ""},
		"everything archived":    {&ScanSummary{Archived: 3}, nil, ""},
		"no such branch":         {&ScanSummary{Branch: "dev", NoBranch: 3}, nil, `Branch "dev" was not found in any repository (3 checked)`},
		"some could not be read": {&ScanSummary{Branch: "dev", NoBranch: 3, Analyzed: 1}, failed, `Branch "dev" was not found in any repository (3 checked). Check its name, or choose to count the default branch instead. Repository acme/locked could not be read: HTTP 403`},
		"none could be read":     {&ScanSummary{Analyzed: 1}, failed, "Repository acme/locked could not be read: HTTP 403"},
		"groups not listed":      {&ScanSummary{Unlisted: groups}, nil, "The repositories of group a could not be listed: HTTP 404 (and 1 more)"},
	} {
		base := t.TempDir()
		if tc.summary != nil {
			if err := SaveScanSummary(base, *tc.summary); err != nil {
				t.Fatal(err)
			}
		}
		if err := SaveSkippedRepos(base, tc.failed); err != nil {
			t.Fatal(err)
		}
		if got := NothingToAnalyzeReason(base); !strings.HasPrefix(got, tc.want) || (tc.want == "") != (got == "") {
			t.Errorf("%s: got %q, want it to start with %q", name, got, tc.want)
		}
	}
}

func TestRenderMissingBranchSection(t *testing.T) {
	render := func(summary *ScanSummary, notCounted []NotCountedRepo, startY float64) (string, int) {
		pdf := newSectionPDF(t)
		pdf.SetY(startY)
		renderMissingBranchSection(pdf, pdf.UnicodeTranslatorFromDescriptor(""), summary, notCounted, 15, 180)
		return pdfSectionText(t, pdf), pdf.PageNo()
	}
	const title = "Repositories Without the Branch"
	for name, summary := range map[string]*ScanSummary{"no summary": nil, "default branch": {}, "all have it": {Branch: "dev"}} {
		if text, _ := render(summary, []NotCountedRepo{{Repository: "old", Reason: NotCountedArchived}}, 40); strings.Contains(text, title) {
			t.Errorf("%s: the section should be left out", name)
		}
	}

	text, _ := render(&ScanSummary{Branch: "dev", OtherBranch: []OtherBranchRepo{{"acme", "web", "trunk"}}}, nil, 40)
	for _, want := range []string{title + " dev", "acme/web", "Default branch: trunk"} {
		if !strings.Contains(text, want) {
			t.Errorf("section missing %q", want)
		}
	}

	var skipped []NotCountedRepo
	for range 50 {
		skipped = append(skipped, NotCountedRepo{Org: "acme", Repository: "api", Reason: NotCountedNoBranch})
	}
	text, pages := render(&ScanSummary{Branch: "dev", NoBranch: 50}, skipped, 255)
	if pages < 3 || strings.Count(text, title) < 2 || !strings.Contains(text, "Skipped, not in the total") {
		t.Errorf("a long list should break over pages and repeat its headers, got %d pages", pages)
	}
}
