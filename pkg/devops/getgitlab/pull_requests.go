package getgitlab

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/pullrequests"
	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

// Key is the project's identity across the results.
func (b ProjectBranch) Key() string {
	return utils.DeselectionKey(utils.GitLabGroup(b.Org, b.Namespace), b.RepoSlug, b.MainBranch)
}

// The users GitLab creates for project and group access tokens, for servers that do not
// say which users are bots.
var tokenUser = regexp.MustCompile(`^(project|group)_\d+_bot(\d*|_\w+)$`)

// owner is where merge requests are listed: a whole group, or a single project.
type owner struct {
	kind mergeRequestsOf
	path string
}

type mergeRequestsOf string

const (
	ofGroup   mergeRequestsOf = "group"
	ofProject mergeRequestsOf = "project"
)

// mergeRequestQuery is completed with the kind of owner and what only that kind takes.
const mergeRequestQuery = `query($path:ID!,$from:Time,$to:Time,$cursor:String){owner:%s(fullPath:$path){
mergeRequests(%screatedAfter:$from,createdBefore:$to,sort:CREATED_DESC,first:100,after:$cursor){
pageInfo{hasNextPage endCursor}nodes{createdAt author{username bot}project{fullPath}}}}}`

type mergeRequest struct {
	CreatedAt time.Time `json:"createdAt"`
	Author    *struct {
		Username string `json:"username"`
		Bot      bool   `json:"bot"`
	} `json:"author"`
	Project struct {
		FullPath string `json:"fullPath"`
	} `json:"project"`
}

type mergeRequestList struct {
	PageInfo struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []mergeRequest `json:"nodes"`
}

type mergeRequestReply struct {
	Data struct {
		Owner *struct {
			MergeRequests *mergeRequestList `json:"mergeRequests"`
		} `json:"owner"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// Failure returns the error of a query that was not answered, which GraphQL sends with
// status 200.
func (reply *mergeRequestReply) Failure() error {
	if len(reply.Errors) == 0 {
		return nil
	}
	return errors.New(reply.Errors[0].Message)
}

// CountPullRequests returns the function that counts the projects' merge requests.
//
// They are listed group by group, subgroups included, rather than project by project: a
// group of many quiet projects then takes a few requests instead of one for each. A project
// shared with the group from elsewhere is not in the group's list, so it is asked about on
// its own.
func CountPullRequests(platformConfig map[string]interface{}, repos []ProjectBranch) pullrequests.CountFunc {
	token, _ := platformConfig["AccessToken"].(string)
	counter := &mergeRequestCounter{
		address: utils.ServerURL(platformConfig["Url"].(string)) + "api/graphql",
		client: &pullrequests.Client{Authorize: func(req *http.Request) {
			req.Header.Set("Authorization", "Bearer "+token)
		}},
		keys: map[owner]map[string]string{},
	}
	for _, repo := range repos {
		from := owner{ofGroup, repo.Org}
		if len(repos) == 1 || !strings.HasPrefix(strings.ToLower(repo.Namespace), strings.ToLower(repo.Org)+"/") {
			from = owner{ofProject, repo.Namespace}
		}
		if counter.keys[from] == nil {
			counter.keys[from] = map[string]string{}
		}
		counter.keys[from][strings.ToLower(repo.Namespace)] = repo.Key()
	}
	return func(ctx context.Context, tally *pullrequests.Tally) error {
		for from, projects := range counter.keys {
			keys := slices.Collect(maps.Values(projects))
			if err := tally.Settle(counter.countOwner(ctx, tally, from), keys...); err != nil {
				return err
			}
		}
		return nil
	}
}

type mergeRequestCounter struct {
	client  *pullrequests.Client
	address string
	// keys are those of the projects each owner is asked for, by path in lower case. A group
	// also lists projects that are asked for elsewhere, which must not be counted twice.
	keys   map[owner]map[string]string
	noBots atomic.Bool // the server does not say which users are bots
}

// countOwner adds every merge request of a group or project. Pages can only be read one
// after the other, so a long list is read month by month, several at a time.
func (c *mergeRequestCounter) countOwner(ctx context.Context, tally *pullrequests.Tally, from owner) error {
	window := tally.Window()
	first, err := c.page(ctx, from, window, nil)
	if err != nil {
		return err
	}
	if !first.PageInfo.HasNextPage || !coversLittle(first.Nodes, window) {
		c.add(tally, from, first.Nodes, window)
		return c.countFollowing(ctx, tally, from, window, first)
	}
	return pullrequests.ForEach(ctx, months(window), func(ctx context.Context, month utils.PullRequestWindow) error {
		list, err := c.page(ctx, from, month, nil)
		if err != nil {
			return err
		}
		c.add(tally, from, list.Nodes, month)
		return c.countFollowing(ctx, tally, from, month, list)
	})
}

// countFollowing adds the pages after list.
func (c *mergeRequestCounter) countFollowing(ctx context.Context, tally *pullrequests.Tally, from owner, window utils.PullRequestWindow, list mergeRequestList) error {
	for list.PageInfo.HasNextPage {
		cursor := list.PageInfo.EndCursor
		var err error
		if list, err = c.page(ctx, from, window, &cursor); err != nil {
			return err
		}
		if list.PageInfo.HasNextPage && list.PageInfo.EndCursor == cursor {
			return pullrequests.ErrSamePage
		}
		c.add(tally, from, list.Nodes, window)
	}
	return nil
}

// coversLittle reports whether a page reaches back less than a tenth of the window, so that
// more than ten pages are likely to follow.
func coversLittle(newestFirst []mergeRequest, window utils.PullRequestWindow) bool {
	if len(newestFirst) == 0 {
		return false
	}
	oldest := newestFirst[len(newestFirst)-1].CreatedAt
	return window.End.Sub(oldest) < window.End.Sub(window.Start)/10
}

func months(window utils.PullRequestWindow) []utils.PullRequestWindow {
	var parts []utils.PullRequestWindow
	for start := window.Start; start.Before(window.End); start = start.AddDate(0, 1, 0) {
		parts = append(parts, utils.PullRequestWindow{Start: start, End: start.AddDate(0, 1, 0)})
	}
	return parts
}

// page reads one page of an owner's merge requests, the newest first.
func (c *mergeRequestCounter) page(ctx context.Context, from owner, window utils.PullRequestWindow, cursor *string) (mergeRequestList, error) {
	noBots := c.noBots.Load()
	subgroups := ""
	if from.kind == ofGroup {
		subgroups = "includeSubgroups:true,"
	}
	query := fmt.Sprintf(mergeRequestQuery, from.kind, subgroups)
	if noBots {
		query = strings.Replace(query, "username bot", "username", 1)
	}
	var reply mergeRequestReply
	err := c.client.Query(ctx, c.address, query, map[string]any{
		"path": from.path, "cursor": cursor,
		// Whether the limits themselves are included is not documented, so ask for a
		// second more. add leaves out what is outside.
		"from": window.Start.Add(-time.Second), "to": window.End.Add(time.Second),
	}, &reply)
	if err != nil && !noBots && strings.Contains(err.Error(), "'bot'") {
		c.noBots.Store(true)
		return c.page(ctx, from, window, cursor)
	}
	if err != nil {
		return mergeRequestList{}, err
	}
	if reply.Data.Owner == nil || reply.Data.Owner.MergeRequests == nil {
		return mergeRequestList{}, fmt.Errorf("the access token cannot read the merge requests of the %s", from.kind)
	}
	return *reply.Data.Owner.MergeRequests, nil
}

// add counts the merge requests an owner listed that were created inside the window.
func (c *mergeRequestCounter) add(tally *pullrequests.Tally, from owner, list []mergeRequest, window utils.PullRequestWindow) {
	for _, mr := range list {
		if mr.CreatedAt.Before(window.Start) || !mr.CreatedAt.Before(window.End) {
			continue
		}
		pr := pullrequests.PullRequest{Created: mr.CreatedAt}
		if mr.Author != nil && (mr.Author.Bot || (c.noBots.Load() && tokenUser.MatchString(mr.Author.Username))) {
			pr.Bot = mr.Author.Username
		}
		tally.Add(c.keys[from][strings.ToLower(mr.Project.FullPath)], pr)
	}
}
