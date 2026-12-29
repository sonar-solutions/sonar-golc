//go:build resultsall
// +build resultsall

package main

import (
	"strings"
	"testing"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

// savePullRequests adds a pull request count to the fixture's results.
func savePullRequests(t *testing.T, keep, drop utils.PullRequestCount) {
	t.Helper()
	report := utils.NewPullRequestReport(utils.LastFullMonths(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)))
	report.Repositories[utils.DeselectionKey(orgAcme, repoKeep, branchMain)] = keep
	report.Repositories[keyDrop] = drop
	if err := utils.SavePullRequestReport(resultsBaseDir, report); err != nil {
		t.Fatal(err)
	}
}

func resultsPage(t *testing.T) string {
	t.Helper()
	data, err := loadApplicationData()
	if err != nil {
		t.Fatal(err)
	}
	return renderTemplate(t, data)
}

func checkPage(t *testing.T, page string, has, hasNot []string) {
	t.Helper()
	for _, want := range has {
		if !strings.Contains(page, want) {
			t.Errorf("the page has no %q", want)
		}
	}
	for _, unwanted := range hasNot {
		if strings.Contains(page, unwanted) {
			t.Errorf("the page has %q", unwanted)
		}
	}
}

func TestPageWithoutPullRequests(t *testing.T) {
	setupResultsFixture(t)
	checkPage(t, resultsPage(t), nil, []string{"Pull requests per month", "pullRequestsPerMonth\"", "PRs per month"})
}

func TestPageShowsPullRequests(t *testing.T) {
	setupResultsFixture(t)
	savePullRequests(t,
		utils.PullRequestCount{Months: [12]int{0: 1200, 11: 600}, Bots: map[string]int{"renovate": 40}},
		utils.PullRequestCount{Months: [12]int{11: 6}, Bots: map[string]int{"<b>bot</b>": 2}})

	checkPage(t, resultsPage(t), []string{
		"1,806 in the last 12 months", "See the 42 not counted", "Dec 2025 to Nov 2026, without bots",
		`title="December 2025: 1,200"`, `title="November 2026: 606"`, `data-prs="1800"`, `data-prs="6"`, "&lt;1",
		"&lt;b&gt;bot&lt;/b&gt;",
	}, []string{"Incomplete", "not available"})

	// Leaving a repository out takes its pull requests off every figure.
	if err := utils.SaveDeselectedRepos(resultsBaseDir, []utils.DeselectedRepo{{Key: keyDrop}}); err != nil {
		t.Fatal(err)
	}
	checkPage(t, resultsPage(t), []string{"1,800 in the last 12 months", "See the 40 not counted", `data-prs="-2"`}, []string{`data-prs="6"`})
}

func TestPageSaysWhichPullRequestsAreMissing(t *testing.T) {
	setupResultsFixture(t)
	unavailable := utils.PullRequestCount{Unavailable: "the access token cannot read pull requests"}
	savePullRequests(t, utils.PullRequestCount{Months: [12]int{5: 24}}, unavailable)
	checkPage(t, resultsPage(t), []string{
		"24 in the last 12 months", "Incomplete:", "1 repository could not be read", "not available",
		"acme / drop", unavailable.Unavailable, `data-prs="-1"`,
	}, []string{"See the 0"})

	savePullRequests(t, unavailable, unavailable)
	checkPage(t, resultsPage(t), []string{"2 repositories could not be read", "PRs per month"},
		[]string{"Incomplete:", "in the last 12 months", "Pull requests opened per month</h2>"})
}
