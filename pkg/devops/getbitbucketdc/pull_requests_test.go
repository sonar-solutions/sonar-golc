package getbibucketdc

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/pullrequests"
	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

func countPullRequests(t *testing.T, repos []ProjectBranch, respond http.HandlerFunc) (utils.PullRequestReport, error) {
	t.Helper()
	server := httptest.NewServer(respond)
	t.Cleanup(server.Close)
	keys := make([]string, 0, len(repos))
	for _, repo := range repos {
		keys = append(keys, repo.Key())
	}
	window := utils.LastFullMonths(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC))
	config := map[string]interface{}{"Url": server.URL, "Baseapi": "rest/api/", "Apiver": "1.0", "AccessToken": "secret"}
	return pullrequests.Start(pullrequests.NewTally(window, keys), CountPullRequests(config, repos)).Wait(30 * time.Second)
}

func dcItem(created, updated, kind, name string) string {
	millis := func(value string) int64 {
		t, err := time.Parse(time.DateOnly, value)
		if err != nil {
			panic(err)
		}
		return t.UnixMilli()
	}
	return fmt.Sprintf(`{"createdDate":%d,"updatedDate":%d,"author":{"user":{"type":%q,"displayName":%q}}}`, millis(created), millis(updated), kind, name)
}

func TestCountPullRequestsPerRepository(t *testing.T) {
	repos := []ProjectBranch{
		{ProjectKey: "SHOP", RepoSlug: "api", MainBranch: "main"},
		{ProjectKey: "SHOP", RepoSlug: "gone", MainBranch: "main"},
	}
	report, err := countPullRequests(t, repos, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" || r.URL.Query().Get("state") != "ALL" || r.URL.Query().Get("order") != "NEWEST" {
			t.Errorf("request = %s with %q", r.URL, r.Header.Get("Authorization"))
		}
		switch r.URL.Path + " " + r.URL.Query().Get("start") {
		case "/rest/api/1.0/projects/SHOP/repos/api/pull-requests 0":
			fmt.Fprintf(w, `{"isLastPage":false,"nextPageStart":2,"values":[%s,%s]}`,
				dcItem("2026-11-02", "2026-11-02", "NORMAL", "Ana"), dcItem("2026-11-01", "2026-11-03", "SERVICE", "Updater"))
		case "/rest/api/1.0/projects/SHOP/repos/api/pull-requests 2":
			// Opened before the period but changed in it: newer ones may still follow.
			fmt.Fprintf(w, `{"isLastPage":false,"nextPageStart":3,"values":[%s]}`, dcItem("2020-01-01", "2026-01-01", "NORMAL", "Ana"))
		case "/rest/api/1.0/projects/SHOP/repos/api/pull-requests 3":
			fmt.Fprintf(w, `{"isLastPage":false,"nextPageStart":5,"values":[%s,%s]}`,
				dcItem("2025-12-01", "2025-12-01", "NORMAL", "Ana"), dcItem("2019-01-01", "2019-01-01", "NORMAL", "Ana"))
		case "/rest/api/1.0/projects/SHOP/repos/gone/pull-requests 0":
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected request: %s", r.URL)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if api := report.Repositories["SHOP__api__main"]; api.Total() != 2 || api.Months[0] != 1 || api.Months[11] != 1 || api.Bots["Updater"] != 1 {
		t.Errorf("api = %+v", api)
	}
	if gone := report.Repositories["SHOP__gone__main"]; !strings.Contains(gone.Unavailable, "not found") {
		t.Errorf("gone = %+v", gone)
	}
}

func TestCountPullRequestsReadsTheLastPageOnly(t *testing.T) {
	report, err := countPullRequests(t, []ProjectBranch{{Org: "shop", RepoSlug: "api", MainBranch: "main"}}, func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"isLastPage":true,"values":[]}`)
	})
	if api, ok := report.Repositories["shop__api__main"]; err != nil || !ok || api.Total() != 0 || api.Unavailable != "" {
		t.Errorf("api = %+v, error = %v", api, err)
	}
}

func TestCountPullRequestsWithoutPermission(t *testing.T) {
	repos := make([]ProjectBranch, 200)
	for i := range repos {
		repos[i] = ProjectBranch{ProjectKey: "SHOP", RepoSlug: fmt.Sprintf("repo%d", i), MainBranch: "main"}
	}
	// Bitbucket answers 401 about a single repository the token may not read.
	report, err := countPullRequests(t, repos, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/repo7/") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		io.WriteString(w, `{"isLastPage":true,"values":[]}`)
	})
	if err != nil {
		t.Fatal(err)
	}
	for key, count := range report.Repositories {
		if (count.Unavailable != "") != (key == "SHOP__repo7__main") {
			t.Errorf("%s = %+v", key, count)
		}
	}

	var calls atomic.Int32
	_, err = countPullRequests(t, repos, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	})
	if err == nil || calls.Load() > 30 {
		t.Errorf("error = %v after %d requests with a token nothing accepts", err, calls.Load())
	}
}
