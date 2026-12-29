package getbibucketdc

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
	"github.com/briandowns/spinner"
)

type ProjectBranch struct {
	Org        string
	ProjectKey string
	RepoSlug   string
	MainBranch string
}

type RepositoryData struct {
	Repository  int `json:"repository"`
	Attachments int `json:"attachments"`
}

type AnalysisResult struct {
	NumProjects     int
	NumRepositories int
	ProjectBranches []ProjectBranch
}

type ProjectResponse struct {
	Size          int       `json:"size"`
	Limit         int       `json:"limit"`
	IsLastPage    bool      `json:"isLastPage"`
	Values        []Project `json:"values"`
	Start         int       `json:"start"`
	NextPageStart int       `json:"nextPageStart"`
}

type Project struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Links struct {
		Self []struct {
			Href string `json:"href"`
		} `json:"self"`
	} `json:"links"`
}

type Projectc struct {
	Key         string `json:"key"`
	UUID        string `json:"uuid"`
	IsPrivate   bool   `json:"is_private"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Links       struct {
		Self struct {
			Href string `json:"href"`
		} `json:"self"`
	} `json:"links"`
}

type RepoResponse struct {
	Size          int    `json:"size"`
	Limit         int    `json:"limit"`
	IsLastPage    bool   `json:"isLastPage"`
	Values        []Repo `json:"values"`
	Start         int    `json:"start"`
	NextPageStart int    `json:"nextPageStart"`
}

type Repo struct {
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	Archived bool   `json:"archived"`
	Project  struct {
		Key string `json:"key"`
	} `json:"project"`
	Links struct {
		Self []struct {
			Href string `json:"href"`
		} `json:"self"`
	} `json:"links"`
}

type ProjectRepo struct {
	Type string `json:"type"`
	Key  string `json:"key"`
	UUID string `json:"uuid"`
	Name string `json:"name"`
}

type ParamsReposDC struct {
	Projects         string
	URL              string
	BaseAPI          string
	APIVersion       string
	AccessToken      string
	BitbucketURLBase string
	ExclusionList    *utils.ExclusionList
	Choice           utils.BranchChoice
	Spin             *spinner.Spinner
	Org              string
}

type BranchResponse struct {
	Size          int      `json:"size"`
	Limit         int      `json:"limit"`
	IsLastPage    bool     `json:"isLastPage"`
	Values        []Branch `json:"values"`
	Start         int      `json:"start"`
	NextPageStart int      `json:"nextPageStart"`
}
type Branch struct {
	ID              string `json:"id"`
	Name            string `json:"displayId"`
	Type            string `json:"type"`
	LatestCommit    string `json:"latestCommit"`
	LatestChangeset string `json:"latestChangeset"`
	IsDefault       bool   `json:"isDefault"`
}

// ErrorResponse is the body Bitbucket Data Center sends with an error status.
type ErrorResponse struct {
	Errors []ErrorDetail `json:"errors"`
}

type ErrorDetail struct {
	Message string `json:"message"`
}

type ExclusionList struct {
	Projects map[string]bool `json:"projects"`
	Repos    map[string]bool `json:"repos"`
}

type ParamsReposProjectDC struct {
	Projects         []Project
	URL              string
	BaseAPI          string
	APIVersion       string
	AccessToken      string
	BitbucketURLBase string
	NBRepos          int
	ExclusionList    *utils.ExclusionList
	Spin             *spinner.Spinner
	Choice           utils.BranchChoice
	Org              string
}

const tokenOpt = "Bearer "

func GetReposProject(projects []Project, parms ParamsReposProjectDC, exclusionList *utils.ExclusionList) ([]ProjectBranch, int) {
	var importantBranches []ProjectBranch
	nbRepos := 0
	emptyRepo := 0
	archivedRepo := 0
	excludedRepo := 0
	result := AnalysisResult{}
	loggers := utils.SharedLogger()

	parms.Spin.Start()
	parms.Spin.FinalMSG = fmt.Sprintf("\n✅ The number of project(s) to analyze is %d\n\n", len(projects))
	parms.Spin.Stop()

	for _, project := range projects {
		fmt.Print("\n")
		loggers.Infof("\t🟢  Analyse Project: %s ", project.Name)
		urlrepos := fmt.Sprintf("%s%s%s/projects/%s/repos", parms.URL, parms.BaseAPI, parms.APIVersion, project.Key)

		repos, archivedCount, excludedCount, err := fetchAllRepos(urlrepos, parms.AccessToken, exclusionList)
		if err != nil {
			loggers.Errorf("\r❌ Get Repos for each Project:%v", err)
			continue
		}
		archivedRepo += archivedCount
		excludedRepo += excludedCount

		nbRepos += len(repos)
		loggers.Infof("\t  ✅ The number of Repo(s) found is: %d", len(repos))

		api := branchAPI{url: parms.URL + parms.BaseAPI + parms.APIVersion, token: parms.AccessToken}
		picked, empty := pickBranches(project.Key, repos, parms.Org, api, parms.Choice)
		importantBranches = append(importantBranches, picked...)
		emptyRepo += empty
	}

	result.NumProjects = len(projects)
	result.NumRepositories = nbRepos
	result.ProjectBranches = importantBranches

	if err := saveAnalysisResult1("Results/config/analysis_result_bitbucket_dc.json", result); err != nil {
		loggers.Errorf("❌ Error creating Analysis file:%v", err)
		return importantBranches, emptyRepo
	}

	// Persist the per-run repository breakdown for the ResultsAll page and the
	// global PDF report.
	utils.PersistScanSummary("Results", utils.NewScanSummary("bitbucketdc", len(importantBranches), archivedRepo, emptyRepo, excludedRepo, 0), parms.Choice)

	return importantBranches, emptyRepo
}

// branchAPI is where to ask for branches, and with which token.
type branchAPI struct{ url, token string }

// pickBranches chooses the branch to count in each repository of a project. It also returns
// how many of them are empty.
func pickBranches(project string, repos []Repo, org string, api branchAPI, choice utils.BranchChoice) ([]ProjectBranch, int) {
	var picked []ProjectBranch
	empty := 0
	for _, repo := range repos {
		branch, err := pickBranch(project, repo, api, choice)
		if errors.Is(err, utils.ErrNoBranches) {
			empty++
		}
		if err != nil {
			continue
		}
		utils.SharedLogger().Infof("\t   ✅ Repo: <%s> - Branch: <%s>", repo.Slug, branch)
		picked = append(picked, ProjectBranch{Org: org, ProjectKey: project, RepoSlug: repo.Slug, MainBranch: branch})
	}
	return picked, empty
}

// pickBranch chooses the branch to count in a repository. The listing says everything there
// is to know: which branches there are, whether one is the default, and that a repository
// without any is empty.
func pickBranch(project string, repo Repo, api branchAPI, choice utils.BranchChoice) (string, error) {
	ref := utils.RepoRef{Org: project, Name: repo.Slug}
	branches, err := fetchAllBranches(fmt.Sprintf("%s/projects/%s/repos/%s/branches", api.url, project, repo.Slug), api.token)
	if err != nil {
		return "", utils.RecordUnreadable(ref, choice.Name, err)
	}

	var list utils.BranchList
	for _, branch := range branches {
		list.Names = append(list.Names, branch.Name)
		if branch.IsDefault {
			list.Default = branch.Name
		}
	}
	return choice.Pick(ref, list)
}

func GetRepos(project string, repos []Repo, parms ParamsReposDC) ([]ProjectBranch, int) {
	loggers := utils.SharedLogger()
	result := AnalysisResult{}

	fmt.Printf("\n")
	loggers.Infof("🟢 Analyse Project: %s ", project)

	api := branchAPI{url: parms.URL + parms.BaseAPI + parms.APIVersion, token: parms.AccessToken}
	importantBranches, emptyRepo := pickBranches(project, repos, parms.Org, api, parms.Choice)

	result.NumProjects = 1
	result.NumRepositories = len(repos)
	result.ProjectBranches = importantBranches

	if err := saveAnalysisResult(result); err != nil {
		logAndExit(fmt.Sprintf("❌ Error creating Analysis file: %v\n", err), parms.Spin)
	}

	// Persist the scan summary for the explicitly-requested repos. Archived and
	// excluded repos are filtered out before this point, so only the analyzed and
	// empty counts are meaningful here.
	utils.PersistScanSummary("Results", utils.NewScanSummary("bitbucketdc", len(importantBranches), 0, emptyRepo, 0, 0), parms.Choice)

	return importantBranches, emptyRepo
}

func logAndExit(message string, spin *spinner.Spinner) {
	loggers := utils.SharedLogger()
	loggers.Errorln(message)
	if spin != nil {
		spin.Stop()
	}
	os.Exit(1)
}

func saveAnalysisResult(result AnalysisResult) error {
	file, err := os.Create("Results/config/analysis_result_bitbucket_dc.json")
	if err != nil {
		return err
	}
	defer file.Close()

	encoder := json.NewEncoder(file)
	return encoder.Encode(result)
}

func saveAnalysisResult1(filePath string, result AnalysisResult) error {
	file, err := os.Create(filePath)
	if err != nil {
		return err
	}
	defer file.Close()

	encoder := json.NewEncoder(file)
	return encoder.Encode(result)
}

func GetProjectBitbucketList(platformConfig map[string]interface{}, exclusionFile string) ([]ProjectBranch, error) {
	var importantBranches []ProjectBranch
	var exclusionList *utils.ExclusionList
	var err error
	var emptyRepos int
	loggers := utils.SharedLogger()

	bitbucketURLBase := utils.ServerURL(platformConfig["Url"].(string))
	bitbucketURL := fmt.Sprintf("%s%s%s/projects", bitbucketURLBase, platformConfig["Baseapi"].(string), platformConfig["Apiver"].(string))

	loggers.Infof("🔎 Analysis of devops platform objects ...")

	spin := spinner.New(spinner.CharSets[35], 100*time.Millisecond)
	spin.Prefix = "Get Projects... "
	spin.Color("green", "bold")

	// Load Exclusion List
	exclusionList, err = loadOrCreateExclusionList(exclusionFile)
	if err != nil {
		loggers.Errorf("\n❌ Error Reading Exclusion File <%s>: %v\n", exclusionFile, err)
		return nil, err
	}

	// Determine the Projects and Repos to Analyze
	projects, repos, err := determineProjectsAndRepos(platformConfig, exclusionList, bitbucketURL, spin)
	if err != nil {
		return nil, err
	}
	// Analyze Projects and Repos

	if len(repos) == 0 {
		parms := ParamsReposProjectDC{
			URL:              bitbucketURLBase,
			BaseAPI:          platformConfig["Baseapi"].(string),
			APIVersion:       platformConfig["Apiver"].(string),
			AccessToken:      platformConfig["AccessToken"].(string),
			BitbucketURLBase: bitbucketURLBase,
			ExclusionList:    exclusionList,
			Spin:             spin,
			Choice:           utils.BranchChoiceFromConfig(platformConfig),
			Org:              platformConfig["Organization"].(string),
		}
		importantBranches, emptyRepos = GetReposProject(projects, parms, exclusionList)
	} else {
		parms := ParamsReposDC{
			Projects:         platformConfig["Project"].(string),
			URL:              bitbucketURLBase,
			BaseAPI:          platformConfig["Baseapi"].(string),
			APIVersion:       platformConfig["Apiver"].(string),
			AccessToken:      platformConfig["AccessToken"].(string),
			BitbucketURLBase: bitbucketURLBase,
			ExclusionList:    exclusionList,
			Choice:           utils.BranchChoiceFromConfig(platformConfig),
			Spin:             spin,
			Org:              platformConfig["Organization"].(string),
		}
		importantBranches, emptyRepos = GetRepos(platformConfig["Project"].(string), repos, parms)

	}

	logSummary(len(importantBranches), emptyRepos)
	return importantBranches, nil
}

func loadOrCreateExclusionList(exclusionFile string) (*utils.ExclusionList, error) {
	if exclusionFile == "0" {
		return &utils.ExclusionList{
			Projects: make(map[string]bool),
			Repos:    make(map[string]bool),
		}, nil
	}
	return utils.LoadExclusionList(exclusionFile)
}

func determineProjectsAndRepos(platformConfig map[string]interface{}, exclusionList *utils.ExclusionList, bitbucketURL string, spin *spinner.Spinner) ([]Project, []Repo, error) {
	var projects []Project
	var repos []Repo
	var err error
	loggers := utils.SharedLogger()

	project := platformConfig["Project"].(string)
	repo := platformConfig["Repos"].(string)

	if project == "" && repo == "" {
		spin.Start()
		projects, err = fetchAllProjects(bitbucketURL, platformConfig["AccessToken"].(string), exclusionList)
		spin.Stop()
	} else if project != "" && repo == "" {
		if isProjectExcluded1(project, *exclusionList) {
			return nil, nil, fmt.Errorf("project %s is excluded from the analysis", project)
		}
		spin.Start()
		projects, err = fetchOnelProjects(fmt.Sprintf("%s/%s", bitbucketURL, project), platformConfig["AccessToken"].(string), exclusionList)
		spin.Stop()
	} else if project != "" && repo != "" {
		// One or more specific repositories were requested (comma-separated).
		// Fetch each in turn; skip (don't abort) any that are excluded or fail
		// so the remaining requested repos still analyze.
		spin.Start()
		requested := 0
		seen := make(map[string]bool)
		for _, r := range strings.Split(repo, ",") {
			repoName := strings.TrimSpace(r)
			if repoName == "" || seen[repoName] {
				continue
			}
			seen[repoName] = true
			requested++
			Texclude := project + "/" + repoName
			if isProjectAndRepoExcluded(Texclude, *exclusionList) {
				loggers.Infof("⏭️  Skipping <%s/%s>: excluded from the analysis", project, repoName)
				continue
			}
			oneRepo, ferr := fetchOneRepos(fmt.Sprintf("%s/%s/repos/%s", bitbucketURL, project, repoName), platformConfig["AccessToken"].(string), exclusionList)
			if errors.Is(ferr, utils.ErrTokenRejected) {
				spin.Stop()
				return nil, nil, ferr
			}
			if ferr != nil {
				loggers.Errorf("❌ Error fetching repository <%s/%s>: %v — skipping", project, repoName, ferr)
				continue
			}
			repos = append(repos, oneRepo...)
		}
		spin.Stop()
		// At least one repo was requested but none could be resolved (all
		// excluded, archived, missing, or unreachable). Fail loudly rather than
		// silently falling through to an empty all-projects scan.
		if requested > 0 && len(repos) == 0 {
			return nil, nil, fmt.Errorf("none of the requested repositories in project %s could be analyzed: %s", project, repo)
		}
	} else {
		return nil, nil, fmt.Errorf("project name is empty")
	}

	if err != nil {
		return nil, nil, fmt.Errorf("error fetching projects or repos: %w", err)
	}
	return projects, repos, nil
}

func logSummary(analyzed, empty int) {
	loggers := utils.SharedLogger()
	fmt.Print("\n")
	loggers.Infof("✅ Total repositories that will be analyzed: %d - Find empty : %d\n", analyzed, empty)
}

func fetchAllProjects(baseURL, accessToken string, exclusionList *utils.ExclusionList) ([]Project, error) {
	var allProjects []Project
	url := baseURL
	for {
		projectsResp, err := fetchProjects(url, accessToken, true)
		if err != nil {
			return nil, err
		}
		projectResponse := projectsResp.(*ProjectResponse)

		for _, project := range projectResponse.Values {

			if len(exclusionList.Projects) == 0 && len(exclusionList.Repos) == 0 {
				allProjects = append(allProjects, project)
			} else {
				if !isProjectExcluded(exclusionList, project.Key) {
					allProjects = append(allProjects, project)
				}
			}
		}

		if projectResponse.IsLastPage {
			break
		}
		url = fmt.Sprintf("%s?start=%d", baseURL, projectResponse.NextPageStart)
	}
	return allProjects, nil
}

func fetchOnelProjects(url, accessToken string, exclusionList *utils.ExclusionList) ([]Project, error) {
	var allProjects []Project
	loggers := utils.SharedLogger()

	projectsResp, err := fetchProjects(url, accessToken, false)
	if err != nil {
		return nil, err
	}
	project := projectsResp.(*Project)

	if len(project.Key) == 0 {
		loggers.Errorf("❌ Error Project not exist")
		os.Exit(1)
	}
	if len(exclusionList.Projects) == 0 && len(exclusionList.Repos) == 0 {
		allProjects = append(allProjects, *project)
	} else {
		if !isProjectExcluded(exclusionList, project.Key) {
			allProjects = append(allProjects, *project)
		}
	}

	return allProjects, nil
}

func fetchOneRepos(url, accessToken string, exclusionList *utils.ExclusionList) ([]Repo, error) {
	var allRepos []Repo
	loggers := utils.SharedLogger()

	reposResp, err := fetchRepos(url, accessToken, false)
	if err != nil {
		return nil, err
	}
	repo := reposResp.(*Repo)

	if len(repo.Name) == 0 {
		return nil, fmt.Errorf("repository or project does not exist")
	}

	if repo.Archived {
		loggers.Infof("⏭️  Skipping <%s>: archived", repo.Name)
		return allRepos, nil
	}

	KEYTEST := repo.Project.Key + "/" + repo.Slug

	if len(exclusionList.Projects) == 0 && len(exclusionList.Repos) == 0 {
		allRepos = append(allRepos, *repo)
	} else {
		if !isRepoExcluded(exclusionList, KEYTEST) {
			allRepos = append(allRepos, *repo)
		}
	}

	return allRepos, nil
}

func fetchProjects(url, accessToken string, isProjectResponse bool) (interface{}, error) {
	var projectsResp interface{} = &Project{}
	if isProjectResponse {
		projectsResp = &ProjectResponse{}
	}
	if err := fetchJSON(url, accessToken, projectsResp); err != nil {
		return nil, err
	}

	return projectsResp, nil
}

// fetchJSON sends an authenticated GET request and decodes the reply into result. Any
// status other than 200 is an error. An error reply is valid JSON too, and decoding it as
// a page of results gives an empty page that is not the last one: the caller would then
// ask for the next page forever.
func fetchJSON(url, accessToken string, result interface{}) error {
	loggers := utils.SharedLogger()

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", tokenOpt+accessToken)

	loggers.Debugf("GET %s", url)
	resp, err := utils.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	loggers.Debugf("GET %s → %s", url, resp.Status)

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return refusedRequestError(resp.StatusCode, body)
	}

	return json.Unmarshal(body, result)
}

// refusedRequestError explains a reply other than 200, with Bitbucket's own message when
// the reply carries one.
func refusedRequestError(status int, body []byte) error {
	detail := fmt.Sprintf("HTTP %d", status)
	var reply ErrorResponse
	if json.Unmarshal(body, &reply) == nil && len(reply.Errors) > 0 && reply.Errors[0].Message != "" {
		detail += ": " + reply.Errors[0].Message
	}

	switch status {
	case http.StatusUnauthorized:
		return fmt.Errorf("%w (%s)", utils.ErrTokenRejected, detail)
	case http.StatusForbidden:
		return fmt.Errorf("the access token does not have the required permissions (%s)", detail)
	case http.StatusNotFound:
		return fmt.Errorf("not found on the server (%s)", detail)
	default:
		return fmt.Errorf("the server refused the request (%s)", detail)
	}
}

func isProjectAndRepoExcluded(repoName string, exclusionList utils.ExclusionList) bool {

	excluded, repoExcluded := exclusionList.Repos[repoName]
	return repoExcluded && excluded
}

func isProjectExcluded1(projectName string, exclusionList utils.ExclusionList) bool {
	_, found := exclusionList.Projects[projectName]
	return found
}
func isProjectExcluded(exclusionList *utils.ExclusionList, project string) bool {
	_, excluded := exclusionList.Projects[project]
	return excluded
}

func isRepoExcluded(exclusionList *utils.ExclusionList, repo string) bool {
	_, excluded := exclusionList.Repos[repo]
	return excluded
}

// fetchAllRepos returns the analyzable repositories for a project along with the
// number skipped because they are archived or excluded, so the scan summary can
// report the full breakdown.
func fetchAllRepos(baseURL, accessToken string, exclusionList *utils.ExclusionList) ([]Repo, int, int, error) {
	var allRepos []Repo
	var archivedCount, excludedCount int
	loggers := utils.SharedLogger()
	url := baseURL
	for {
		reposResp, err := fetchRepos(url, accessToken, true)
		if err != nil {
			return nil, 0, 0, err
		}
		ReposResponse := reposResp.(*RepoResponse)
		for _, repo := range ReposResponse.Values {
			KEYTEST := repo.Project.Key + "/" + repo.Slug

			if repo.Archived {
				loggers.Debugf("→ repo %s: skipped (archived)", KEYTEST)
				archivedCount++
				utils.RecordNotCounted(utils.NotCountedArchived, repo.Project.Key, repo.Slug, time.Time{})
				continue
			}

			if len(exclusionList.Projects) == 0 && len(exclusionList.Repos) == 0 {
				allRepos = append(allRepos, repo)
			} else {
				if isRepoExcluded(exclusionList, KEYTEST) {
					loggers.Debugf("→ repo %s: skipped (excluded)", KEYTEST)
					excludedCount++
				} else {
					allRepos = append(allRepos, repo)
				}
			}

		}

		if ReposResponse.IsLastPage {
			break
		}
		url = fmt.Sprintf("%s?start=%d", baseURL, ReposResponse.NextPageStart)
	}
	return allRepos, archivedCount, excludedCount, nil
}

func fetchRepos(url, accessToken string, isProjectResponse bool) (interface{}, error) {
	var reposResp interface{} = &Repo{}
	if isProjectResponse {
		reposResp = &RepoResponse{}
	}
	if err := fetchJSON(url, accessToken, reposResp); err != nil {
		return nil, err
	}

	return reposResp, nil
}

func fetchAllBranches(baseURL, accessToken string) ([]Branch, error) {
	var allBranches []Branch
	url := baseURL + "?limit=100"
	for {
		branchesResp, err := fetchBranches(url, accessToken)
		if err != nil {
			return nil, err
		}
		allBranches = append(allBranches, branchesResp.Values...)
		if branchesResp.IsLastPage {
			break
		}
		url = fmt.Sprintf("%s?limit=100&start=%d", baseURL, branchesResp.NextPageStart)
	}
	return allBranches, nil
}

func fetchBranches(url, accessToken string) (*BranchResponse, error) {
	var branchesResp BranchResponse
	if err := fetchJSON(url, accessToken, &branchesResp); err != nil {
		return nil, err
	}

	return &branchesResp, nil
}
