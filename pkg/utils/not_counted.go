package utils

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// NotCountedReason says why a repository found on the platform was never analyzed.
type NotCountedReason string

const (
	// NotCountedArchived is an archived repository, or a disabled one on Azure DevOps.
	NotCountedArchived NotCountedReason = "archived"
	// NotCountedEmpty is a repository with no commits.
	NotCountedEmpty NotCountedReason = "empty"
	// NotCountedNoBranch is a repository without the branch the user named, when the user
	// chose to skip those.
	NotCountedNoBranch NotCountedReason = "no-branch"
)

// NotCountedRepo names a repository the discovery phase left out, so the results page can
// list them: ScanSummary only says how many there were.
type NotCountedRepo struct {
	Org        string           `json:"Org,omitempty"`
	Repository string           `json:"Repository"`
	Reason     NotCountedReason `json:"Reason"`
	// LastPush is the day of the last push, as YYYY-MM-DD. Empty when the platform's
	// listing does not say.
	LastPush string `json:"LastPush,omitempty"`
}

// discovery collects what happened to the repositories during discovery until the scan
// summary is saved. It is shared by the whole process because one process runs one scan,
// and the platforms decide what to leave out several calls below the one that saves the
// summary.
var discovery struct {
	sync.Mutex
	discoveryRecords
}

type discoveryRecords struct {
	notCounted  []NotCountedRepo
	otherBranch []OtherBranchRepo
	failed      []SkippedRepo
	unlisted    []Unlisted
}

// RecordNotCounted notes a repository the discovery phase left out. lastPush may be zero.
func RecordNotCounted(reason NotCountedReason, org, repository string, lastPush time.Time) {
	repo := NotCountedRepo{Org: org, Repository: repository, Reason: reason}
	if !lastPush.IsZero() {
		repo.LastPush = lastPush.Format(time.DateOnly)
	}
	discovery.Lock()
	defer discovery.Unlock()
	discovery.notCounted = append(discovery.notCounted, repo)
}

// takeDiscoveryRecords returns what was recorded and starts over.
func takeDiscoveryRecords() discoveryRecords {
	discovery.Lock()
	defer discovery.Unlock()
	records := discovery.discoveryRecords
	discovery.discoveryRecords = discoveryRecords{}
	return records
}

// notCountedReport is the on-disk envelope persisted to
// Results/config/analysis_not_counted.json.
type notCountedReport struct {
	Repositories []NotCountedRepo `json:"Repositories"`
}

// NotCountedReposPath returns the canonical location of the list for a base Results
// directory.
func NotCountedReposPath(baseResultsDir string) string {
	return filepath.Join(baseResultsDir, "config", "analysis_not_counted.json")
}

// SaveNotCountedRepos writes the list, sorted by name. It is always rewritten, an empty
// list included, so a new scan clears the previous one's.
func SaveNotCountedRepos(baseResultsDir string, repos []NotCountedRepo) error {
	sorted := append([]NotCountedRepo{}, repos...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return strings.ToLower(sorted[i].Repository) < strings.ToLower(sorted[j].Repository)
	})
	path := NotCountedReposPath(baseResultsDir)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(notCountedReport{Repositories: sorted}, "", "    ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

// LoadNotCountedRepos reads the list for a base Results directory. A missing or
// unreadable file yields none: the page then shows the counts without the names.
func LoadNotCountedRepos(baseResultsDir string) []NotCountedRepo {
	data, err := os.ReadFile(NotCountedReposPath(baseResultsDir))
	if err != nil {
		return nil
	}
	var rep notCountedReport
	if err := json.Unmarshal(data, &rep); err != nil {
		return nil
	}
	return rep.Repositories
}
