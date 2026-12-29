//go:build engine
// +build engine

package main

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/SonarSource-Demos/sonar-golc/pkg/devops/getazure"
	getbibucket "github.com/SonarSource-Demos/sonar-golc/pkg/devops/getbitbucket"
	getbibucketdc "github.com/SonarSource-Demos/sonar-golc/pkg/devops/getbitbucketdc"
	"github.com/SonarSource-Demos/sonar-golc/pkg/devops/getgithub"
	"github.com/SonarSource-Demos/sonar-golc/pkg/devops/getgitlab"
	"github.com/SonarSource-Demos/sonar-golc/pkg/pullrequests"
	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

type keyed string

func (k keyed) Key() string { return string(k) }

func countWith(result error, done ...string) func(map[string]interface{}, []keyed) pullrequests.CountFunc {
	return func(map[string]interface{}, []keyed) pullrequests.CountFunc {
		return func(_ context.Context, tally *pullrequests.Tally) error {
			tally.Done(done...)
			return result
		}
	}
}

func TestPullRequestCountIsSaved(t *testing.T) {
	out := captureLog(t)
	dir := t.TempDir()
	config := map[string]interface{}{"CountPullRequests": true}
	savePullRequestCount(startPullRequestCount(config, []keyed{"a", "b"}, countWith(errors.New("the limit was reached"), "a")), dir)

	report := utils.LoadPullRequestReport(dir)
	if report == nil {
		t.Fatal("no report was saved")
	}
	if keys := slices.Sorted(maps.Keys(report.Repositories)); !slices.Equal(keys, []string{"a", "b"}) {
		t.Errorf("repositories = %v", keys)
	}
	if report.Repositories["a"].Unavailable != "" || report.Repositories["b"].Unavailable != "the limit was reached" {
		t.Errorf("report = %+v", report)
	}
	for _, want := range []string{"count is incomplete: the limit was reached", "0 in 1 of 2 repositories"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the log does not say %q:\n%s", want, out)
		}
	}
}

func TestPullRequestCountCanBeTurnedOff(t *testing.T) {
	dir := t.TempDir()
	run := startPullRequestCount(map[string]interface{}{"CountPullRequests": false}, []keyed{"a"}, countWith(nil, "a"))
	savePullRequestCount(run, dir)
	if run != nil || utils.LoadPullRequestReport(dir) != nil {
		t.Error("pull requests were counted although the user turned it off")
	}
	config := map[string]interface{}{}
	normalizePlatformConfig(config)
	if config["CountPullRequests"] != true {
		t.Error("pull requests are not counted by default")
	}
}

func TestPullRequestCountThatCannotBeSavedDoesNotStopTheScan(t *testing.T) {
	out := captureLog(t)
	savePullRequestCount(startPullRequestCount(map[string]interface{}{"CountPullRequests": true}, []keyed{"a"}, countWith(nil, "a")), "/dev/null")
	if !strings.Contains(out.String(), "Error saving the pull request count") {
		t.Errorf("log = %s", out)
	}
}

// The reports find a repository's pull requests by the key they derive from the inventory,
// so every platform has to derive the same one.
func TestPullRequestKeysMatchTheReports(t *testing.T) {
	branch := utils.ProjectBranch{Org: "acme", ProjectKey: "SHOP", Namespace: "acme/back/end/api", RepoSlug: "api", MainBranch: "release/1.0"}
	for platform, repo := range map[string]interface{ Key() string }{
		"github":       getgithub.ProjectBranch{Org: branch.Org, RepoSlug: branch.RepoSlug, MainBranch: branch.MainBranch},
		"gitlab":       getgitlab.ProjectBranch{Org: branch.Org, Namespace: branch.Namespace, RepoSlug: branch.RepoSlug, MainBranch: branch.MainBranch},
		"azure":        getazure.ProjectBranch{Org: branch.Org, ProjectKey: branch.ProjectKey, RepoSlug: branch.RepoSlug, MainBranch: branch.MainBranch},
		"bitbucket":    getbibucket.ProjectBranch{Org: branch.Org, ProjectKey: branch.ProjectKey, RepoSlug: branch.RepoSlug, MainBranch: branch.MainBranch},
		"bitbucket_dc": getbibucketdc.ProjectBranch{Org: branch.Org, ProjectKey: branch.ProjectKey, RepoSlug: branch.RepoSlug, MainBranch: branch.MainBranch},
	} {
		spec, _ := utils.PlatformSpecFor(platform)
		if got, want := repo.Key(), spec.DeselectionKey(branch); got != want {
			t.Errorf("%s: key = %q, the reports look for %q", platform, got, want)
		}
	}
}
