package getgithub

import (
	"encoding/json"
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

const (
	humanAuthor = `{"__typename":"User","login":"ana"}`
	botAuthor   = `{"__typename":"Bot","login":"renovate"}`
)

func pullRequestWindow() utils.PullRequestWindow {
	return utils.LastFullMonths(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC))
}

// countPullRequests runs the count against a server that answers with respond.
func countPullRequests(t *testing.T, names []string, respond http.HandlerFunc) (utils.PullRequestReport, error) {
	t.Helper()
	server := httptest.NewServer(respond)
	t.Cleanup(server.Close)
	repos := make([]ProjectBranch, 0, len(names))
	keys := make([]string, 0, len(names))
	for _, name := range names {
		repo := ProjectBranch{Org: "acme", RepoSlug: name, MainBranch: "main"}
		repos, keys = append(repos, repo), append(keys, repo.Key())
	}
	config := map[string]interface{}{"Url": server.URL + "/", "AccessToken": "secret"}
	return pullrequests.Start(pullrequests.NewTally(pullRequestWindow(), keys), CountPullRequests(config, repos)).Wait()
}

func githubPage(next string, nodes ...string) string {
	return fmt.Sprintf(`{"pullRequests":{"pageInfo":{"hasNextPage":%t,"endCursor":%q},"nodes":[%s]}}`, next != "", next, strings.Join(nodes, ","))
}

func githubNode(created, author string) string {
	return fmt.Sprintf(`{"createdAt":"%sT10:00:00Z","author":%s}`, created, author)
}

func variablesOf(t *testing.T, r *http.Request) map[string]any {
	var query struct {
		Variables map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&query); err != nil {
		t.Error(err)
	}
	return query.Variables
}

func TestCountPullRequestsReadsEveryPage(t *testing.T) {
	var calls atomic.Int32
	report, err := countPullRequests(t, []string{"api", "web", "private"}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/graphql" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("request to %s with %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		variables := variablesOf(t, r)
		if calls.Add(1) == 1 {
			fmt.Fprintf(w, `{"data":{"r0":%s,"r1":%s,"r2":null},"errors":[{"type":"FORBIDDEN","path":["r2","pullRequests"],"message":"no access"}]}`,
				githubPage("next", githubNode("2026-12-20", humanAuthor), githubNode("2026-11-20", humanAuthor), githubNode("2026-11-19", botAuthor)),
				githubPage("more", githubNode("2026-10-01", "null"), githubNode("2025-11-30", humanAuthor))) // reaches back past the window
			return
		}
		if variables["n0"] != "api" || variables["c0"] != "next" || variables["n1"] != nil {
			t.Errorf("second query asks for %v", variables)
		}
		fmt.Fprintf(w, `{"data":{"r0":%s}}`, githubPage("", githubNode("2025-12-01", humanAuthor)))
	})
	if err != nil || calls.Load() != 2 {
		t.Fatalf("error = %v after %d calls", err, calls.Load())
	}
	api, web, private := report.Repositories["acme__api__main"], report.Repositories["acme__web__main"], report.Repositories["acme__private__main"]
	if api.Total() != 2 || api.Months[0] != 1 || api.Months[11] != 1 || api.Bots["renovate"] != 1 {
		t.Errorf("api = %+v", api)
	}
	if web.Total() != 1 || web.Months[10] != 1 {
		t.Errorf("web = %+v", web)
	}
	if private.Unavailable != "no access" {
		t.Errorf("private = %+v", private)
	}
}

func TestCountPullRequestsAsksForManyRepositoriesAtOnce(t *testing.T) {
	names := make([]string, 45)
	for i := range names {
		names[i] = fmt.Sprintf("repo%d", i)
	}
	var calls atomic.Int32
	report, err := countPullRequests(t, names, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var parts []string
		for i := range len(variablesOf(t, r)) / 3 {
			parts = append(parts, fmt.Sprintf(`"r%d":%s`, i, githubPage("", githubNode("2026-05-05", humanAuthor))))
		}
		fmt.Fprintf(w, `{"data":{%s}}`, strings.Join(parts, ","))
	})
	if err != nil || calls.Load() != 3 {
		t.Errorf("error = %v, %d calls for 45 repositories, want 3", err, calls.Load())
	}
	for key, count := range report.Repositories {
		if count.Total() != 1 {
			t.Errorf("%s = %+v", key, count)
		}
	}
}

func TestCountPullRequestsStopsWhenGitHubRefuses(t *testing.T) {
	tests := []struct{ name, reply string }{
		{"in the reply", `{"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`},
		{"without a type", `{"data":null,"errors":[{"message":"You have exceeded a secondary rate limit"}]}`},
		{"as a message", `{"message":"You have exceeded a secondary rate limit"}`},
		{"beside data", `{"data":{"r0":null},"errors":[{"type":"RATE_LIMIT","message":"API rate limit exceeded"}]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			report, err := countPullRequests(t, []string{"api"}, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				io.WriteString(w, tt.reply)
			})
			if err == nil || calls.Load() != 1 || !strings.Contains(report.Repositories["acme__api__main"].Unavailable, "API limit was reached") {
				t.Errorf("error = %v after %d calls, report = %+v", err, calls.Load(), report)
			}
		})
	}
}

func TestCountPullRequestsStopsWhenEveryQueryFails(t *testing.T) {
	names := make([]string, 1000)
	for i := range names {
		names[i] = fmt.Sprintf("repo%d", i)
	}
	for name, tt := range map[string]struct {
		status, most int
		body         string
	}{
		"no such address":               {http.StatusNotFound, pullrequests.Workers, ""},
		"address not on the allow list": {http.StatusForbidden, pullrequests.Workers, `{"message":"not permitted"}`},
		"server down":                   {http.StatusBadGateway, 50, ""},
		"every query fails":             {http.StatusOK, 30, `{"errors":[{"message":"Something went wrong"}]}`},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			_, err := countPullRequests(t, names, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.body)
			})
			if err == nil || int(calls.Load()) > tt.most {
				t.Errorf("error = %v after %d requests, want at most %d", err, calls.Load(), tt.most)
			}
		})
	}
}

func TestCountPullRequestsDoesNotShowPartOfACount(t *testing.T) {
	report, err := countPullRequests(t, []string{"api"}, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"data":{"r0":%s},"errors":[{"path":["r0","pullRequests","nodes",1],"message":"timed out"}]}`,
			githubPage("next", githubNode("2026-11-20", humanAuthor), "null"))
	})
	if api := report.Repositories["acme__api__main"]; err != nil || api.Unavailable != "timed out" || api.Total() != 0 {
		t.Errorf("api = %+v, error = %v", api, err)
	}
}

func TestCountPullRequestsSplitsAQueryTheServerCannotAnswer(t *testing.T) {
	report, err := countPullRequests(t, []string{"api", "web", "huge"}, func(w http.ResponseWriter, r *http.Request) {
		variables := variablesOf(t, r)
		switch {
		case len(variables) > 3:
			w.WriteHeader(http.StatusBadGateway)
		case variables["n0"] == "huge":
			io.WriteString(w, `{"errors":[{"message":"Something went wrong"}]}`)
		default:
			fmt.Fprintf(w, `{"data":{"r0":%s}}`, githubPage("", githubNode("2026-05-05", humanAuthor)))
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Repositories["acme__api__main"].Total() != 1 || report.Repositories["acme__web__main"].Total() != 1 ||
		report.Repositories["acme__huge__main"].Unavailable != "Something went wrong" {
		t.Errorf("report = %+v", report.Repositories)
	}
}

func TestCountPullRequestsReportsAnEmptyReply(t *testing.T) {
	report, err := countPullRequests(t, []string{"api"}, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{}`) })
	if err != nil || !strings.Contains(report.Repositories["acme__api__main"].Unavailable, "empty reply") {
		t.Errorf("error = %v, report = %+v", err, report)
	}
	report, _ = countPullRequests(t, []string{"api"}, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"data":{"r0":null}}`) })
	if report.Repositories["acme__api__main"].Unavailable == "" {
		t.Error("a repository missing from the reply has a count")
	}
}

func TestGraphQLAddress(t *testing.T) {
	for address, want := range map[string]string{
		"https://api.github.com/":        "https://api.github.com/graphql",
		"https://github.example.com/":    "https://github.example.com/api/graphql",
		"https://api.acme.ghe.com/":      "https://api.acme.ghe.com/graphql",
		"https://github.example.com:444": "https://github.example.com:444/api/graphql",
	} {
		_, client := initializeGithubClient(map[string]interface{}{"Url": address, "AccessToken": "x"})
		if got := graphQLAddress(client); got != want {
			t.Errorf("GraphQL address for %s = %s, want %s", address, got, want)
		}
	}
}

func TestCountPullRequestsStopsWhenTheSamePageComesBack(t *testing.T) {
	report, err := countPullRequests(t, []string{"api"}, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"data":{"r0":%s}}`, githubPage("same", githubNode("2026-11-20", humanAuthor)))
	})
	if count := report.Repositories["acme__api__main"]; err != nil || count.Unavailable != pullrequests.ErrSamePage.Error() {
		t.Errorf("count = %+v, error = %v", count, err)
	}
}
