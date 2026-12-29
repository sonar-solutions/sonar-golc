package getazure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
	"github.com/briandowns/spinner"
	"github.com/microsoft/azure-devops-go-api/azuredevops/core"
	"github.com/microsoft/azure-devops-go-api/azuredevops/git"
)

type ProjectBranch struct {
	Org         string
	ProjectKey  string
	RepoSlug    string
	MainBranch  string
	LargestSize int64
}

type AzureConnect struct {
	CoreClient core.Client
}

type AnalysisResult struct {
	NumRepositories int
	ProjectBranches []ProjectBranch
}

type ExclusionList struct {
	Projects map[string]bool
	Repos    map[string]bool
}

type SummaryStats struct {
	LargestRepo       string
	LargestRepoBranch string
	NbRepos           int
	EmptyRepo         int
	TotalExclude      int
	TotalArchiv       int

	// Analyzed is how many repositories will actually be analyzed - one important
	// branch each. It is deliberately not derived as NbRepos minus the filtered
	// categories: a repository can also be dropped for having no branch matching the
	// configured one, which belongs to none of those categories.
	Analyzed int
}

type AnalyzeProject struct {
	Project       core.TeamProjectReference
	AzureClient   core.Client
	ExclusionList *ExclusionList
	Spin1         *spinner.Spinner
	Org           string
}

type ParamsProjectAzure struct {
	Client         core.Client
	Projects       []core.TeamProjectReference
	URL            string
	AccessToken    string
	Username       string
	ApiURL         string
	Organization   string
	Exclusionlist  *utils.ExclusionList
	Excludeproject int
	Spin           *spinner.Spinner
	Stats          bool
	Choice         utils.BranchChoice
	SingleRepos    string
}

// RepositoryMap represents a map of repositories to ignore
type ExclusionRepos map[string]bool

const PrefixMsg = "Get Project(s)..."
const Message1 = "\t✅ The number of %s found is: %d\n"
const Message2 = "\t   Analysis top branch(es) in project <%s> ..."
const Message3 = "\r\t\t✅ %d Project: %s - Number of branches: %d - largest Branch: %s "
const Message4 = "Project(s)"
const REF = "refs/heads/"

func loadExclusionFileOrCreateNew(exclusionFile string) (*utils.ExclusionList, error) {
	if exclusionFile == "0" {
		return &utils.ExclusionList{
			Projects: make(map[string]bool),
			Repos:    make(map[string]bool),
		}, nil
	}
	return utils.LoadExclusionList(exclusionFile)
}

func isRepoExcluded(exclusionList *utils.ExclusionList, projectKey, repoKey string) bool {
	_, repoExcluded := exclusionList.Repos[projectKey+"/"+repoKey]
	return repoExcluded
}

// Fonction pour vérifier si un projet est exclu
func isProjectExcluded(exclusionList *utils.ExclusionList, projectKey string) bool {
	_, projectExcluded := exclusionList.Projects[projectKey]
	return projectExcluded
}

// listBranches returns the branches of a repository, and none when it is empty.
func listBranches(ctx context.Context, gitClient git.Client, projectID, repoID string) ([]string, error) {
	var names []string
	filter := "heads/"
	args := git.GetRefsArgs{RepositoryId: &repoID, Project: &projectID, Filter: &filter}
	for {
		refs, err := gitClient.GetRefs(ctx, args)
		if err != nil {
			return nil, err
		}
		for _, ref := range refs.Value {
			if ref.Name != nil {
				names = append(names, strings.TrimPrefix(*ref.Name, REF))
			}
		}
		if refs.ContinuationToken == "" {
			return names, nil
		}
		args.ContinuationToken = &refs.ContinuationToken
	}
}

func getAllProjects(ctx context.Context, coreClient core.Client, exclusionList *utils.ExclusionList, apiURL, username string) ([]core.TeamProjectReference, int, error) {
	var allProjects []core.TeamProjectReference
	var excludedCount int
	var continuationToken string

	for {
		// Get the current projects page
		responseValue, err := coreClient.GetProjects(ctx, core.GetProjectsArgs{
			ContinuationToken: &continuationToken,
		})
		if err != nil {
			return nil, 0, describeAzureError(err, apiURL, username)
		}

		for _, project := range responseValue.Value {
			if isProjectExcluded(exclusionList, *project.Name) {
				excludedCount++
				continue
			}

			allProjects = append(allProjects, project)

		}

		// Check if there is a continuation token for the next page
		if responseValue.ContinuationToken == "" {
			break
		}

		// Update the continuation token
		continuationToken = responseValue.ContinuationToken
	}

	return allProjects, excludedCount, nil
}

func getProjectByName(ctx context.Context, coreClient core.Client, projectName string, exclusionList *utils.ExclusionList, apiURL, username string) ([]core.TeamProjectReference, int, error) {

	var excludedCount int

	if isProjectExcluded(exclusionList, projectName) {
		excludedCount++
		errmessage := fmt.Sprintf(" - Skipping analysis for Project %s , it is excluded", projectName)
		err := fmt.Errorf("%s", errmessage)
		return nil, excludedCount, err
	}

	project, err := coreClient.GetProject(ctx, core.GetProjectArgs{
		ProjectId: &projectName,
	})
	if err != nil {
		return nil, 0, describeAzureError(err, apiURL, username)
	}

	// Create a core.TeamProjectReference from core.TeamProject
	projectReference := core.TeamProjectReference{
		Id:          project.Id,
		Name:        project.Name,
		Description: project.Description,
		Url:         project.Url,
		State:       project.State,
		Revision:    project.Revision,
	}

	return []core.TeamProjectReference{projectReference}, excludedCount, nil
}

// azureAPIURL joins the server URL and collection with exactly one slash, whether or not
// the user typed a trailing slash on the Server URL. Without this, a URL like
// "https://host.example.com" and collection "DefaultCollection" concatenate into
// the bogus host "host.example.comDefaultCollection".
func azureAPIURL(platformConfig map[string]interface{}) string {
	apiURL := strings.TrimRight(platformConfig["Url"].(string), "/")
	if org := strings.Trim(platformConfig["Organization"].(string), "/"); org != "" {
		apiURL += "/" + org
	}

	return apiURL
}

func GetRepoAzureList(platformConfig map[string]interface{}, exclusionFile string) ([]ProjectBranch, error) {

	var importantBranches []ProjectBranch
	var totalExclude, totalArchiv, emptyRepo, nbRepos int
	var totalSize int64
	var largestRepoBranch, largesRepo string
	var exclusionList *utils.ExclusionList
	var err error
	loggers := utils.SharedLogger()

	ApiURL := azureAPIURL(platformConfig)

	loggers.Infof("🔎 Analysis of devops platform objects ...\n")

	spin := spinner.New(spinner.CharSets[35], 100*time.Millisecond)
	spin.Prefix = PrefixMsg
	spin.Color("green", "bold")
	spin.Start()

	exclusionList, err = loadExclusionFileOrCreateNew(exclusionFile)
	if err != nil {
		loggers.Errorf("\n❌ Error Read Exclusion File <%s>: %v", exclusionFile, err)
		spin.Stop()
		return nil, err
	}

	// Create a connection to your organization. A configured username switches the
	// credentials to user:token basic auth and turns on the NTLM negotiator, which is what
	// an Azure DevOps Server behind Windows authentication needs; see ntlm.go.
	username, _ := platformConfig["Users"].(string)
	connection := azureConnection(ApiURL, username, platformConfig["AccessToken"].(string))
	ctx := context.Background()

	// Create a client to interact with the Core area
	coreClient, err := core.NewClient(ctx, connection)
	if err != nil {
		spin.Stop()
		return nil, describeAzureError(err, ApiURL, username)
	}

	gitClient, err := git.NewClient(ctx, connection)
	if err != nil {
		spin.Stop()
		return nil, describeAzureError(err, ApiURL, username)
	}

	azureConnect := AzureConnect{
		CoreClient: coreClient,
	}

	/* --------------------- Analysis all projects with a default branche  ---------------------  */
	if platformConfig["Project"].(string) == "" {

		// Get All Project
		projects, exludedprojects, err := getAllProjects(ctx, coreClient, exclusionList, ApiURL, username)

		if err != nil {
			spin.Stop()
			return nil, fmt.Errorf("failed to list projects: %w", err)
		}
		spin.Stop()
		spin1 := spinner.New(spinner.CharSets[35], 100*time.Millisecond)
		spin1.Color("green", "bold")

		loggers.Infof(Message1, Message4, len(projects)+exludedprojects)

		// Set Parmams
		params := getCommonParams(azureConnect, platformConfig, projects, exclusionList, exludedprojects, spin, ApiURL)
		// Analyse Get important Branch
		importantBranches, emptyRepo, nbRepos, totalExclude, totalArchiv, err = getRepoAnalyse(ctx, params, gitClient)
		if err != nil {
			spin.Stop()
			return nil, err
		}

	} else {
		projects, exludedprojects, err := getProjectByName(ctx, coreClient, platformConfig["Project"].(string), exclusionList, ApiURL, username)
		if err != nil {
			spin.Stop()
			return nil, fmt.Errorf("failed to get project %s: %w", platformConfig["Project"].(string), err)
		}

		spin.Stop()
		spin1 := spinner.New(spinner.CharSets[35], 100*time.Millisecond)
		spin1.Color("green", "bold")

		loggers.Infof(Message1, Message4, 1+exludedprojects)

		// Set Parmams
		params := getCommonParams(azureConnect, platformConfig, projects, exclusionList, exludedprojects, spin, ApiURL)
		// Analyse Get important Branch
		importantBranches, emptyRepo, nbRepos, totalExclude, totalArchiv, err = getRepoAnalyse(ctx, params, gitClient)
		if err != nil {
			spin.Stop()
			return nil, err
		}
	}

	if len(importantBranches) == 1 && platformConfig["Repos"].(string) != "" {
		// If there is only one important branch and SingleRepos is set, use it directly
		largestRepoBranch = importantBranches[0].MainBranch
		largesRepo = importantBranches[0].RepoSlug
	} else {
		largestRepoBranch, largesRepo = findLargestRepository(importantBranches, &totalSize)
	}

	result := AnalysisResult{
		NumRepositories: nbRepos,
		ProjectBranches: importantBranches,
	}
	if err := SaveResult(result); err != nil {
		loggers.Errorf("❌ Error Save Result of Analysis : %v", err)
		os.Exit(1)
	}

	stats := SummaryStats{
		LargestRepo:       largesRepo,
		LargestRepoBranch: largestRepoBranch,
		NbRepos:           nbRepos,
		EmptyRepo:         emptyRepo,
		TotalExclude:      totalExclude,
		TotalArchiv:       totalArchiv,
		Analyzed:          len(importantBranches),
	}

	// Persist the per-run repository breakdown for the ResultsAll page and the
	// global PDF report. Analyzed is the number of repos that will actually be
	// analyzed (one important branch per repo); Scanned is derived from the sum.
	utils.PersistScanSummary("Results", utils.NewScanSummary("azure", len(importantBranches), totalArchiv, emptyRepo, totalExclude, 0), utils.BranchChoiceFromConfig(platformConfig))

	printSummary(platformConfig["Organization"].(string), stats)

	return importantBranches, nil
}

func getCommonParams(azureConnect AzureConnect, platformConfig map[string]interface{}, project []core.TeamProjectReference, exclusionList *utils.ExclusionList, excludeproject int, spin *spinner.Spinner, apiURL string) ParamsProjectAzure {
	return ParamsProjectAzure{
		Client:   azureConnect.CoreClient,
		Projects: project,

		URL:            platformConfig["Url"].(string),
		AccessToken:    platformConfig["AccessToken"].(string),
		Username:       stringOrEmpty(platformConfig["Users"]),
		ApiURL:         apiURL,
		Organization:   platformConfig["Organization"].(string),
		Exclusionlist:  exclusionList,
		Excludeproject: excludeproject,
		Spin:           spin,
		Stats:          platformConfig["Stats"].(bool),
		Choice:         utils.BranchChoiceFromConfig(platformConfig),
		SingleRepos:    platformConfig["Repos"].(string),
	}
}

func findLargestRepository(importantBranches []ProjectBranch, totalSize *int64) (string, string) {

	var largestRepoBranch, largesRepo string
	var largestRepoSize int64 = 0

	for _, branch := range importantBranches {
		if branch.LargestSize > int64(largestRepoSize) {
			largestRepoSize = branch.LargestSize
			largestRepoBranch = branch.MainBranch
			largesRepo = branch.RepoSlug

		}
		*totalSize += branch.LargestSize
	}
	return largestRepoBranch, largesRepo
}

func printSummary(Org string, stats SummaryStats) {

	loggers := utils.SharedLogger()

	loggers.Infof("✅ The largest Repository is <%s> in the organization <%s> with the branch <%s> ", stats.LargestRepo, Org, stats.LargestRepoBranch)

	// Analyzed, rather than NbRepos minus the filtered categories. The two agree until
	// a repository is dropped for having no matching branch, and then the arithmetic
	// version overstates what is about to be counted - under a heading reading "will be
	// analyzed", which is exactly where an operator looks for the scope of the scan.
	loggers.Infof("✅ Total Repositories that will be analyzed: %d - Find empty : %d - Excluded : %d - Archived : %d", stats.Analyzed, stats.EmptyRepo, stats.TotalExclude, stats.TotalArchiv)

	// The gap between the repositories found and the ones above reads as a coincidence
	// rather than as missing lines of code, so say it.
	if dropped := stats.NbRepos - stats.Analyzed - stats.EmptyRepo - stats.TotalExclude - stats.TotalArchiv; dropped > 0 {
		loggers.Warnf("⚠️  %d of %d discovered repository(ies) will not be analyzed and are absent from the totals - see the reasons logged above", dropped, stats.NbRepos)
	}
}

func getRepoAnalyse(ctx context.Context, params ParamsProjectAzure, gitClient git.Client) ([]ProjectBranch, int, int, int, int, error) {

	var emptyRepos = 0
	var totalexclude = 0
	var importantBranches []ProjectBranch
	var NBRrepo int
	var messageF = ""
	loggers := utils.SharedLogger()

	NBRrepos := 0
	cptarchiv := 0

	message4 := "Repo(s)"

	spin1 := spinner.New(spinner.CharSets[35], 100*time.Millisecond)
	spin1.Prefix = PrefixMsg
	spin1.Color("green", "bold")

	params.Spin.Start()
	if params.Excludeproject > 0 {
		messageF = fmt.Sprintf("\t✅ The number of project(s) to analyze is %d - Excluded : %d\n\n", len(params.Projects), params.Excludeproject)
	} else {
		messageF = fmt.Sprintf("\t✅ The number of project(s) to analyze is %d\n\n", len(params.Projects))
	}
	params.Spin.FinalMSG = messageF
	params.Spin.Stop()

	// Get Repository in each Project
	for _, project := range params.Projects {

		loggers.Infof("\t🟢  Analyse Project: %s \n", *project.Name)

		archivedCount, excludedCount, repos, err := listReposForProject(ctx, params, *project.Name, gitClient)

		if err != nil {
			if len(params.SingleRepos) == 0 {
				loggers.Errorf("\r❌ Get Repos for each Project:%v", err)
				spin1.Stop()
				continue
			} else {
				errmessage := fmt.Sprintf(" Get Repo %s for Project %s %v", params.SingleRepos, *project.Name, err)
				spin1.Stop()
				return importantBranches, emptyRepos, NBRrepos, totalexclude, cptarchiv, fmt.Errorf("%s", errmessage)
			}
		}

		// Accumulate into the function-level counters. Using distinct local names
		// above avoids shadowing these accumulators inside the loop body.
		totalexclude += excludedCount
		cptarchiv += archivedCount

		spin1.Stop()
		// NBRrepo counts every repo discovered for the project (analyzed + filtered)
		// so the summary total reconciles with the per-category counts.
		NBRrepo = len(repos) + archivedCount + excludedCount
		if archivedCount+excludedCount > 0 {
			loggers.Infof("\t  ✅ The number of %s found is: %d - Archived: %d, Excluded: %d\n", message4, NBRrepo, archivedCount, excludedCount)
		} else {
			loggers.Infof("\t  ✅ The number of %s found is: %d\n", message4, NBRrepo)
		}

		for _, repo := range repos {
			loggers.Debugf("→ repo %s/%s: analyzing", *project.Name, *repo.Name)
			branch, err := pickBranch(ctx, params, *project.Name, &repo, gitClient)
			if errors.Is(err, utils.ErrNoBranches) {
				emptyRepos++
			}
			if err != nil {
				continue
			}

			importantBranches = append(importantBranches, ProjectBranch{
				Org:         params.Organization,
				ProjectKey:  *project.Name,
				RepoSlug:    *repo.Name,
				MainBranch:  branch,
				LargestSize: repoSize(&repo),
			})
			loggers.Infof("\t\t✅ Repo %d: %s - Branch: %s\n", len(importantBranches), *repo.Name, branch)
		}

		NBRrepos += NBRrepo

	}

	return importantBranches, emptyRepos, NBRrepos, totalexclude, cptarchiv, nil

}

// parseSingleRepos splits the comma-separated "Repos" configuration field into
// a clean slice of repository names, ignoring blank entries and surrounding
// whitespace (e.g. "repo1, repo2 ,repo3").
func parseSingleRepos(singleRepos string) []string {
	var list []string
	if singleRepos == "" {
		return list
	}
	for _, r := range strings.Split(singleRepos, ",") {
		if name := strings.TrimSpace(r); name != "" {
			list = append(list, name)
		}
	}
	return list
}

// azureRepoList mirrors the subset of the Azure DevOps "list repositories" REST
// response we need. The pinned SDK (v1.0.0-b5) drops isDisabled from its
// git.GitRepository struct, so disabled repositories — the ADO equivalent of an
// "archived" repo: no default branch, cannot be cloned — can only be detected
// through a raw REST call.
type azureRepoList struct {
	Value []struct {
		Id         string `json:"id"`
		IsDisabled bool   `json:"isDisabled"`
	} `json:"value"`
}

// fetchDisabledRepoIDs returns the set of disabled repository IDs for a project,
// keyed by lowercased UUID. Disabled repos must be excluded from the analysis the
// same way archived repositories are on the other platforms. On any error
// (insufficient permissions, older server, network) it logs a warning and returns
// an empty set so the scan proceeds rather than failing.
func fetchDisabledRepoIDs(ctx context.Context, parms ParamsProjectAzure, projectKey string) map[string]bool {
	loggers := utils.SharedLogger()
	disabled := make(map[string]bool)

	warn := func(reason string, args ...interface{}) {
		loggers.Warnf("⚠️  Skipping disabled-repo detection for project %s: "+reason, append([]interface{}{projectKey}, args...)...)
	}

	// Bound the call: the shared HTTP client has no request timeout, so a server
	// that accepts the connection but never responds would otherwise hang the
	// whole scan instead of degrading gracefully.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	endpoint := fmt.Sprintf("%s/%s/_apis/git/repositories?api-version=6.0", parms.ApiURL, url.PathEscape(projectKey))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		warn("%v", err)
		return disabled
	}
	// The username matters here: an empty one is rejected outright by a
	// Windows-authenticated server, and leaves the NTLM negotiator with no account to
	// answer the challenge with.
	req.SetBasicAuth(parms.Username, parms.AccessToken)

	resp, err := utils.HTTPClient.Do(req)
	if err != nil {
		warn("%v", err)
		return disabled
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		warn("API returned %s", resp.Status)
		return disabled
	}

	var list azureRepoList
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		warn("%v", err)
		return disabled
	}

	for _, repo := range list.Value {
		if repo.IsDisabled {
			disabled[strings.ToLower(repo.Id)] = true
		}
	}
	return disabled
}

// listReposForProject returns the repositories to analyze. Which of them are empty is only
// known once their branches are listed, see pickBranch.
func listReposForProject(ctx context.Context, parms ParamsProjectAzure, projectKey string, gitClient git.Client) (int, int, []git.GitRepository, error) {
	var allRepos []git.GitRepository
	var archivedCount, excludedCount int
	loggers := utils.SharedLogger()

	// Disabled (archived-equivalent) repos are detected via a raw REST call
	// because the pinned SDK does not expose the isDisabled flag.
	disabledRepos := fetchDisabledRepoIDs(ctx, parms, projectKey)

	// Convert SingleRepos (comma-separated) to a clean slice, ignoring blank
	// entries and surrounding whitespace (e.g. "repo1, repo2 ,repo3").
	singleReposList := parseSingleRepos(parms.SingleRepos)

	// Get repositories
	loggers.Debugf("→ project %s: fetching repos from API", projectKey)
	repos, err := gitClient.GetRepositories(ctx, git.GetRepositoriesArgs{
		Project: &projectKey,
	})
	if err != nil {
		err = describeAzureError(err, parms.URL, parms.Username)
		loggers.Errorf("❌ Error listing repositories for project %s: %v", projectKey, err)
		return 0, 0, nil, err
	}
	loggers.Debugf("→ project %s: API returned %d repos", projectKey, len(*repos))

	for _, repo := range *repos {
		repoName := *repo.Name

		// If SingleRepos is specified, skip repositories not in the list
		if len(parms.SingleRepos) > 0 && !contains(singleReposList, repoName) {
			loggers.Debugf("→ repo %s/%s: skipped (not in single-repo filter)", projectKey, repoName)
			continue
		}

		// check if exclude
		if isRepoExcluded(parms.Exclusionlist, projectKey, repoName) {
			loggers.Debugf("→ repo %s/%s: skipped (excluded)", projectKey, repoName)
			excludedCount++
			continue
		}
		repoID := repo.Id.String()

		// Skip disabled repos (ADO equivalent of archived): they have no default
		// branch and cannot be cloned, so they must not inflate the analyzed count.
		if disabledRepos[strings.ToLower(repoID)] {
			loggers.Debugf("→ repo %s/%s: skipped (disabled/archived)", projectKey, repoName)
			archivedCount++
			utils.RecordNotCounted(utils.NotCountedArchived, projectKey, repoName, time.Time{})
			continue
		}

		allRepos = append(allRepos, repo)
	}

	return archivedCount, excludedCount, allRepos, nil
}

// Helper function to check if a slice contains a string
func contains(slice []string, item string) bool {
	for _, s := range slice {
		if s == item {
			return true
		}
	}
	return false
}

// pickBranch chooses the branch to count in a repository.
func pickBranch(ctx context.Context, params ParamsProjectAzure, project string, repo *git.GitRepository, gitClient git.Client) (string, error) {
	ref := utils.RepoRef{Org: project, Name: *repo.Name}
	names, err := listBranches(ctx, gitClient, project, repo.Id.String())
	if err != nil {
		return "", utils.RecordUnreadable(ref, params.Choice.Name, describeAzureError(err, params.URL, params.Username))
	}
	// Azure DevOps sets no default branch on a repository whose HEAD was never
	// initialized; BranchChoice then falls back to the usual names.
	return params.Choice.Pick(ref, utils.BranchList{Default: defaultBranchName(repo), Names: names})
}

// repoSize is zero when the listing does not say.
func repoSize(repo *git.GitRepository) int64 {
	if repo.Size == nil {
		return 0
	}
	return int64(*repo.Size)
}

// defaultBranchName returns a repository's default branch without the "refs/heads/" prefix.
// Empty when none is set: the API then leaves the field out, for example for a disabled
// repository or one whose HEAD was never initialized.
func defaultBranchName(repo *git.GitRepository) string {
	if repo == nil || repo.DefaultBranch == nil {
		return ""
	}
	return strings.TrimPrefix(*repo.DefaultBranch, REF)
}

func SaveResult(result AnalysisResult) error {

	loggers := utils.SharedLogger()
	// Open or create the file
	file, err := os.Create("Results/config/analysis_result_azure.json")
	if err != nil {
		loggers.Errorf("❌ Error creating Analysis file: %v", err)
		return err
	}
	defer file.Close()

	// Create a JSON encoder
	encoder := json.NewEncoder(file)

	// Encode the result and write it to the file
	if err := encoder.Encode(result); err != nil {
		loggers.Errorf("❌ Error encoding JSON file <Results/config/analysis_result_azure.json> : %v", err)
		return err
	}

	fmt.Print("\n")
	loggers.Infof("✅ Result saved successfully!\n")
	return nil
}
