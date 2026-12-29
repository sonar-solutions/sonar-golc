package getazure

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

func countPullRequests(t *testing.T, respond http.HandlerFunc) (utils.PullRequestReport, error) {
	t.Helper()
	server := httptest.NewServer(respond)
	t.Cleanup(server.Close)
	// Other tests turn on NTLM, which holds the credentials back until the server asks.
	client := utils.HTTPClient
	utils.HTTPClient = server.Client()
	t.Cleanup(func() { utils.HTTPClient = client })
	repos := []ProjectBranch{
		{ProjectKey: "My Shop", RepoSlug: "Api", MainBranch: "main"},
		{ProjectKey: "My Shop", RepoSlug: "web", MainBranch: "main"},
		{ProjectKey: "Other", RepoSlug: "web", MainBranch: "main"},
	}
	keys := make([]string, 0, len(repos))
	for _, repo := range repos {
		keys = append(keys, repo.Key())
	}
	window := utils.LastFullMonths(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC))
	config := map[string]interface{}{"Url": server.URL + "/", "Organization": "DefaultCollection", "Users": "", "AccessToken": "secret"}
	return pullrequests.Start(pullrequests.NewTally(window, keys), CountPullRequests(config, repos)).Wait()
}

func azurePage(items ...string) string {
	return fmt.Sprintf(`{"count":%d,"value":[%s]}`, len(items), strings.Join(items, ","))
}

var azureID atomic.Int32

func azureItem(repo, created, author string) string {
	return fmt.Sprintf(`{"pullRequestId":%d,"repository":{"name":%q},"creationDate":"%sT10:00:00.1234567Z","createdBy":{%s}}`, azureID.Add(1), repo, created, author)
}

const azurePerson = `"displayName":"Ana","uniqueName":"ana@example.com","descriptor":"aad.abc"`

func TestCountPullRequestsListsEachProject(t *testing.T) {
	report, err := countPullRequests(t, func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if _, token, _ := r.BasicAuth(); token != "secret" {
			t.Errorf("token = %q", token)
		}
		if query.Get("searchCriteria.status") != "all" || query.Get("searchCriteria.queryTimeRangeType") != "created" ||
			query.Get("searchCriteria.minTime") != "2025-12-01T00:00:00Z" || query.Get("searchCriteria.maxTime") != "2026-12-01T00:00:00Z" {
			t.Errorf("query = %v", query)
		}
		switch r.URL.Path + " " + query.Get("$skip") {
		case "/DefaultCollection/My Shop/_apis/git/pullrequests 0":
			io.WriteString(w, azurePage(azureItem("api", "2026-11-20", azurePerson), azureItem("web", "2026-11-19", azurePerson),
				azureItem("web", "2026-11-18", `"displayName":"Shop Build Service","uniqueName":"Build\\5f0e"`),
				azureItem("disabled", "2026-11-17", azurePerson)))
		case "/DefaultCollection/My Shop/_apis/git/pullrequests 4": // fewer than asked for were sent
			io.WriteString(w, azurePage(azureItem("api", "2025-12-02", azurePerson),
				azureItem("api", "2025-12-02", `"displayName":"Updater","uniqueName":"x","descriptor":"aadsp.abc"`)))
		case "/DefaultCollection/My Shop/_apis/git/pullrequests 6":
			io.WriteString(w, azurePage())
		case "/DefaultCollection/Other/_apis/git/pullrequests 0":
			w.WriteHeader(http.StatusForbidden)
		default:
			t.Errorf("unexpected request: %s", r.URL)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	api, web := report.Repositories["My Shop__Api__main"], report.Repositories["My Shop__web__main"]
	if api.Total() != 2 || api.Months[0] != 1 || api.Months[11] != 1 || api.Bots["Updater"] != 1 {
		t.Errorf("api = %+v", api)
	}
	if web.Total() != 1 || web.Bots["Shop Build Service"] != 1 {
		t.Errorf("web = %+v", web)
	}
	if other := report.Repositories["Other__web__main"]; !strings.Contains(other.Unavailable, "cannot read pull requests") {
		t.Errorf("other = %+v", other)
	}
}

func TestCountPullRequestsStopsAtTheStartOfTheWindow(t *testing.T) {
	report, err := countPullRequests(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("$skip") == "0" {
			io.WriteString(w, azurePage(azureItem("web", "2026-01-20", azurePerson), azureItem("web", "2019-01-20", azurePerson)))
			return
		}
		if r.URL.Query().Get("$skip") != "2" {
			t.Errorf("asked for older ones still: %s", r.URL)
		}
		io.WriteString(w, azurePage(azureItem("web", "2018-01-20", azurePerson))) // a server that ignores minTime
	})
	if web := report.Repositories["Other__web__main"]; err != nil || web.Total() != 1 {
		t.Errorf("web = %+v, error = %v", web, err)
	}
}

func TestCountPullRequestsStopsWhenAzureRefuses(t *testing.T) {
	report, err := countPullRequests(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) })
	if err == nil || !strings.Contains(report.Repositories["Other__web__main"].Unavailable, "API limit") {
		t.Errorf("error = %v, report = %+v", err, report)
	}
}

func TestCountPullRequestsCountsOneThatMovesToTheNextPageOnce(t *testing.T) {
	moved := azureItem("web", "2026-05-20", azurePerson)
	report, err := countPullRequests(t, func(w http.ResponseWriter, r *http.Request) {
		if skip := r.URL.Query().Get("$skip"); skip == "0" || skip == "1" {
			io.WriteString(w, azurePage(moved))
			return
		}
		io.WriteString(w, azurePage())
	})
	if web := report.Repositories["Other__web__main"]; err != nil || web.Total() != 1 {
		t.Errorf("web = %+v, error = %v", web, err)
	}
}

func TestKeyWithoutAProject(t *testing.T) {
	if key := (ProjectBranch{RepoSlug: "web", MainBranch: "main"}).Key(); key != "web__web__main" {
		t.Errorf("key = %q", key)
	}
}

func TestCountPullRequestsStopsWhenTheSamePageComesBack(t *testing.T) {
	page := azurePage(azureItem("web", "2026-11-20", azurePerson))
	report, err := countPullRequests(t, func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, page)
	})
	if count := report.Repositories["Other__web__main"]; err != nil || count.Unavailable != pullrequests.ErrSamePage.Error() {
		t.Errorf("count = %+v, error = %v", count, err)
	}
}
