package getgithub

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/pullrequests"
	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
	"github.com/google/go-github/v82/github"
)

// repositoriesPerQuery is how many repositories one GraphQL query asks about. Asking about
// each on its own takes as many requests as there are repositories; GitHub times out when
// asked about a hundred.
const repositoriesPerQuery = 20

// Key is the repository's identity across the results.
func (b ProjectBranch) Key() string { return utils.DeselectionKey(b.Org, b.RepoSlug, b.MainBranch) }

// pullRequestPage is the next page to read of one repository's pull requests.
type pullRequestPage struct {
	repo   ProjectBranch
	cursor *string // nil for the first page
}

type graphQLError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Path    []any  `json:"path"`
}

type pullRequestReply struct {
	Data map[string]*struct {
		PullRequests *struct {
			PageInfo struct {
				HasNextPage bool   `json:"hasNextPage"`
				EndCursor   string `json:"endCursor"`
			} `json:"pageInfo"`
			Nodes []struct {
				CreatedAt time.Time `json:"createdAt"`
				Author    *struct { // nil once the account is deleted
					Type  string `json:"__typename"`
					Login string `json:"login"`
				} `json:"author"`
			} `json:"nodes"`
		} `json:"pullRequests"`
	} `json:"data"`
	Errors  []graphQLError `json:"errors"`
	Message string         `json:"message"` // instead of the rest, for some refusals
}

// CountPullRequests returns the function that counts the repositories' pull requests.
//
// It uses GraphQL because its limit is separate from the REST one the scan depends on, and
// because one query covers many repositories.
func CountPullRequests(platformConfig map[string]interface{}, repos []ProjectBranch) pullrequests.CountFunc {
	_, client := initializeGithubClient(platformConfig)
	token, _ := platformConfig["AccessToken"].(string)
	counter := pullRequestCounter{
		address: graphQLAddress(client),
		client: &pullrequests.Client{Authorize: func(req *http.Request) {
			req.Header.Set("Authorization", "Bearer "+token)
		}},
	}
	return func(ctx context.Context, tally *pullrequests.Tally) error {
		return counter.count(ctx, tally, repos)
	}
}

// graphQLAddress derives the GraphQL address from the REST one: a GitHub Enterprise Server
// has them at /api/graphql and /api/v3/, the others at /graphql and /.
func graphQLAddress(client *github.Client) string {
	return strings.TrimSuffix(client.BaseURL.String(), "v3/") + "graphql"
}

type pullRequestCounter struct {
	client  *pullrequests.Client
	address string
}

// count reads one page of every repository, then the next page of those that have more.
func (c pullRequestCounter) count(ctx context.Context, tally *pullrequests.Tally, repos []ProjectBranch) error {
	pages := make([]pullRequestPage, 0, len(repos))
	for _, repo := range repos {
		pages = append(pages, pullRequestPage{repo: repo})
	}
	for len(pages) > 0 {
		var mu sync.Mutex
		var following []pullRequestPage
		batches := slices.Collect(slices.Chunk(pages, repositoriesPerQuery))
		err := pullrequests.ForEach(ctx, batches, func(ctx context.Context, batch []pullRequestPage) error {
			next, err := c.countBatch(ctx, tally, batch)
			mu.Lock()
			defer mu.Unlock()
			following = append(following, next...)
			return err
		})
		if err != nil {
			return err
		}
		pages = following
	}
	return nil
}

// countBatch adds one page of each repository to the tally and returns the pages that
// follow. A batch the server fails to answer is asked again in halves, since a slow server
// gives up on a large query that it can answer in parts.
func (c pullRequestCounter) countBatch(ctx context.Context, tally *pullrequests.Tally, batch []pullRequestPage) ([]pullRequestPage, error) {
	query, variables := pullRequestQuery(batch)
	var reply pullRequestReply
	err := c.client.Query(ctx, c.address, query, variables, &reply)
	var refused *pullrequests.RequestError
	switch {
	case err == nil:
		return addReply(tally, batch, reply), nil
	case pullrequests.StopsCounting(err) || ctx.Err() != nil,
		// Refused whatever it asks about, since GitHub answers about each repository in the reply.
		errors.As(err, &refused) && refused.Status < http.StatusInternalServerError:
		return nil, err
	case len(batch) == 1:
		tally.Fail(err.Error(), batch[0].repo.Key())
		return nil, nil
	}
	half := len(batch) / 2
	first, err := c.countBatch(ctx, tally, batch[:half])
	if err != nil {
		return nil, err
	}
	second, err := c.countBatch(ctx, tally, batch[half:])
	return append(first, second...), err
}

// pullRequestQuery asks for one page of each repository, the newest pull requests first.
// The reply names them r0, r1 and so on.
func pullRequestQuery(batch []pullRequestPage) (string, map[string]any) {
	var parameters, fields strings.Builder
	variables := make(map[string]any, 3*len(batch))
	for i, page := range batch {
		fmt.Fprintf(&parameters, "$o%d:String!,$n%d:String!,$c%d:String,", i, i, i)
		fmt.Fprintf(&fields, "r%d:repository(owner:$o%d,name:$n%d){...page%d}\n", i, i, i, i)
		variables[fmt.Sprintf("o%d", i)] = page.repo.Org
		variables[fmt.Sprintf("n%d", i)] = page.repo.RepoSlug
		variables[fmt.Sprintf("c%d", i)] = page.cursor
	}
	var fragments strings.Builder
	for i := range batch {
		fmt.Fprintf(&fragments, "fragment page%d on Repository{pullRequests(first:100,after:$c%d,orderBy:{field:CREATED_AT,direction:DESC})"+
			"{pageInfo{hasNextPage endCursor}nodes{createdAt author{__typename login}}}}\n", i, i)
	}
	return "query(" + parameters.String() + "){" + fields.String() + "}\n" + fragments.String(), variables
}

// Failure returns the error of a query that has no answer at all. GraphQL reports failures,
// the API limit included, in a reply with status 200.
func (reply *pullRequestReply) Failure() error {
	for _, failure := range append(reply.Errors, graphQLError{Message: reply.Message}) {
		if strings.HasPrefix(failure.Type, "RATE_LIMIT") || pullrequests.NamesRateLimit(failure.Message) {
			return &pullrequests.RequestError{Status: http.StatusOK, Detail: failure.Message, RateLimited: true}
		}
	}
	if len(reply.Data) > 0 {
		return nil
	}
	if len(reply.Errors) > 0 {
		return errors.New(reply.Errors[0].Message)
	}
	return errors.New("the server sent an empty reply")
}

// addReply adds what the reply says about each repository.
func addReply(tally *pullrequests.Tally, batch []pullRequestPage, reply pullRequestReply) []pullRequestPage {
	var following []pullRequestPage
	for i, page := range batch {
		name, key := fmt.Sprintf("r%d", i), page.repo.Key()
		repository := reply.Data[name]
		if repository == nil || repository.PullRequests == nil {
			tally.Fail(reasonFor(name, reply.Errors), key)
			continue
		}
		list := repository.PullRequests
		found := make([]pullrequests.PullRequest, 0, len(list.Nodes))
		complete := true
		for _, node := range list.Nodes {
			complete = complete && !node.CreatedAt.IsZero() // GitHub sends null for one it could not read
			pr := pullrequests.PullRequest{Created: node.CreatedAt}
			if node.Author != nil && node.Author.Type == "Bot" {
				pr.Bot = node.Author.Login
			}
			found = append(found, pr)
		}
		if !complete {
			tally.Fail(reasonFor(name, reply.Errors), key)
			continue
		}
		tally.Add(key, found...)
		if !list.PageInfo.HasNextPage || len(found) == 0 || found[len(found)-1].Created.Before(tally.Window().Start) {
			tally.Done(key)
			continue
		}
		cursor := list.PageInfo.EndCursor
		if page.cursor != nil && *page.cursor == cursor {
			tally.Fail(pullrequests.ErrSamePage.Error(), key)
			continue
		}
		following = append(following, pullRequestPage{repo: page.repo, cursor: &cursor})
	}
	return following
}

// reasonFor finds why the reply has nothing about one repository.
func reasonFor(name string, failures []graphQLError) string {
	for _, failure := range failures {
		if len(failure.Path) > 0 && failure.Path[0] == name {
			return failure.Message
		}
	}
	return "the server did not send its pull requests"
}
