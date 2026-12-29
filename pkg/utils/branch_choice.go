package utils

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Reasons a repository has no branch to count. Pick has already recorded the repository for
// the reports when it returns one of them.
var (
	// ErrBranchNotFound is a repository without the branch the user named, when the user
	// chose to skip those.
	ErrBranchNotFound = errors.New("branch not found")
	// ErrNoBranches is a repository with no branches at all.
	ErrNoBranches = errors.New("the repository has no branches")
)

// BranchChoice is which branch to count in every repository.
type BranchChoice struct {
	// Name is the branch the user named. Empty counts each repository's default branch.
	Name string
	// SkipMissing leaves out a repository that does not have the named branch. Otherwise its
	// default branch is counted.
	SkipMissing bool
}

// BranchChoiceFromConfig reads the choice from a platform's settings.
func BranchChoiceFromConfig(platformConfig map[string]interface{}) BranchChoice {
	if useDefault, _ := platformConfig["DefaultBranch"].(bool); useDefault {
		return BranchChoice{}
	}
	name, _ := platformConfig["Branch"].(string)
	skip, _ := platformConfig["SkipMissingBranch"].(bool)
	return BranchChoice{Name: strings.TrimSpace(name), SkipMissing: skip}
}

// BranchSource answers questions about the branches of one repository. Each is asked only
// when the answer is needed, because it can cost a request.
type BranchSource interface {
	// DefaultBranch is empty when none is set, or when the one set does not exist.
	DefaultBranch() (string, error)
	// HasBranch reports whether a branch with exactly this name exists.
	HasBranch(name string) (bool, error)
	// Branches lists every branch.
	Branches() ([]string, error)
}

// BranchList is the BranchSource of a platform that lists the branches in one go.
type BranchList struct {
	Default string
	Names   []string
}

// DefaultBranch implements BranchSource.
func (l BranchList) DefaultBranch() (string, error) {
	if slices.Contains(l.Names, l.Default) {
		return l.Default, nil
	}
	return "", nil
}

// HasBranch implements BranchSource.
func (l BranchList) HasBranch(name string) (bool, error) { return slices.Contains(l.Names, name), nil }

// Branches implements BranchSource.
func (l BranchList) Branches() ([]string, error) { return l.Names, nil }

// BranchFuncs is the BranchSource of a platform that is asked one question at a time.
type BranchFuncs struct {
	Default func() (string, error)
	Has     func(name string) (bool, error)
	List    func() ([]string, error)
}

// DefaultBranch implements BranchSource.
func (f BranchFuncs) DefaultBranch() (string, error) { return f.Default() }

// HasBranch implements BranchSource.
func (f BranchFuncs) HasBranch(name string) (bool, error) { return f.Has(name) }

// Branches implements BranchSource.
func (f BranchFuncs) Branches() ([]string, error) { return f.List() }

// RepoRef identifies a repository in the log and in the reports.
type RepoRef struct {
	// Org is the project or organization. Empty when Name is already a full path.
	Org  string
	Name string
	// LastPush may be zero.
	LastPush time.Time
}

func (r RepoRef) String() string {
	if r.Org == "" {
		return r.Name
	}
	return r.Org + "/" + r.Name
}

// Pick returns the branch to count in a repository. An error means the repository is left
// out: Pick has then logged and recorded why, so the caller only has to move on.
func (c BranchChoice) Pick(repo RepoRef, source BranchSource) (string, error) {
	loggers := SharedLogger()

	if c.Name != "" {
		found, err := source.HasBranch(c.Name)
		if err != nil {
			return "", RecordUnreadable(repo, c.Name, err)
		}
		if found {
			return c.Name, nil
		}
	}

	// Also asked when the repository will be skipped: one without any branch is listed as
	// empty, and not as missing the one the user named.
	branch, err := defaultBranchOf(source)
	switch {
	case errors.Is(err, ErrNoBranches):
		loggers.Infof("⏭️  Skipping repo %s: empty", repo)
		RecordNotCounted(NotCountedEmpty, repo.Org, repo.Name, repo.LastPush)
		return "", err
	case err != nil:
		return "", RecordUnreadable(repo, c.Name, err)
	}

	if c.Name == "" {
		return branch, nil
	}
	if c.SkipMissing {
		loggers.Warnf("⚠️  Skipping repo %s: it has no branch <%s>, so it is not in the total", repo, c.Name)
		RecordNotCounted(NotCountedNoBranch, repo.Org, repo.Name, repo.LastPush)
		return "", ErrBranchNotFound
	}
	loggers.Infof("ℹ️  Repo %s has no branch <%s>: counting its default branch <%s>", repo, c.Name, branch)
	recordOtherBranch(OtherBranchRepo{Org: repo.Org, Repository: repo.Name, Branch: branch})
	return branch, nil
}

// defaultBranchOf returns the default branch. A repository can have code and no usable
// default branch: it was never set, or it is set to a branch nobody pushed. Its main line
// is then most likely called main or master. Failing that, any branch is better than
// leaving the code out of the total.
func defaultBranchOf(source BranchSource) (string, error) {
	branch, err := source.DefaultBranch()
	if err != nil || branch != "" {
		return branch, err
	}
	names, err := source.Branches()
	if err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", ErrNoBranches
	}
	for _, usual := range []string{"main", "master"} {
		if slices.Contains(names, usual) {
			return usual, nil
		}
	}
	return names[0], nil
}

// RecordUnreadable logs and records a repository whose branches could not be read, so the
// reports list it with the reason. It returns the error to pass on.
func RecordUnreadable(repo RepoRef, branch string, cause error) error {
	err := fmt.Errorf("cannot read its branches: %w", cause)
	SharedLogger().Errorf("❌ Skipping repo %s: %v", repo, err)
	discovery.Lock()
	defer discovery.Unlock()
	discovery.failed = append(discovery.failed, SkippedRepo{
		ProjectKey: repo.Org,
		RepoSlug:   repo.Name,
		Branch:     branch,
		Reason:     strings.Join(strings.Fields(err.Error()), " "),
	})
	return err
}

// OtherBranchRepo is a repository counted on another branch than the one the user named,
// because it does not have that one.
type OtherBranchRepo struct {
	Org        string `json:"Org,omitempty"`
	Repository string `json:"Repository"`
	Branch     string `json:"Branch"`
}

func recordOtherBranch(repo OtherBranchRepo) {
	discovery.Lock()
	defer discovery.Unlock()
	discovery.otherBranch = append(discovery.otherBranch, repo)
}
