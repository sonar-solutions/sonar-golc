package getbibucket

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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
	config := map[string]interface{}{"Url": server.URL, "Apiver": "2.0", "Workspace": "acme", "Users": "", "AccessToken": "secret"}
	return pullrequests.Start(pullrequests.NewTally(window, keys), CountPullRequests(config, repos)).Wait()
}

func bitbucketItem(created, author string) string {
	return fmt.Sprintf(`{"created_on":"%sT10:00:00.123456+00:00","author":%s}`, created, author)
}

func TestCountPullRequestsPerRepository(t *testing.T) {
	recent := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	repos := []ProjectBranch{
		{ProjectKey: "SHOP", RepoSlug: "api", MainBranch: "main", UpdatedOn: recent},
		{ProjectKey: "SHOP", RepoSlug: "private", MainBranch: "main"}, // its last change is not known
		{ProjectKey: "SHOP", RepoSlug: "old", MainBranch: "main", UpdatedOn: recent.AddDate(-3, 0, 0)},
	}
	report, err := countPullRequests(t, repos, func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		switch {
		case r.Header.Get("Authorization") != "Bearer secret":
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		case strings.Contains(r.URL.Path, "/old/"):
			t.Error("a repository nobody touched in the period was asked about")
		case strings.Contains(r.URL.Path, "/private/"):
			w.WriteHeader(http.StatusForbidden)
		case query.Get("page") == "2":
			fmt.Fprintf(w, `{"values":[%s]}`, bitbucketItem("2025-12-01", "null"))
		case r.URL.Path != "/2.0/repositories/acme/api/pullrequests" || len(query["state"]) != 4 ||
			query.Get("q") != "created_on >= 2025-12-01T00:00:00Z AND created_on < 2026-12-01T00:00:00Z":
			t.Errorf("request = %s", r.URL)
		default:
			fmt.Fprintf(w, `{"next":"http://%s%s?page=2","values":[%s,%s]}`, r.Host, r.URL.Path,
				bitbucketItem("2026-11-02", `{"type":"user","display_name":"Ana"}`), bitbucketItem("2026-11-01", `{"type":"app_user","display_name":"Updater"}`))
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if api := report.Repositories["SHOP__api__main"]; api.Total() != 2 || api.Months[0] != 1 || api.Bots["Updater"] != 1 {
		t.Errorf("api = %+v", api)
	}
	if old := report.Repositories["SHOP__old__main"]; old.Total() != 0 || old.Unavailable != "" {
		t.Errorf("old = %+v", old)
	}
	if private := report.Repositories["SHOP__private__main"]; private.Unavailable == "" {
		t.Errorf("private = %+v", private)
	}
}

func TestCountPullRequestsStopsWithoutTheScope(t *testing.T) {
	calls := make(chan string, 100)
	repos := make([]ProjectBranch, 50)
	for i := range repos {
		repos[i] = ProjectBranch{Org: "acme", RepoSlug: fmt.Sprintf("repo%d", i), MainBranch: "main"}
	}
	report, err := countPullRequests(t, repos, func(w http.ResponseWriter, r *http.Request) {
		calls <- r.URL.Path
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"type":"error","error":{"message":"Your credentials lack one or more required privilege scopes."}}`)
	})
	if err == nil || len(calls) > pullrequests.Workers {
		t.Errorf("error = %v after %d requests, want at most one for each worker", err, len(calls))
	}
	for key, count := range report.Repositories {
		if !strings.Contains(count.Unavailable, "privilege scopes") {
			t.Errorf("%s = %+v", key, count)
		}
	}
}

func TestCountPullRequestsStopsWhenTheSamePageComesBack(t *testing.T) {
	report, err := countPullRequests(t, []ProjectBranch{{ProjectKey: "SHOP", RepoSlug: "api", MainBranch: "main"}}, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"next":"http://%s%s?page=2","values":[%s]}`, r.Host, r.URL.Path, bitbucketItem("2026-11-02", "null"))
	})
	if count := report.Repositories["SHOP__api__main"]; err != nil || count.Unavailable != pullrequests.ErrSamePage.Error() {
		t.Errorf("count = %+v, error = %v", count, err)
	}
}
