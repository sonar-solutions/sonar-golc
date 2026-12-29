package getbibucket

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
	"github.com/briandowns/spinner"
	"github.com/ktrysmt/go-bitbucket"
)

type ProjectBranch struct {
	Org         string
	ProjectKey  string
	RepoSlug    string
	MainBranch  string
	LargestSize int
}

type SummaryStats struct {
	LargestRepo       string
	LargestRepoBranch string
	NbRepos           int
	EmptyRepo         int
	TotalExclude      int
	TotalArchiv       int
	Analyzed          int
}

type AnalysisResult struct {
	NumProjects     int
	NumRepositories int
	ProjectBranches []ProjectBranch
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

type ProjectcsResponse struct {
	Values []Projectc `json:"values"`
	Next   string     `json:"next"`
}
type ExclusionList struct {
	Projects map[string]bool
	Repos    map[string]bool
}

// ErrorReply is the body Bitbucket Cloud sends with an error status.
type ErrorReply struct {
	Error ErrorDetail `json:"error"`
}

type ErrorDetail struct {
	Message string `json:"message"`
}

type ParamsProjectBitbucket struct {
	Client           *bitbucket.Client
	Projects         []Projectc
	Workspace        string
	URL              string
	BaseAPI          string
	APIVersion       string
	AccessToken      string
	Users            string
	BitbucketURLBase string
	Organization     string
	Exclusionlist    *utils.ExclusionList
	Excludeproject   int
	Spin             *spinner.Spinner
	Stats            bool
	Choice           utils.BranchChoice
	SingleRepos      string
}

// matchesSingleRepos reports whether repoSlug is one of the repositories named
// in the (comma-separated) SingleRepos field. Surrounding whitespace and blank
// entries are ignored (e.g. "repo1, repo2 ,repo3").
func matchesSingleRepos(singleRepos, repoSlug string) bool {
	for _, name := range strings.Split(singleRepos, ",") {
		if strings.TrimSpace(name) == repoSlug {
			return true
		}
	}
	return false
}

const PrefixMsg = "Get Projects..."

// Debug-log formats for the direct HTTP calls.
const (
	logRequestFmt  = "GET %s"
	logResponseFmt = "GET %s → %s"
)

func isRepoExcluded(exclusionList *utils.ExclusionList, projectKey, repoKey string) bool {
	_, repoExcluded := exclusionList.Repos[projectKey+"/"+repoKey]
	return repoExcluded
}

// Fonction pour vérifier si un projet est exclu
func isProjectExcluded(exclusionList *utils.ExclusionList, projectKey string) bool {
	_, projectExcluded := exclusionList.Projects[projectKey]
	return projectExcluded
}

func GetProjectBitbucketListCloud(platformConfig map[string]interface{}, exclusionFile string) ([]ProjectBranch, error) {

	var totalExclude, totalArchiv, emptyRepo, exludedprojects int
	var nbRepos int

	var largestRepoBranch, largesRepo string
	var importantBranches []ProjectBranch
	var projects []Projectc
	var exclusionList *utils.ExclusionList
	var err error
	var totalSize int
	loggers := utils.SharedLogger()

	//	result := AnalysisResult{}

	loggers.Infof("🔎 Analysis of devops platform objects ...\n")

	spin := spinner.New(spinner.CharSets[35], 100*time.Millisecond)
	spin.Prefix = "Processing"
	spin.Color("green", "bold")

	exclusionList, err = loadExclusionFileOrCreateNew(exclusionFile)
	if err != nil {
		loggers.Errorf("❌ Error Read Exclusion File <%s>: %v", exclusionFile, err)
		spin.Stop()
		return nil, err
	}

	// Get Users and AccessToken for authentication
	users := ""
	if usersVal, ok := platformConfig["Users"]; ok && usersVal != nil {
		users = usersVal.(string)
	}
	accessToken := platformConfig["AccessToken"].(string)

	// Create client - will be used for some operations, but we'll use direct HTTP for auth-sensitive calls
	client := bitbucket.NewOAuthbearerToken(accessToken)

	project := platformConfig["Project"].(string)
	repos := platformConfig["Repos"].(string)
	bitbucketURLBase := fmt.Sprintf("%s%s/", utils.ServerURL(platformConfig["Url"].(string)), platformConfig["Apiver"].(string))

	projects, exludedprojects, err = getProjectsToAnalyse(platformConfig["Workspace"].(string), project, repos, accessToken, users, bitbucketURLBase, exclusionList)
	if err != nil {
		spin.Stop()
		return nil, err
	}
	spin.Stop()

	params := getCommonParams(client, platformConfig, projects, exclusionList, exludedprojects, spin, bitbucketURLBase)
	importantBranches, emptyRepo, nbRepos, totalExclude, totalArchiv, err = getRepoAnalyse(params)
	if err != nil {
		spin.Stop()
		return nil, err
	}

	largestRepoBranch, largesRepo = findLargestRepository(importantBranches, &totalSize)

	result := AnalysisResult{
		NumRepositories: nbRepos,
		ProjectBranches: importantBranches,
	}
	if err := SaveResult(result); err != nil {
		fmt.Println("❌ Error Save Result of Analysis :", err)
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
	// global PDF report. Scanned is derived from the sum.
	utils.PersistScanSummary("Results", utils.NewScanSummary("bitbucket", len(importantBranches), totalArchiv, emptyRepo, totalExclude, 0), params.Choice)

	printSummary(params.Organization, stats)

	return importantBranches, nil
}

func findLargestRepository(importantBranches []ProjectBranch, totalSize *int) (string, string) {

	var largestRepoBranch, largesRepo string
	largestRepoSize := 0

	for _, branch := range importantBranches {
		if branch.LargestSize > largestRepoSize {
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
	loggers.Infof("✅ Total Repositories that will be analyzed: %d - Find empty : %d - Excluded : %d - Archived : %d", stats.Analyzed, stats.EmptyRepo, stats.TotalExclude, stats.TotalArchiv)
}

func loadExclusionFileOrCreateNew(exclusionFile string) (*utils.ExclusionList, error) {
	if exclusionFile == "0" {
		return &utils.ExclusionList{
			Projects: make(map[string]bool),
			Repos:    make(map[string]bool),
		}, nil
	}
	return utils.LoadExclusionList(exclusionFile)
}

// getAuthHeader returns the Authorization header value
// Uses Basic Auth if Users is provided, otherwise Bearer token
func getAuthHeader(users, accessToken string) string {
	if users != "" && users != "XXXXX" {
		// Use Basic Auth: base64(username:token)
		authString := fmt.Sprintf("%s:%s", users, accessToken)
		authB64 := base64.StdEncoding.EncodeToString([]byte(authString))
		return "Basic " + authB64
	}
	// Use Bearer token (default)
	return "Bearer " + accessToken
}

func getCommonParams(client *bitbucket.Client, platformConfig map[string]interface{}, project []Projectc, exclusionList *utils.ExclusionList, excludeproject int, spin *spinner.Spinner, bitbucketURLBase string) ParamsProjectBitbucket {
	users := ""
	if usersVal, ok := platformConfig["Users"]; ok && usersVal != nil {
		users = usersVal.(string)
	}

	return ParamsProjectBitbucket{
		Client:           client,
		Projects:         project,
		Workspace:        platformConfig["Workspace"].(string),
		URL:              platformConfig["Url"].(string),
		BaseAPI:          platformConfig["Baseapi"].(string),
		APIVersion:       platformConfig["Apiver"].(string),
		AccessToken:      platformConfig["AccessToken"].(string),
		Users:            users,
		BitbucketURLBase: bitbucketURLBase,
		Organization:     platformConfig["Organization"].(string),
		Exclusionlist:    exclusionList,
		Excludeproject:   excludeproject,
		Spin:             spin,
		Stats:            platformConfig["Stats"].(bool),
		Choice:           utils.BranchChoiceFromConfig(platformConfig),
		SingleRepos:      platformConfig["Repos"].(string),
	}
}

func getAllProjects(client *bitbucket.Client, workspace string, exclusionList *utils.ExclusionList) ([]Projectc, int, error) {

	var projects []Projectc
	var excludedCount int

	projectsRes, err := client.Workspaces.Projects(workspace)
	if err != nil {
		return nil, 0, err
	}

	for _, project := range projectsRes.Items {
		if isProjectExcluded(exclusionList, project.Key) {
			excludedCount++
			continue
		}

		projects = append(projects, Projectc{
			Key:         project.Key,
			UUID:        project.Uuid,
			IsPrivate:   project.Is_private,
			Name:        project.Name,
			Description: project.Description,
		})
	}

	return projects, excludedCount, nil
}

// getAllProjectsWithAuth uses direct HTTP calls with Basic Auth support
func getAllProjectsWithAuth(workspace, accessToken, users, bitbucketURLBase string, exclusionList *utils.ExclusionList) ([]Projectc, int, error) {
	var projects []Projectc
	var excludedCount int
	loggers := utils.SharedLogger()

	address := fmt.Sprintf("%sworkspaces/%s/projects", bitbucketURLBase, workspace)

	req, err := http.NewRequest("GET", address, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", getAuthHeader(users, accessToken))

	loggers.Debugf(logRequestFmt, address)
	resp, err := utils.HTTPClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	loggers.Debugf(logResponseFmt, address, resp.Status)

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, 0, refusedRequestError(resp.StatusCode, body)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, err
	}

	var projectsResponse struct {
		Values  []Projectc `json:"values"`
		Next    string     `json:"next"`
		Pagelen int        `json:"pagelen"`
		Size    int        `json:"size"`
		Page    int        `json:"page"`
	}

	err = json.Unmarshal(body, &projectsResponse)
	if err != nil {
		return nil, 0, err
	}

	for _, project := range projectsResponse.Values {
		if isProjectExcluded(exclusionList, project.Key) {
			excludedCount++
			continue
		}
		projects = append(projects, project)
	}

	// Handle pagination if needed
	nextURL := projectsResponse.Next
	for nextURL != "" {
		req, err := http.NewRequest("GET", nextURL, nil)
		if err != nil {
			break
		}
		req.Header.Set("Authorization", getAuthHeader(users, accessToken))

		resp, err := utils.HTTPClient.Do(req)
		if err != nil {
			break
		}

		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			break
		}

		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			break
		}

		var nextPage struct {
			Values []Projectc `json:"values"`
			Next   string     `json:"next"`
		}
		err = json.Unmarshal(body, &nextPage)
		if err != nil {
			break
		}

		for _, project := range nextPage.Values {
			if isProjectExcluded(exclusionList, project.Key) {
				excludedCount++
				continue
			}
			projects = append(projects, project)
		}

		nextURL = nextPage.Next
	}

	return projects, excludedCount, nil
}

// getProjectsToAnalyse picks the projects to scan: the named project keys, the
// projects holding the named repositories, or every project in the workspace.
// errCredentialsNotVerified is Bitbucket Cloud's answer to a malformed API token: a 503
// HTML page from its authorization service instead of a 401.
var errCredentialsNotVerified = errors.New("the credentials could not be verified, check the email address and the API token")

// isCredentialsError reports whether err is about the credentials rather than about what
// was requested, so asking for something else would fail the same way.
func isCredentialsError(err error) bool {
	return errors.Is(err, utils.ErrTokenRejected) || errors.Is(err, errCredentialsNotVerified)
}

// refusedRequestError explains a reply other than 200 on a single line, with Bitbucket's
// own message when the reply carries one. An HTML page is reduced to its visible words:
// the web UI only shows the last line of the log.
func refusedRequestError(status int, body []byte) error {
	detail := fmt.Sprintf("HTTP %d", status)
	if message := bitbucketMessage(body); message != "" {
		detail += ": " + message
	}

	switch {
	case status == http.StatusUnauthorized:
		return fmt.Errorf("%w (%s)", utils.ErrTokenRejected, detail)
	case status == http.StatusServiceUnavailable && strings.Contains(string(body), "ext_authz_error"):
		return fmt.Errorf("%w (HTTP %d)", errCredentialsNotVerified, status)
	default:
		return errors.New(detail)
	}
}

func bitbucketMessage(body []byte) string {
	var reply ErrorReply
	if json.Unmarshal(body, &reply) == nil && reply.Error.Message != "" {
		return reply.Error.Message
	}

	return strings.Join(strings.Fields(utils.CondenseHTMLError(string(body))), " ")
}

func getProjectsToAnalyse(workspace, project, repos, accessToken, users, bitbucketURLBase string, exclusionList *utils.ExclusionList) ([]Projectc, int, error) {
	loggers := utils.SharedLogger()

	switch {
	case len(project) != 0:
		return getSepecificProjectsWithAuth(workspace, project, accessToken, users, bitbucketURLBase, exclusionList)
	case len(repos) != 0:
		// Specific repositories without a project key: resolve each repository's
		// project, so the per-project loop reaches it.
		projects, excluded, err := getProjectsOfReposWithAuth(workspace, repos, accessToken, users, bitbucketURLBase, exclusionList)
		if err != nil {
			loggers.Errorf("\r❌ Error Get Projects of Repositories:%v", err)
		}
		return projects, excluded, err
	default:
		projects, excluded, err := getAllProjectsWithAuth(workspace, accessToken, users, bitbucketURLBase, exclusionList)
		if err != nil {
			loggers.Errorf("\r❌ Error Get All Projects:%v", err)
		}
		return projects, excluded, err
	}
}

// getProjectsOfReposWithAuth returns the distinct projects holding the
// comma-separated repository slugs. A repository that cannot be fetched is
// logged and skipped; it is an error only when none of them can be.
func getProjectsOfReposWithAuth(workspace, repoSlugs, accessToken, users, bitbucketURLBase string, exclusionList *utils.ExclusionList) ([]Projectc, int, error) {
	var projects []Projectc
	var excludedCount int
	seen := make(map[string]bool)
	found := 0
	loggers := utils.SharedLogger()

	for _, repoSlug := range strings.Split(repoSlugs, ",") {
		repoSlug = strings.TrimSpace(repoSlug)
		if repoSlug == "" {
			continue
		}

		address := fmt.Sprintf("%srepositories/%s/%s?fields=project", bitbucketURLBase, workspace, repoSlug)

		req, err := http.NewRequest("GET", address, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Authorization", getAuthHeader(users, accessToken))

		loggers.Debugf(logRequestFmt, address)
		resp, err := utils.HTTPClient.Do(req)
		if err != nil {
			loggers.Errorf("❌ Error fetching repository <%s>: %v", repoSlug, err)
			continue
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		loggers.Debugf(logResponseFmt, address, resp.Status)

		if err == nil && resp.StatusCode != http.StatusOK {
			err = refusedRequestError(resp.StatusCode, body)
		}
		if isCredentialsError(err) {
			return nil, 0, err
		}
		if err != nil {
			loggers.Errorf("❌ Error fetching repository <%s>: %v", repoSlug, err)
			continue
		}

		var repo struct {
			Project Projectc `json:"project"`
		}
		if err := json.Unmarshal(body, &repo); err != nil || repo.Project.Key == "" {
			loggers.Errorf("❌ Error reading the project of repository <%s>", repoSlug)
			continue
		}
		found++

		if seen[repo.Project.Key] {
			continue
		}
		seen[repo.Project.Key] = true

		if isProjectExcluded(exclusionList, repo.Project.Key) {
			excludedCount++
			continue
		}
		projects = append(projects, repo.Project)
	}

	if found == 0 {
		return nil, 0, fmt.Errorf("none of the requested repositories could be fetched: %s", repoSlugs)
	}
	return projects, excludedCount, nil
}

// getSepecificProjectsWithAuth uses direct HTTP calls with Basic Auth support
func getSepecificProjectsWithAuth(workspace, projectKeys, accessToken, users, bitbucketURLBase string, exclusionList *utils.ExclusionList) ([]Projectc, int, error) {
	var projects []Projectc
	var excludedCount int
	loggers := utils.SharedLogger()

	// Split projectKeys by comma if multiple projects are specified
	projectKeyList := strings.Split(projectKeys, ",")

	for _, projectKey := range projectKeyList {
		projectKey = strings.TrimSpace(projectKey)
		if projectKey == "" {
			continue
		}

		address := fmt.Sprintf("%sworkspaces/%s/projects/%s", bitbucketURLBase, workspace, projectKey)

		req, err := http.NewRequest("GET", address, nil)
		if err != nil {
			continue
		}
		req.Header.Set("Authorization", getAuthHeader(users, accessToken))

		loggers.Debugf(logRequestFmt, address)
		resp, err := utils.HTTPClient.Do(req)
		if err != nil {
			continue
		}
		loggers.Debugf(logResponseFmt, address, resp.Status)

		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			return nil, 0, fmt.Errorf("project %s: %w", projectKey, refusedRequestError(resp.StatusCode, body))
		}

		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			continue
		}

		var project Projectc
		err = json.Unmarshal(body, &project)
		if err != nil {
			continue
		}

		if isProjectExcluded(exclusionList, project.Key) {
			excludedCount++
			continue
		}

		projects = append(projects, project)
	}

	return projects, excludedCount, nil
}

func getSepecificProjects(client *bitbucket.Client, workspace, projectKeys string, exclusionList *utils.ExclusionList) ([]Projectc, int, error) {

	var projects []Projectc
	var excludedCount int

	projectsRes, err := client.Workspaces.GetProject(&bitbucket.ProjectOptions{
		Owner: workspace,
		Key:   projectKeys,
	})
	if err != nil {
		errmessage := fmt.Sprintf("%s - %v", projectKeys, err)
		err1 := fmt.Errorf("%s", errmessage)
		return nil, 0, err1
	}

	if isProjectExcluded(exclusionList, projectsRes.Key) {
		excludedCount++
		errmessage := fmt.Sprintf(" - Skipping analysis for Project %s , it is excluded", projectKeys)
		err = fmt.Errorf("%s", errmessage)
		return projects, excludedCount, err

	} else {

		projects = append(projects, Projectc{
			Key:         projectsRes.Key,
			UUID:        projectsRes.Uuid,
			IsPrivate:   projectsRes.Is_private,
			Name:        projectsRes.Name,
			Description: projectsRes.Description,
		})
	}

	return projects, excludedCount, nil
}

func getRepoAnalyse(params ParamsProjectBitbucket) ([]ProjectBranch, int, int, int, int, error) {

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
		messageF = fmt.Sprintf("✅ The number of project(s) to analyze is %d - Excluded : %d\n\n", len(params.Projects), params.Excludeproject)
	} else {
		messageF = fmt.Sprintf("✅ The number of project(s) to analyze is %d\n\n", len(params.Projects))
	}
	params.Spin.FinalMSG = messageF
	params.Spin.Stop()

	// Get Repository in each Project
	for _, project := range params.Projects {

		fmt.Print("\n")
		loggers.Infof("\t🟢  Analyse Project: %s ", project.Name)

		archivedCount, excludedCount, repos, err := listReposForProject(params, project.Key)
		if err != nil {
			if len(params.SingleRepos) == 0 {
				loggers.Errorf("❌ Get Repos for each Project:%v", err)
				spin1.Stop()
				continue
			} else {
				errmessage := fmt.Sprintf(" Get Repo %s for Project %s %v", params.SingleRepos, project.Key, err)
				spin1.Stop()
				return importantBranches, emptyRepos, NBRrepos, totalexclude, cptarchiv, fmt.Errorf("%s", errmessage)
			}
		}
		cptarchiv = cptarchiv + archivedCount
		totalexclude = totalexclude + excludedCount

		spin1.Stop()
		NBRrepo = len(repos) + archivedCount
		if archivedCount > 0 {
			loggers.Infof("\t  ✅ The number of %s found is: %d - Archived: %d", message4, NBRrepo, archivedCount)
		} else {
			loggers.Infof("\t  ✅ The number of %s found is: %d", message4, NBRrepo)
		}

		for _, repo := range repos {

			ref := utils.RepoRef{Org: project.Key, Name: repo.Slug}
			branch, err := params.Choice.Pick(ref, repoBranches(params, repo))
			if errors.Is(err, utils.ErrNoBranches) {
				emptyRepos++
			}
			if err != nil {
				continue
			}

			importantBranches = append(importantBranches, ProjectBranch{
				Org:         params.Organization,
				ProjectKey:  project.Key,
				RepoSlug:    repo.Slug,
				MainBranch:  branch,
				LargestSize: 1,
			})
			loggers.Infof("\t\t✅ Repo %d: %s - Branch: %s", len(importantBranches), repo.Slug, branch)
		}

		NBRrepos += NBRrepo

	}

	return importantBranches, emptyRepos, NBRrepos, totalexclude, cptarchiv, nil

}

// listReposForProject returns the repositories to analyze. Which of them are empty is only
// known once their branches are looked up, see repoBranches.
func listReposForProject(parms ParamsProjectBitbucket, projectKey string) (int, int, []*bitbucket.Repository, error) {
	var allRepos []*bitbucket.Repository
	var archivedCount, excludedCount int
	loggers := utils.SharedLogger()

	// Use direct HTTP calls with Basic Auth support
	address := fmt.Sprintf("%srepositories/%s?q=project.key=\"%s\"&pagelen=100", parms.BitbucketURLBase, parms.Workspace, projectKey)

	for address != "" {
		req, err := http.NewRequest("GET", address, nil)
		if err != nil {
			return 0, 0, nil, err
		}
		req.Header.Set("Authorization", getAuthHeader(parms.Users, parms.AccessToken))

		resp, err := utils.HTTPClient.Do(req)
		if err != nil {
			return 0, 0, nil, err
		}

		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			return 0, 0, nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
		}

		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return 0, 0, nil, err
		}

		var reposResponse struct {
			Values []struct {
				Type     string `json:"type"`
				FullName string `json:"full_name"`
				Links    struct {
					Self struct {
						Href string `json:"href"`
					} `json:"self"`
				} `json:"links"`
				Name       string    `json:"name"`
				Slug       string    `json:"slug"`
				UUID       string    `json:"uuid"`
				IsPrivate  bool      `json:"is_private"`
				IsArchived bool      `json:"is_archived"`
				UpdatedOn  time.Time `json:"updated_on"`
				Mainbranch struct {
					Name string `json:"name"`
				} `json:"mainbranch"`
				Project struct {
					Key string `json:"key"`
				} `json:"project"`
			} `json:"values"`
			Next    string `json:"next"`
			Pagelen int    `json:"pagelen"`
			Size    int    `json:"size"`
			Page    int    `json:"page"`
		}

		err = json.Unmarshal(body, &reposResponse)
		if err != nil {
			return 0, 0, nil, err
		}

		// Convert to bitbucket.Repository format
		var reposResItems []bitbucket.Repository
		for _, repo := range reposResponse.Values {
			if repo.IsArchived {
				loggers.Debugf("→ repo %s/%s: skipped (archived)", projectKey, repo.Slug)
				archivedCount++
				utils.RecordNotCounted(utils.NotCountedArchived, projectKey, repo.Slug, repo.UpdatedOn)
				continue
			}
			bbRepo := bitbucket.Repository{
				Full_name:  repo.FullName,
				Slug:       repo.Slug,
				Uuid:       repo.UUID,
				Is_private: repo.IsPrivate,
			}
			if repo.Mainbranch.Name != "" {
				bbRepo.Mainbranch = bitbucket.RepositoryBranch{
					Name: repo.Mainbranch.Name,
				}
			}
			reposResItems = append(reposResItems, bbRepo)
		}

		// Create a RepositoriesRes-like structure for listRepos
		reposRes := &bitbucket.RepositoriesRes{
			Items:   reposResItems,
			Pagelen: int32(reposResponse.Pagelen),
			Page:    int32(reposResponse.Page),
			Size:    int32(reposResponse.Size),
		}

		excluded, repos := listRepos(parms, projectKey, reposRes)
		excludedCount += excluded
		allRepos = append(allRepos, repos...)

		address = reposResponse.Next
	}

	return archivedCount, excludedCount, allRepos, nil
}

// listRepos keeps the repositories of a page that are not excluded and, when specific
// repositories were requested (comma-separated), only those.
func listRepos(parms ParamsProjectBitbucket, projectKey string, reposRes *bitbucket.RepositoriesRes) (int, []*bitbucket.Repository) {
	var allRepos []*bitbucket.Repository
	var excludedCount int
	loggers := utils.SharedLogger()

	for _, repo := range reposRes.Items {
		if len(parms.SingleRepos) != 0 && !matchesSingleRepos(parms.SingleRepos, repo.Slug) {
			continue
		}
		if isRepoExcluded(parms.Exclusionlist, projectKey, repo.Slug) {
			loggers.Infof("⏭️  Skipping repo %s/%s: excluded", projectKey, repo.Slug)
			excludedCount++
			continue
		}
		loggers.Debugf("→ repo %s/%s: analyzing", projectKey, repo.Slug)
		allRepos = append(allRepos, &repo)
	}
	return excludedCount, allRepos
}

// repoBranches looks up the branches of one repository.
func repoBranches(parms ParamsProjectBitbucket, repo *bitbucket.Repository) utils.BranchSource {
	hasBranch := func(name string) (bool, error) {
		// The query compares the whole name; %q keeps a quote in it from ending it early.
		names, err := fetchBranches(parms, repo.Slug, url.Values{"q": {fmt.Sprintf("name=%q", name)}})
		return slices.Contains(names, name), err
	}
	return utils.BranchFuncs{
		Default: func() (string, error) {
			name := repo.Mainbranch.Name
			if name == "" {
				return "", nil
			}
			// Bitbucket also names the main branch of an empty repository.
			found, err := hasBranch(name)
			if !found {
				name = ""
			}
			return name, err
		},
		Has:  hasBranch,
		List: func() ([]string, error) { return fetchBranches(parms, repo.Slug, url.Values{}) },
	}
}

// fetchBranches returns the names of the branches a query selects, or of all of them.
func fetchBranches(parms ParamsProjectBitbucket, repoSlug string, query url.Values) ([]string, error) {
	var names []string
	query.Set("pagelen", "100")
	query.Set("fields", "values.name,next")
	next := fmt.Sprintf("%srepositories/%s/%s/refs/branches?%s", parms.BitbucketURLBase, parms.Workspace, repoSlug, query.Encode())
	for next != "" {
		var page struct {
			Values []struct {
				Name string `json:"name"`
			} `json:"values"`
			Next string `json:"next"`
		}
		if err := fetchJSON(parms, next, &page); err != nil {
			return nil, err
		}
		for _, branch := range page.Values {
			names = append(names, branch.Name)
		}
		next = page.Next
	}
	return names, nil
}

// fetchJSON sends an authenticated GET request and decodes the reply into result. Any
// status other than 200 is an error.
func fetchJSON(parms ParamsProjectBitbucket, address string, result any) error {
	loggers := utils.SharedLogger()

	req, err := http.NewRequest(http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", getAuthHeader(parms.Users, parms.AccessToken))

	loggers.Debugf(logRequestFmt, address)
	resp, err := utils.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	loggers.Debugf(logResponseFmt, address, resp.Status)

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return refusedRequestError(resp.StatusCode, body)
	}
	return json.Unmarshal(body, result)
}

func SaveResult(result AnalysisResult) error {

	loggers := utils.SharedLogger()
	// Open or create the file
	file, err := os.Create("Results/config/analysis_result_bitbucket.json")
	if err != nil {
		loggers.Errorf("❌ Error creating Analysis file:%v", err)
		return err
	}
	defer file.Close()

	// Create a JSON encoder
	encoder := json.NewEncoder(file)

	// Encode the result and write it to the file
	if err := encoder.Encode(result); err != nil {
		loggers.Errorf("❌ Error encoding JSON file <Results/config/analysis_result_bitbucket.json> :%v", err)
		return err
	}
	fmt.Print("\n")
	loggers.Infof("✅ Result saved successfully!\n")
	return nil
}
