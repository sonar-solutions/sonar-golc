package getgitlab

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
	"github.com/briandowns/spinner"
	"github.com/xanzy/go-gitlab"
)

type ProjectBranch struct {
	Org         string
	Namespace   string
	RepoSlug    string
	MainBranch  string
	LargestSize int
}

type ExclusionList struct {
	Repos map[string]bool `json:"repos"`
}

type AnalysisResult struct {
	NumRepositories int
	ProjectBranches []ProjectBranch
}

// RepositoryMap represents a map of repositories to ignore
type ExclusionRepos map[string]bool

const PrefixMsg = "Get Project(s)..."
const MessageErro1 = "❌ Failed to list projects for group %s: %v"
const msgGroupToAnalyze = "✅ Group <%s>: %d project(s) to analyze"
const MessageError2 = "❌ Failed to get project %s: %v"
const MessageError2b = "❌ Failed to get project %s in any configured group"
const MessageError3 = "❗️ Project %s is in exclude file"
const MessageError4 = "❗️ Project %s is empty"
const MessageError5 = "❗️ Project %s is archived"
const MessageError6 = "❗️ Project %s is in exclude file or empty or archived"
const Message3 = "✅ %d Project: %s - Branch: %s"

const (
	perPage = 100
)

// Load repository ignore map from file
func LoadExclusionRepos(filename string) (ExclusionRepos, error) {

	ignoreMap := make(ExclusionRepos)

	file, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		repoName := strings.TrimSpace(scanner.Text())
		if repoName != "" {
			ignoreMap[repoName] = true

		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return ignoreMap, nil
}

// loadExclusionList returns an empty map when exclusionfile is "0", otherwise delegates to LoadExclusionRepos.
func loadExclusionList(exclusionfile string) (ExclusionRepos, error) {
	if exclusionfile == "0" {
		return make(ExclusionRepos), nil
	}
	return LoadExclusionRepos(exclusionfile)
}

// Function to Retrieves all projects in the main group as well as those in its subgroups.
// Uses the GitLab API's include_subgroups parameter to avoid manual subgroup traversal,
// which requires separate ListSubGroups permissions that may not be available for all roles.
func getAllGroupProjects(client *gitlab.Client, groupName string) ([]*gitlab.Project, error) {
	group, err := getGroup(client, groupName)
	if err != nil {
		return nil, err
	}
	loggers := utils.SharedLogger()
	loggers.Infof("🔍 Group <%s> → resolved to ID %d (full path: %s)", groupName, group.ID, group.FullPath)
	projects, err := listGroupProjectsWithSubgroups(client, group.ID)
	if err != nil {
		return nil, err
	}
	loggers.Infof("🔍 Group <%s>: %d project(s) returned by API (before filtering)", groupName, len(projects))
	return projects, nil
}

// Function to Retrieves information about the primary group.
func getGroup(client *gitlab.Client, groupName string) (*gitlab.Group, error) {
	group, _, err := client.Groups.GetGroup(groupName, nil)
	return group, err
}

// listGroupProjectsWithSubgroups retrieves all projects in a group and all its subgroups
// using the include_subgroups API parameter (single paginated request chain, no separate
// subgroup enumeration needed).
func listGroupProjectsWithSubgroups(client *gitlab.Client, groupID int) ([]*gitlab.Project, error) {
	var projects []*gitlab.Project
	page := 1
	includeSubGroups := true
	for {
		opts := &gitlab.ListGroupProjectsOptions{
			ListOptions: gitlab.ListOptions{
				Page:    page,
				PerPage: perPage,
			},
			IncludeSubGroups: &includeSubGroups,
		}
		projs, resp, err := client.Groups.ListGroupProjects(groupID, opts)
		if err != nil {
			return nil, err
		}
		projects = append(projects, projs...)
		if resp.CurrentPage >= resp.TotalPages {
			break
		}
		page++
	}
	return projects, nil
}

// Function to Get Branch Size
func getBranchSize(client *gitlab.Client, projectID int, branchName string) int {
	tree, resp, err := client.Repositories.ListTree(projectID, &gitlab.ListTreeOptions{
		Ref: &branchName,
	})
	if err != nil && resp.StatusCode != 404 {
		if resp != nil {
			return 2
		} else {
			//if resp != nil && resp.StatusCode == 404 {
			//if resp.StatusCode == 404 {
			return 1
		}
		//return 0
	}
	return len(tree)
}

// projectBranches looks up the branches of one project.
func projectBranches(client *gitlab.Client, project *gitlab.Project) utils.BranchSource {
	return utils.BranchFuncs{
		// GitLab names no default branch when the one set does not exist.
		Default: func() (string, error) { return project.DefaultBranch, nil },
		Has: func(name string) (bool, error) {
			_, resp, err := client.Branches.GetBranch(project.ID, name)
			if err != nil && resp != nil && resp.StatusCode == http.StatusNotFound {
				return false, nil
			}
			return err == nil, err
		},
		List: func() ([]string, error) { return listBranches(client, project.ID) },
	}
}

func listBranches(client *gitlab.Client, projectID int) ([]string, error) {
	var names []string
	opts := &gitlab.ListBranchesOptions{ListOptions: gitlab.ListOptions{Page: 1, PerPage: perPage}}
	for {
		branches, resp, err := client.Branches.ListBranches(projectID, opts)
		if err != nil {
			return nil, err
		}
		for _, branch := range branches {
			names = append(names, branch.Name)
		}
		if resp.NextPage == 0 {
			return names, nil
		}
		opts.Page = resp.NextPage
	}
}

// Function to check if a project should be excluded from analysis
func isExcluded(projectName string, exclusionList map[string]bool) bool {

	if _, ok := exclusionList[projectName]; ok {
		return true
	}

	// Check for subdomain match
	for excludedRepo := range exclusionList {
		if strings.HasPrefix(projectName, excludedRepo) {
			return true
		}
	}

	return false

}

func SaveResult(result AnalysisResult) error {
	const resultPath = "Results/config/analysis_result_gitlab.json"
	loggers := utils.SharedLogger()
	if err := os.MkdirAll("Results/config", 0755); err != nil {
		loggers.Errorf("❌ Error creating Results/config directory: %v", err)
		return err
	}
	file, err := os.Create(resultPath)
	if err != nil {
		loggers.Errorf("❌ Error creating Analysis file:%v", err)
		return err
	}
	defer file.Close()

	// Create a JSON encoder
	encoder := json.NewEncoder(file)

	// Encode the result and write it to the file
	if err := encoder.Encode(result); err != nil {
		loggers.Errorf("❌ Error encoding JSON file <%s>: %v", resultPath, err)
		return err
	}

	fmt.Print("\n")
	loggers.Info("✅ Result saved successfully!")
	return nil
}

// recordNotCounted lists a project under its full path, which is what tells same-named
// projects of different groups apart.
func recordNotCounted(reason utils.NotCountedReason, project *gitlab.Project) {
	ref := projectRef(project)
	utils.RecordNotCounted(reason, ref.Org, ref.Name, ref.LastPush)
}

func projectRef(project *gitlab.Project) utils.RepoRef {
	ref := utils.RepoRef{Name: project.PathWithNamespace}
	if ref.Name == "" {
		ref.Name = project.Name
	}
	if project.LastActivityAt != nil {
		ref.LastPush = *project.LastActivityAt
	}
	return ref
}

func isProjectExcludedOrInvalid(project *gitlab.Project, exclusionList ExclusionRepos, emptyRepos, archivedRepos *int) (bool, bool, bool) {
	loggers := utils.SharedLogger()
	if isExcluded(project.PathWithNamespace, exclusionList) {
		loggers.Infof("⏭️  Skipping <%s>: in exclusion list", project.Name)
		return true, false, false
	}

	if project.EmptyRepo {
		*emptyRepos++
		recordNotCounted(utils.NotCountedEmpty, project)
		loggers.Infof("⏭️  Skipping <%s>: empty repository (no commits)", project.Name)
		return false, true, false
	}

	if project.Archived {
		*archivedRepos++
		recordNotCounted(utils.NotCountedArchived, project)
		loggers.Infof("⏭️  Skipping <%s>: archived", project.Name)
		return false, false, true
	}

	return false, false, false
}

// splitAndTrimCSV splits by comma and returns non-empty trimmed values.
func splitAndTrimCSV(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// trimAndFilter returns a copy with all items trimmed and empty removed.
func trimAndFilter(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if v := strings.TrimSpace(s); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// toStringSlice attempts to normalize various JSON-decoded representations to []string.
func toStringSlice(raw interface{}) []string {
	switch v := raw.(type) {
	case nil:
		return nil
	case []string:
		return trimAndFilter(v)
	case []interface{}:
		out := make([]string, 0, len(v))
		for _, it := range v {
			if s, ok := it.(string); ok {
				if vs := strings.TrimSpace(s); vs != "" {
					out = append(out, vs)
				}
			}
		}
		return out
	case string:
		return splitAndTrimCSV(v)
	default:
		return nil
	}
}

// filterValidProjects removes excluded, empty or archived projects and updates counters.
func filterValidProjects(projects []*gitlab.Project, exclusionList ExclusionRepos, emptyRepos, archivedRepos, excludedProjects *int) []*gitlab.Project {
	valid := make([]*gitlab.Project, 0, len(projects))
	for _, p := range projects {
		excluded, empty, archived := isProjectExcludedOrInvalid(p, exclusionList, emptyRepos, archivedRepos)
		if excluded {
			(*excludedProjects)++
			continue
		}
		if empty || archived {
			continue
		}
		valid = append(valid, p)
	}
	return valid
}

// pickBranches chooses the branch to count in each project. One without a branch to count is
// recorded and left out.
func pickBranches(ctx selectionCtx, projects []*gitlab.Project, org string) []ProjectBranch {
	var result []ProjectBranch
	loggers := utils.SharedLogger()
	for _, project := range projects {
		loggers.Debugf("→ project %s: analyzing", project.Name)
		branch, err := ctx.choice.Pick(projectRef(project), projectBranches(ctx.client, project))
		if errors.Is(err, utils.ErrNoBranches) {
			(*ctx.emptyRepos)++
		}
		if err != nil {
			continue
		}
		result = append(result, ProjectBranch{
			Org:         org,
			Namespace:   project.PathWithNamespace,
			RepoSlug:    project.Name,
			MainBranch:  branch,
			LargestSize: getBranchSize(ctx.client, project.ID, branch),
		})
		loggers.Infof(Message3, len(result), project.Name, branch)
	}
	return result
}

// findValidProjectAcrossOrgs searches each org for the named project and
// returns the first valid (non-excluded, non-empty, non-archived) project with its org.
func findValidProjectAcrossOrgs(client *gitlab.Client, orgs []string, projectName string, exclusions ExclusionRepos, emptyRepos, archivedRepos, excludedProjects *int) (*gitlab.Project, string, bool) {
	for _, org := range orgs {
		namespase := org + "/" + projectName
		project, _, err := client.Projects.GetProject(namespase, nil)
		if err != nil {
			continue
		}
		valid := filterValidProjects([]*gitlab.Project{project}, exclusions, emptyRepos, archivedRepos, excludedProjects)
		if len(valid) == 0 {
			continue
		}
		return valid[0], org, true
	}
	return nil, "", false
}

// listAllAccessibleGroups returns the full paths of every top-level GitLab group
// the authenticated user is a member of. Using TopLevelOnly avoids double-counting
// subgroup projects (include_subgroups=true already covers them).
func listAllAccessibleGroups(client *gitlab.Client) ([]string, error) {
	var paths []string
	page := 1
	topLevelOnly := true
	for {
		opts := &gitlab.ListGroupsOptions{
			ListOptions:  gitlab.ListOptions{Page: page, PerPage: perPage},
			TopLevelOnly: &topLevelOnly,
		}
		groups, resp, err := client.Groups.ListGroups(opts)
		if err != nil {
			return nil, err
		}
		for _, g := range groups {
			paths = append(paths, g.FullPath)
		}
		if resp.CurrentPage >= resp.TotalPages {
			break
		}
		page++
	}
	return paths, nil
}

// normalizeGitLabGroup converts a display name to a GitLab-compatible path
// by trimming whitespace and replacing spaces with hyphens.
// GitLab paths never contain spaces; users sometimes type the display name.
func normalizeGitLabGroup(s string) string {
	return strings.ReplaceAll(strings.TrimSpace(s), " ", "-")
}

// getOrganizationsFromConfig returns the list of GitLab groups to analyze.
// Supports:
// - Organizations: array or mixed []interface{}
// - Organization: string (comma-separated) or array-like
func getOrganizationsFromConfig(platformConfig map[string]interface{}) []string {
	normalize := func(orgs []string) []string {
		out := make([]string, len(orgs))
		for i, o := range orgs {
			out[i] = normalizeGitLabGroup(o)
		}
		return out
	}
	// Prefer explicit Organizations if available
	if raw, ok := platformConfig["Organizations"]; ok {
		if orgs := toStringSlice(raw); len(orgs) > 0 {
			return normalize(orgs)
		}
	}
	// Fallback to Organization (string csv or array-like)
	if raw, ok := platformConfig["Organization"]; ok {
		return normalize(toStringSlice(raw))
	}
	return nil
}

// selectionCtx groups what choosing the projects and their branches needs.
type selectionCtx struct {
	client           *gitlab.Client
	project          string // a single project to analyze; empty analyzes them all
	choice           utils.BranchChoice
	exclusions       ExclusionRepos
	orgs             []string
	spin             *spinner.Spinner
	emptyRepos       *int
	archivedRepos    *int
	excludedProjects *int
}

// selectProjects lists the projects to analyze, with the branch to count in each.
func selectProjects(ctx selectionCtx) []ProjectBranch {
	loggers := utils.SharedLogger()

	if ctx.project != "" {
		// A specific project: try it across all groups.
		ctx.spin.Stop()
		project, org, ok := findValidProjectAcrossOrgs(ctx.client, ctx.orgs, ctx.project, ctx.exclusions, ctx.emptyRepos, ctx.archivedRepos, ctx.excludedProjects)
		if !ok {
			loggers.Fatalf(MessageError2b, ctx.project)
		}
		return pickBranches(ctx, []*gitlab.Project{project}, org)
	}

	var selected []ProjectBranch
	for _, org := range ctx.orgs {
		projects, err := getAllGroupProjects(ctx.client, org)
		ctx.spin.Stop()
		if err != nil {
			loggers.Errorf(MessageErro1, org, err)
			continue
		}
		valid := filterValidProjects(projects, ctx.exclusions, ctx.emptyRepos, ctx.archivedRepos, ctx.excludedProjects)
		// Always log after filtering — gives accurate progress total and makes
		// 0-project groups (all empty/archived) visible for debugging.
		loggers.Infof(msgGroupToAnalyze, org, len(valid))
		selected = append(selected, pickBranches(ctx, valid, org)...)
	}
	return selected
}

// gitlabAPIURL builds the REST API address from the configured server URL, with or without
// a trailing slash.
func gitlabAPIURL(platformConfig map[string]interface{}) string {
	return utils.ServerURL(platformConfig["Url"].(string)) + platformConfig["Baseapi"].(string) + platformConfig["Apiver"].(string)
}

// checkToken returns an error when GitLab rejects the access token. The listing that follows
// skips every group or project it cannot read, so a rejected token would end up reported as
// missing projects. Any other failure is left to the listing, which knows what it asked for.
func checkToken(client *gitlab.Client) error {
	_, resp, err := client.Users.CurrentUser()
	if err != nil && resp != nil && resp.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("%w (HTTP %d)", utils.ErrTokenRejected, resp.StatusCode)
	}

	return nil
}

func GetRepoGitLabList(platformConfig map[string]interface{}, exclusionfile string) ([]ProjectBranch, error) {

	var emptyRepos, archivedRepos int
	var exclusionList ExclusionRepos
	var err1 error
	loggers := utils.SharedLogger()

	excludedProjects := 0
	result := AnalysisResult{}

	ApiURL := gitlabAPIURL(platformConfig)

	loggers.Infof("🔎 Analysis of devops platform objects ...\n")

	spin := spinner.New(spinner.CharSets[35], 100*time.Millisecond)
	spin.Prefix = PrefixMsg
	spin.Color("green", "bold")
	spin.Start()

	exclusionList, err1 = loadExclusionList(exclusionfile)
	if err1 != nil {
		loggers.Errorf("❌ Error Read Exclusion File <%s>: %v", exclusionfile, err1)
		spin.Stop()
		return nil, err1
	}

	gitlabClient, err := gitlab.NewClient(platformConfig["AccessToken"].(string), gitlab.WithBaseURL(ApiURL))
	if err != nil {
		loggers.Fatalf("❌ Failed to create client: %v", err)
	}
	if err := checkToken(gitlabClient); err != nil {
		spin.Stop()
		return nil, err
	}

	orgs := getOrganizationsFromConfig(platformConfig)
	if len(orgs) == 0 {
		loggers.Infof("ℹ️  No group configured — discovering all accessible top-level groups...")
		discovered, err := listAllAccessibleGroups(gitlabClient)
		if err != nil {
			spin.Stop()
			loggers.Fatalf("❌ Failed to list accessible groups: %v", err)
		}
		if len(discovered) == 0 {
			spin.Stop()
			loggers.Fatalf("❌ No accessible GitLab groups found for this token.")
		}
		loggers.Infof("✅ Found %d accessible group(s): %s", len(discovered), strings.Join(discovered, ", "))
		orgs = discovered
	}

	choice := utils.BranchChoiceFromConfig(platformConfig)
	projectBranches := selectProjects(selectionCtx{
		client:           gitlabClient,
		project:          platformConfig["Project"].(string),
		choice:           choice,
		exclusions:       exclusionList,
		orgs:             orgs,
		spin:             spin,
		emptyRepos:       &emptyRepos,
		archivedRepos:    &archivedRepos,
		excludedProjects: &excludedProjects,
	})
	largestRepoSize := 0
	largestRepoBranch := ""
	largesRepo := ""

	for _, branch := range projectBranches {
		if branch.LargestSize > largestRepoSize {
			largestRepoSize = branch.LargestSize
			largestRepoBranch = branch.MainBranch
			largesRepo = branch.RepoSlug
		}
	}

	result.NumRepositories = len(projectBranches)
	result.ProjectBranches = projectBranches
	// Save Result of Analysis
	err = SaveResult(result)
	if err != nil {
		loggers.Errorf("❌ Error Save Result of Analysis :%v", err)
		os.Exit(1)

	}

	//fmt.Printf("\n✅ The largest Repository is <%s> in the Organizationa <%s> with the branch <%s> \n", largesRepo, platformConfig["Organization"].(string), largestRepoBranch)
	//fmt.Printf("\r✅ TotalProject(s) that will be analyzed: %d - Find empty : %d - Excluded : %d - Archived : %d\n", len(projectBranches), emptyRepos, excludedProjects, archivedRepos)

	// Persist the per-run repository breakdown for the ResultsAll page and the
	// global PDF report. Analyzed is the number of projects that will actually be
	// analyzed; Scanned is derived from the sum of all categories.
	utils.PersistScanSummary("Results", utils.NewScanSummary("gitlab", len(projectBranches), archivedRepos, emptyRepos, excludedProjects, 0), choice)

	fmt.Print("\n")
	loggers.Infof("✅ The largest Repository is <%s> with the branch <%s>", largesRepo, largestRepoBranch)
	loggers.Infof("✅ TotalProject(s) that will be analyzed: %d - Find empty : %d - Excluded : %d - Archived : %d", len(projectBranches), emptyRepos, excludedProjects, archivedRepos)
	return projectBranches, nil
}
