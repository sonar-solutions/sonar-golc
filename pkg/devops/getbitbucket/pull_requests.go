package getbibucket

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/pullrequests"
	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

// Key is the repository's identity across the results.
func (b ProjectBranch) Key() string {
	project := b.ProjectKey
	if project == "" {
		project = b.Org
	}
	return utils.DeselectionKey(project, b.RepoSlug, b.MainBranch)
}

type pullRequestPage struct {
	Values []struct {
		CreatedOn time.Time `json:"created_on"`
		Author    *struct {
			Type        string `json:"type"`
			DisplayName string `json:"display_name"`
		} `json:"author"`
	} `json:"values"`
	Next string `json:"next"`
}

// CountPullRequests returns the function that counts the repositories' pull requests.
//
// Bitbucket Cloud can only list them one repository at a time, and allows about a thousand
// requests per hour, so the repositories nobody touched in the period are not asked about.
// Opening a pull request does not count as touching one: those opened in such a repository
// from a fork or an old branch, and never merged, are missed.
func CountPullRequests(platformConfig map[string]interface{}, repos []ProjectBranch) pullrequests.CountFunc {
	token, _ := platformConfig["AccessToken"].(string)
	users, _ := platformConfig["Users"].(string)
	client := &pullrequests.Client{Authorize: func(req *http.Request) {
		req.Header.Set("Authorization", getAuthHeader(users, token))
	}}
	base := fmt.Sprintf("%s%s/repositories/%s/", utils.ServerURL(platformConfig["Url"].(string)), platformConfig["Apiver"], platformConfig["Workspace"])

	return func(ctx context.Context, tally *pullrequests.Tally) error {
		return pullrequests.ForEach(ctx, repos, func(ctx context.Context, repo ProjectBranch) error {
			if !repo.UpdatedOn.IsZero() && repo.UpdatedOn.Before(tally.Window().Start) {
				tally.Done(repo.Key())
				return nil
			}
			return tally.Settle(countRepository(ctx, client, tally, base, repo), repo.Key())
		})
	}
}

// countRepository adds every pull request of a repository.
func countRepository(ctx context.Context, client *pullrequests.Client, tally *pullrequests.Tally, base string, repo ProjectBranch) error {
	window := tally.Window()
	query := url.Values{
		// Without the states, only the open ones are listed.
		"state":   {"OPEN", "MERGED", "DECLINED", "SUPERSEDED"},
		"q":       {fmt.Sprintf("created_on >= %s AND created_on < %s", window.Start.Format(time.RFC3339), window.End.Format(time.RFC3339))},
		"pagelen": {"50"},
		"fields":  {"next,values.created_on,values.author.type,values.author.display_name"},
	}
	next := base + url.PathEscape(repo.RepoSlug) + "/pullrequests?" + query.Encode()
	for next != "" {
		var page pullRequestPage
		if err := client.Get(ctx, next, &page); err != nil {
			return err
		}
		for _, value := range page.Values {
			pr := pullrequests.PullRequest{Created: value.CreatedOn}
			if value.Author != nil && value.Author.Type == "app_user" {
				pr.Bot = value.Author.DisplayName
			}
			tally.Add(repo.Key(), pr)
		}
		if page.Next == next {
			return pullrequests.ErrSamePage
		}
		next = page.Next
	}
	return nil
}
