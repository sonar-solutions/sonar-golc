//go:build resultsall
// +build resultsall

package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

func TestBuildScanSummaryView(t *testing.T) {
	if got := buildScanSummaryView(nil, 3, 0); got != nil {
		t.Errorf("nil summary should produce nil view, got %+v", got)
	}

	// Analyzed subtracts the analysis-phase failures (skippedCount); the displayed
	// Skipped folds the persisted discovery-phase Skipped together with them.
	// Persisted Scanned = 10+2+3+5+1 = 21.
	v := buildScanSummaryView(&utils.ScanSummary{
		Scanned: 21, Analyzed: 10, Archived: 2, Empty: 3, Excluded: 5, Skipped: 1,
	}, 4, 0)
	if v == nil {
		t.Fatal("expected non-nil view")
	}
	if v.Analyzed != 6 || v.Skipped != 5 {
		t.Errorf("Analyzed=%d Skipped=%d, want 6 and 5 (1 discovery + 4 analysis)", v.Analyzed, v.Skipped)
	}
	if v.Scanned != 21 || v.Archived != 2 || v.Empty != 3 || v.Excluded != 5 {
		t.Errorf("unexpected passthrough values: %+v", *v)
	}
	// The displayed row must reconcile: Scanned == Analyzed+Archived+Empty+Excluded+Skipped.
	if sum := v.Analyzed + v.Archived + v.Empty + v.Excluded + v.Skipped; sum != v.Scanned {
		t.Errorf("row does not reconcile: parts sum to %d, Scanned is %d", sum, v.Scanned)
	}

	// Analyzed must floor at 0 when more repos were skipped than projected.
	if v2 := buildScanSummaryView(&utils.ScanSummary{Analyzed: 2}, 5, 0); v2.Analyzed != 0 {
		t.Errorf("Analyzed should floor at 0, got %d", v2.Analyzed)
	}
}

func renderTemplate(t *testing.T, pd PageData) string {
	t.Helper()
	return renderPage(t, "results.html", pd)
}

// renderPage renders a page exactly as its handler does.
func renderPage(t *testing.T, name string, data any) string {
	t.Helper()
	var buf bytes.Buffer
	if err := pageTemplates.ExecuteTemplate(&buf, name, data); err != nil {
		t.Fatalf("template execution failed: %v", err)
	}
	return buf.String()
}

func TestFoundLine(t *testing.T) {
	tests := []struct {
		name    string
		summary *ScanSummaryView
		want    string
	}{
		{"no summary", nil, ""},
		{"everything counted", &ScanSummaryView{Scanned: 6, Analyzed: 6}, ""},
		{"only what happened is named", &ScanSummaryView{Scanned: 1139, Analyzed: 626, Archived: 511, Empty: 2},
			"1,139 found: 511 archived, 2 empty"},
		{"every reason", &ScanSummaryView{Scanned: 20, Analyzed: 6, Archived: 2, Empty: 3, Excluded: 5, Skipped: 4, Deselected: 1},
			"20 found: 2 archived, 3 empty, 5 excluded in the scan settings, 4 not analyzed, 1 left out by you"},
		{"without the branch", &ScanSummaryView{Scanned: 9, Analyzed: 6, NoBranch: 3, Branch: "dev"}, "9 found: 3 without the branch dev"},
	}
	for _, tc := range tests {
		pd := PageData{ScanSummary: tc.summary}
		if got := pd.FoundLine(); got != tc.want {
			t.Errorf("%s: FoundLine() = %q, want %q", tc.name, got, tc.want)
		}
		if out := renderTemplate(t, pd); !strings.Contains(out, tc.want) {
			t.Errorf("%s: the page does not show it", tc.name)
		}
	}
}

// The box behind the count names the repositories, the most recently used archived one
// first, and is not offered when there is nothing to list.
func TestNotCountedRepositoriesAreListed(t *testing.T) {
	view := buildNotCountedView([]utils.NotCountedRepo{
		{Org: orgAcme, Repository: "old", Reason: utils.NotCountedArchived, LastPush: "2016-07-27"},
		{Org: orgAcme, Repository: "blank", Reason: utils.NotCountedEmpty},
		{Org: orgAcme, Repository: "recent", Reason: utils.NotCountedArchived, LastPush: "2026-11-02"},
	})
	if view.Total() != 3 || view.Archived[0].Repository != "recent" {
		t.Errorf("view = %+v, want 3 repositories with the most recent archived one first", view)
	}
	out := renderTemplate(t, PageData{NotCounted: view})
	for _, want := range []string{"See the 3 not counted", "Not counted: 3 repositories", "acme / recent", "last push 2016-07-27", "acme / blank"} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered page missing %q", want)
		}
	}
	if strings.Contains(renderTemplate(t, PageData{}), "<dialog") {
		t.Error("the box should be omitted when every repository is counted")
	}
}

// The page names the repositories without the branch the user typed, whichever way they
// were handled.
func TestRepositoriesWithoutTheNamedBranchAreListed(t *testing.T) {
	skipped := buildNotCountedView([]utils.NotCountedRepo{{Org: orgAcme, Repository: "api", Reason: utils.NotCountedNoBranch}})
	if skipped.Total() != 1 || len(skipped.Archived) != 0 {
		t.Errorf("view = %+v, want one repository, not archived", skipped)
	}
	summary := buildScanSummaryView(&utils.ScanSummary{Scanned: 3, Analyzed: 2, NoBranch: 1, Branch: "dev"}, 0, 0)
	out := renderTemplate(t, PageData{ScanSummary: summary, NotCounted: skipped})
	for _, want := range []string{"See the 1 not counted", "Without the branch dev", "acme / api"} {
		if !strings.Contains(out, want) {
			t.Errorf("skipped: rendered page missing %q", want)
		}
	}
	const card = `id="other-branch"`
	if strings.Contains(out, card) {
		t.Error("nothing was counted on its default branch, so the card should be left out")
	}

	summary = buildScanSummaryView(&utils.ScanSummary{Scanned: 3, Analyzed: 3, Branch: "dev",
		OtherBranch: []utils.OtherBranchRepo{{Org: orgAcme, Repository: "web", Branch: "trunk"}}}, 0, 0)
	out = renderTemplate(t, PageData{ScanSummary: summary})
	for _, want := range []string{card, "See the 1 counted on their default branch", "don’t have the branch dev", "web</td>", "trunk</td>"} {
		if !strings.Contains(out, want) {
			t.Errorf("counted on the default branch: rendered page missing %q", want)
		}
	}
}
