package getgitlab

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/pullrequests"
	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

const (
	apiKey  = "acme~backend__API__main"
	webKey  = "acme__web__main"
	person  = `{"username":"ana","bot":false}`
	machine = `{"username":"renovate","bot":true}`
)

type mergeRequestVariables struct {
	Path, Cursor string
	From, To     time.Time
}

func countMergeRequests(t *testing.T, respond func(w http.ResponseWriter, query string, variables mergeRequestVariables)) (utils.PullRequestReport, error) {
	t.Helper()
	return countMergeRequestsOf(t, []ProjectBranch{
		{Org: "acme", Namespace: "acme/backend/api", RepoSlug: "API", MainBranch: "main"},
		{Org: "acme", Namespace: "acme/web", RepoSlug: "web", MainBranch: "main"},
	}, respond)
}

func countMergeRequestsOf(t *testing.T, repos []ProjectBranch, respond func(w http.ResponseWriter, query string, variables mergeRequestVariables)) (utils.PullRequestReport, error) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query     string
			Variables mergeRequestVariables
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if r.URL.Path != "/api/graphql" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("request to %s with %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		respond(w, body.Query, body.Variables)
	}))
	t.Cleanup(server.Close)
	keys := make([]string, 0, len(repos))
	for _, repo := range repos {
		keys = append(keys, repo.Key())
	}
	window := utils.LastFullMonths(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC))
	config := map[string]interface{}{"Url": server.URL, "AccessToken": "secret"}
	return pullrequests.Start(pullrequests.NewTally(window, keys), CountPullRequests(config, repos)).Wait()
}

func mergeRequestPage(next string, nodes ...string) string {
	return fmt.Sprintf(`{"data":{"owner":{"mergeRequests":{"pageInfo":{"hasNextPage":%t,"endCursor":%q},"nodes":[%s]}}}}`, next != "", next, strings.Join(nodes, ","))
}

func mergeRequestNode(created, author, project string) string {
	return fmt.Sprintf(`{"createdAt":"%sT10:00:00Z","author":%s,"project":{"fullPath":%q}}`, created, author, project)
}

func TestCountPullRequestsListsTheWholeGroup(t *testing.T) {
	var calls atomic.Int32
	report, err := countMergeRequests(t, func(w http.ResponseWriter, _ string, v mergeRequestVariables) {
		calls.Add(1)
		if v.Path != "acme" {
			t.Errorf("group = %q", v.Path)
		}
		if v.Cursor == "" {
			io.WriteString(w, mergeRequestPage("next",
				mergeRequestNode("2026-12-01", person, "acme/web"), // the limits asked for are a second wider
				mergeRequestNode("2026-11-02", person, "acme/Backend/api"),
				mergeRequestNode("2026-02-02", machine, "acme/web")))
			return
		}
		io.WriteString(w, mergeRequestPage("",
			mergeRequestNode("2025-12-05", "null", "acme/web"),
			mergeRequestNode("2025-12-04", `{"username":"project_12_bot_ab","bot":true}`, "acme/web"),
			mergeRequestNode("2025-12-03", person, "acme/archived")))
	})
	if err != nil || calls.Load() != 2 {
		t.Fatalf("error = %v after %d calls", err, calls.Load())
	}
	api, web := report.Repositories[apiKey], report.Repositories[webKey]
	if api.Total() != 1 || api.Months[11] != 1 || api.ByBots() != 0 {
		t.Errorf("api = %+v", api)
	}
	if web.Total() != 1 || web.Months[0] != 1 || web.Bots["renovate"] != 1 || web.Bots["project_12_bot_ab"] != 1 {
		t.Errorf("web = %+v", web)
	}
	if len(report.Repositories) != 2 {
		t.Errorf("repositories = %v", report.Repositories)
	}
}

func TestCountPullRequestsReadsABusyGroupMonthByMonth(t *testing.T) {
	var mu sync.Mutex
	months := map[string]int{}
	report, err := countMergeRequests(t, func(w http.ResponseWriter, _ string, v mergeRequestVariables) {
		if v.To.Sub(v.From) > 40*24*time.Hour {
			// The first page covers two days of a whole year.
			io.WriteString(w, mergeRequestPage("next", mergeRequestNode("2026-11-30", person, "acme/web"), mergeRequestNode("2026-11-29", person, "acme/web")))
			return
		}
		month := v.From.Add(time.Hour)
		mu.Lock()
		months[month.Format("2006-01")+v.Cursor]++
		mu.Unlock()
		if v.Cursor == "" {
			next := ""
			if month.Month() == time.November {
				next = "+"
			}
			io.WriteString(w, mergeRequestPage(next, mergeRequestNode(month.Format("2006-01")+"-15", person, "acme/web"),
				mergeRequestNode(month.AddDate(0, 1, 0).Format("2006-01")+"-01", person, "acme/web"))) // belongs to the next month's list
			return
		}
		io.WriteString(w, mergeRequestPage("", mergeRequestNode("2026-11-02", person, "acme/web")))
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(months) != 13 {
		t.Errorf("lists read: %v, want one for each month and a second page for November", months)
	}
	if web := report.Repositories[webKey]; web.Total() != 13 || web.Months[11] != 2 || web.Months[0] != 1 {
		t.Errorf("web = %+v", web)
	}
}

func TestCountPullRequestsOnAServerThatDoesNotKnowBots(t *testing.T) {
	report, err := countMergeRequests(t, func(w http.ResponseWriter, query string, _ mergeRequestVariables) {
		if strings.Contains(query, "username bot") {
			io.WriteString(w, `{"errors":[{"message":"Field 'bot' doesn't exist on type 'User'"}]}`)
			return
		}
		io.WriteString(w, mergeRequestPage("", mergeRequestNode("2026-11-02", `{"username":"ana"}`, "acme/web"),
			mergeRequestNode("2026-11-02", `{"username":"group_7_bot"}`, "acme/web")))
	})
	if web := report.Repositories[webKey]; err != nil || web.Total() != 1 || web.Bots["group_7_bot"] != 1 {
		t.Errorf("web = %+v, error = %v", web, err)
	}
}

func TestCountPullRequestsFailures(t *testing.T) {
	tests := []struct {
		name    string
		respond func(w http.ResponseWriter)
		says    string
		stops   bool
	}{
		{"limit", func(w http.ResponseWriter) { w.WriteHeader(http.StatusTooManyRequests) }, "API limit", true},
		{"group not readable", func(w http.ResponseWriter) { io.WriteString(w, `{"data":{"owner":null}}`) }, "cannot read the merge requests of the group", false},
		{"query refused", func(w http.ResponseWriter) { io.WriteString(w, `{"errors":[{"message":"Request timed out"}]}`) }, "Request timed out", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report, err := countMergeRequests(t, func(w http.ResponseWriter, _ string, _ mergeRequestVariables) { tt.respond(w) })
			if (err != nil) != tt.stops {
				t.Errorf("error = %v", err)
			}
			if got := report.Repositories[apiKey].Unavailable; !strings.Contains(got, tt.says) {
				t.Errorf("reason = %q, want one saying %q", got, tt.says)
			}
		})
	}
}

func TestCountPullRequestsFailsOnALaterPage(t *testing.T) {
	for _, first := range []string{"2026-11-30", "2025-12-10"} { // busy, read by month; quiet, read in one go
		report, err := countMergeRequests(t, func(w http.ResponseWriter, _ string, v mergeRequestVariables) {
			if v.Cursor == "" {
				io.WriteString(w, mergeRequestPage("next", mergeRequestNode(first, person, "acme/web")))
				return
			}
			io.WriteString(w, `{"errors":[{"message":"Request timed out"}]}`)
		})
		if web := report.Repositories[webKey]; err != nil || web.Unavailable != "Request timed out" || web.Total() != 0 {
			t.Errorf("web = %+v, error = %v: part of a count must not be shown", web, err)
		}
	}
}

func TestCountPullRequestsOfAProjectSharedWithTheGroup(t *testing.T) {
	report, err := countMergeRequestsOf(t, []ProjectBranch{
		{Org: "acme", Namespace: "acme/web", RepoSlug: "web", MainBranch: "main"},
		{Org: "acme", Namespace: "acme-tools/lib", RepoSlug: "lib", MainBranch: "main"},
	}, func(w http.ResponseWriter, query string, v mergeRequestVariables) {
		switch {
		case v.Path == "acme" && strings.Contains(query, "owner:group(") && strings.Contains(query, "includeSubgroups:true"):
			io.WriteString(w, mergeRequestPage("", mergeRequestNode("2026-11-02", person, "acme/web")))
		case v.Path == "acme-tools/lib" && strings.Contains(query, "owner:project(") && !strings.Contains(query, "includeSubgroups"):
			io.WriteString(w, mergeRequestPage("", mergeRequestNode("2026-11-02", person, "acme-tools/lib"), mergeRequestNode("2026-11-01", person, "acme-tools/lib")))
		default:
			t.Errorf("unexpected query for %s: %s", v.Path, query)
		}
	})
	if err != nil || report.Repositories["acme__web__main"].Total() != 1 || report.Repositories["acme-tools__lib__main"].Total() != 2 {
		t.Errorf("report = %+v, error = %v", report.Repositories, err)
	}
}

// A project of one scanned group can be found through another group it is shared with. Its
// own group lists it too.
func TestCountPullRequestsCountsAProjectFoundThroughAnotherGroupOnce(t *testing.T) {
	repos := []ProjectBranch{
		{Org: "acme", Namespace: "acme/web", RepoSlug: "web", MainBranch: "main"},
		{Org: "tools", Namespace: "acme/lib", RepoSlug: "lib", MainBranch: "main"},
	}
	for range 20 { // the owners are asked in any order
		report, err := countMergeRequestsOf(t, repos, func(w http.ResponseWriter, _ string, v mergeRequestVariables) {
			nodes := []string{mergeRequestNode("2026-11-02", person, "acme/lib")}
			if v.Path == "acme" {
				nodes = append(nodes, mergeRequestNode("2026-11-02", person, "acme/web"))
			}
			io.WriteString(w, mergeRequestPage("", nodes...))
		})
		if err != nil || report.Repositories[webKey].Total() != 1 || report.Repositories["acme__lib__main"].Total() != 1 {
			t.Fatalf("report = %+v, error = %v", report.Repositories, err)
		}
	}
}

func TestCountPullRequestsOfOneProjectDoesNotReadItsGroup(t *testing.T) {
	report, err := countMergeRequestsOf(t, []ProjectBranch{{Org: "acme", Namespace: "acme/web", RepoSlug: "web", MainBranch: "main"}},
		func(w http.ResponseWriter, _ string, v mergeRequestVariables) {
			if v.Path != "acme/web" {
				t.Errorf("asked about %s", v.Path)
			}
			io.WriteString(w, mergeRequestPage("", mergeRequestNode("2026-11-02", person, "acme/web")))
		})
	if err != nil || report.Repositories[webKey].Total() != 1 {
		t.Errorf("report = %+v, error = %v", report.Repositories, err)
	}
}

func TestCountPullRequestsStopsWhenTheSamePageComesBack(t *testing.T) {
	report, err := countMergeRequests(t, func(w http.ResponseWriter, _ string, _ mergeRequestVariables) {
		io.WriteString(w, mergeRequestPage("same", mergeRequestNode("2025-12-10", person, "acme/web")))
	})
	if count := report.Repositories[webKey]; err != nil || count.Unavailable != pullrequests.ErrSamePage.Error() {
		t.Errorf("count = %+v, error = %v", count, err)
	}
}
