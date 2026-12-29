package getbibucketdc

import (
	"context"
	"errors"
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
		CreatedDate int64 `json:"createdDate"` // milliseconds
		UpdatedDate int64 `json:"updatedDate"`
		Author      struct {
			User struct {
				Type        string `json:"type"`
				DisplayName string `json:"displayName"`
			} `json:"user"`
		} `json:"author"`
	} `json:"values"`
	IsLastPage    bool `json:"isLastPage"`
	NextPageStart int  `json:"nextPageStart"`
}

// CountPullRequests returns the function that counts the repositories' pull requests, one
// repository at a time.
func CountPullRequests(platformConfig map[string]interface{}, repos []ProjectBranch) pullrequests.CountFunc {
	token, _ := platformConfig["AccessToken"].(string)
	client := &pullrequests.Client{Authorize: func(req *http.Request) {
		req.Header.Set("Authorization", tokenOpt+token)
	}}
	base := fmt.Sprintf("%s%s%s/projects/", utils.ServerURL(platformConfig["Url"].(string)), platformConfig["Baseapi"], platformConfig["Apiver"])

	return func(ctx context.Context, tally *pullrequests.Tally) error {
		return pullrequests.ForEach(ctx, repos, func(ctx context.Context, repo ProjectBranch) error {
			return tally.Settle(countRepository(ctx, client, tally, base, repo), repo.Key())
		})
	}
}

// countRepository adds the pull requests of a repository, from the newest back to the start
// of the window: the server cannot be asked for a period.
func countRepository(ctx context.Context, client *pullrequests.Client, tally *pullrequests.Tally, base string, repo ProjectBranch) error {
	address := fmt.Sprintf("%s%s/repos/%s/pull-requests?state=ALL&order=NEWEST&limit=1000&start=",
		base, url.PathEscape(repo.ProjectKey), url.PathEscape(repo.RepoSlug))
	for start := 0; ; {
		var page pullRequestPage
		err := client.Get(ctx, fmt.Sprint(address, start), &page)
		var refused *pullrequests.RequestError
		if errors.As(err, &refused) && refused.Status == http.StatusUnauthorized && !pullrequests.GaveUp(err) {
			// Bitbucket answers this about one repository the token may not read, too.
			return fmt.Errorf("the access token cannot read its pull requests (HTTP %d)", refused.Status)
		}
		if err != nil {
			return err
		}
		for _, value := range page.Values {
			pr := pullrequests.PullRequest{Created: time.UnixMilli(value.CreatedDate)}
			if value.Author.User.Type == "SERVICE" {
				pr.Bot = value.Author.User.DisplayName
			}
			tally.Add(repo.Key(), pr)
		}
		if page.IsLastPage || len(page.Values) == 0 || page.NextPageStart <= start {
			return nil
		}
		// The date of the last change is never before the creation, so this is right
		// whichever of the two the server sorts by.
		last := page.Values[len(page.Values)-1]
		if time.UnixMilli(last.UpdatedDate).Before(tally.Window().Start) {
			return nil
		}
		start = page.NextPageStart
	}
}
