package getazure

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/pullrequests"
	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

// pullRequestsPerPage is the largest page Azure DevOps sends.
const pullRequestsPerPage = 1000

// Key is the repository's identity across the results.
func (b ProjectBranch) Key() string {
	project := b.ProjectKey
	if project == "" {
		project = b.RepoSlug
	}
	return utils.DeselectionKey(project, b.RepoSlug, b.MainBranch)
}

type azurePullRequest struct {
	ID         int `json:"pullRequestId"`
	Repository struct {
		Name string `json:"name"`
	} `json:"repository"`
	CreationDate time.Time `json:"creationDate"`
	CreatedBy    struct {
		DisplayName string `json:"displayName"`
		UniqueName  string `json:"uniqueName"`
		Descriptor  string `json:"descriptor"`
	} `json:"createdBy"`
}

// bot returns the name of the pipeline or application that opened the pull request. Azure
// DevOps has no bot accounts: a bot that signs in as a person cannot be told from one.
func (pr azurePullRequest) bot() string {
	service := strings.HasPrefix(pr.CreatedBy.UniqueName, `Build\`) || // a pipeline's own identity
		strings.HasPrefix(pr.CreatedBy.Descriptor, "svc.") ||
		strings.HasPrefix(pr.CreatedBy.Descriptor, "aadsp.") // an Entra application
	if !service {
		return ""
	}
	return pr.CreatedBy.DisplayName
}

// CountPullRequests returns the function that counts the repositories' pull requests. They
// are listed project by project, whatever the number of repositories in it.
func CountPullRequests(platformConfig map[string]interface{}, repos []ProjectBranch) pullrequests.CountFunc {
	username, token := stringOrEmpty(platformConfig["Users"]), stringOrEmpty(platformConfig["AccessToken"])
	counter := pullRequestCounter{
		address: azureAPIURL(platformConfig),
		client:  &pullrequests.Client{Authorize: func(req *http.Request) { req.SetBasicAuth(username, token) }},
	}
	projects := map[string]map[string]string{} // project, repository in lower case, key
	names := []string{}
	for _, repo := range repos {
		if projects[repo.ProjectKey] == nil {
			projects[repo.ProjectKey] = map[string]string{}
			names = append(names, repo.ProjectKey)
		}
		projects[repo.ProjectKey][strings.ToLower(repo.RepoSlug)] = repo.Key()
	}
	return func(ctx context.Context, tally *pullrequests.Tally) error {
		return pullrequests.ForEach(ctx, names, func(ctx context.Context, project string) error {
			keys := make([]string, 0, len(projects[project]))
			for _, key := range projects[project] {
				keys = append(keys, key)
			}
			return tally.Settle(counter.countProject(ctx, tally, project, projects[project]), keys...)
		})
	}
}

type pullRequestCounter struct {
	client  *pullrequests.Client
	address string
}

// countProject adds every pull request of a project's repositories.
func (c pullRequestCounter) countProject(ctx context.Context, tally *pullrequests.Tally, project string, keys map[string]string) error {
	window := tally.Window()
	query := url.Values{
		"searchCriteria.status":             {"all"},
		"searchCriteria.queryTimeRangeType": {"created"},
		"searchCriteria.minTime":            {window.Start.Format(time.RFC3339)},
		"searchCriteria.maxTime":            {window.End.Format(time.RFC3339)},
		"$top":                              {strconv.Itoa(pullRequestsPerPage)},
		"api-version":                       {"5.1"}, // the oldest supported server's
	}
	// One opened meanwhile moves the others to the next page, where they appear again.
	seen := map[int]bool{}
	repeated := 0 // pages in a row without a new one
	// Read until a page is empty: a server may send fewer than it was asked for.
	for skip := 0; ; {
		query.Set("$skip", strconv.Itoa(skip))
		var page struct {
			Value []azurePullRequest `json:"value"`
		}
		address := fmt.Sprintf("%s/%s/_apis/git/pullrequests?%s", c.address, url.PathEscape(project), query.Encode())
		if err := c.client.Get(ctx, address, &page); err != nil {
			return err
		}
		older, known := 0, len(seen)
		for _, pr := range page.Value {
			if !seen[pr.ID] {
				seen[pr.ID] = true
				tally.Add(keys[strings.ToLower(pr.Repository.Name)], pullrequests.PullRequest{Created: pr.CreationDate, Bot: pr.bot()})
			}
			if pr.CreationDate.Before(window.Start) {
				older++
			}
		}
		// A server too old to know minTime sends its whole history, the newest first.
		if older == len(page.Value) {
			return nil
		}
		repeated++
		if len(seen) > known {
			repeated = 0
		}
		if repeated > 1 {
			return pullrequests.ErrSamePage
		}
		skip += len(page.Value)
	}
}
