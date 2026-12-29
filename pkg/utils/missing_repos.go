package utils

import (
	"errors"
	"regexp"
	"strings"
)

// Unlisted is a project or group whose repositories could not be listed. How many it has is
// unknown, so it cannot be among the repositories a scan counts: the reports name it instead.
type Unlisted struct {
	// Kind is what the platform calls it: "project" or "group".
	Kind   string `json:"Kind"`
	Name   string `json:"Name"`
	Reason string `json:"Reason"`
}

// RecordUnlisted logs and records a project or group whose repositories could not be listed.
func RecordUnlisted(kind, name string, cause error) {
	SharedLogger().Errorf("❌ Could not list the repositories of %s %s, so they are not in the total: %v", kind, name, cause)
	discovery.Lock()
	defer discovery.Unlock()
	discovery.unlisted = append(discovery.unlisted, Unlisted{Kind: kind, Name: name, Reason: reasonFor(cause)})
}

// RecordFailedRepo logs and records a repository that will not be counted because of an
// error. branch is the one the user named, if any.
func RecordFailedRepo(repo RepoRef, branch string, cause error) {
	SharedLogger().Errorf("❌ Skipping repo %s: %v", repo, cause)
	discovery.Lock()
	defer discovery.Unlock()
	discovery.failed = append(discovery.failed, SkippedRepo{
		ProjectKey: repo.Org,
		RepoSlug:   repo.Name,
		Branch:     branch,
		Reason:     reasonFor(cause),
	})
}

// requestPrefix is the address an API client puts before what went wrong, wherever it is.
var requestPrefix = regexp.MustCompile(`(?i)\bget "?https?://[^" ]+"?: `)

// reasonFor puts an error on one line, without the address: the reports have little room, and
// the log keeps it.
func reasonFor(err error) string {
	return requestPrefix.ReplaceAllString(strings.Join(strings.Fields(err.Error()), " "), "")
}

var (
	errRepoNotFound         = errors.New("not found. Check its name, and that the token can read it")
	errNotInListedProjects  = errors.New("not found in the projects that could be listed")
	errNotInCountedProjects = errors.New("not found in the projects that are not excluded")
)

// RequestedRepos are the repositories the user asked for by name. It remembers which ones a
// listing contained, to report the others. The zero value asks for every repository.
type RequestedRepos struct {
	list string
	seen map[string]bool
}

// NewRequestedRepos reads a comma-separated list. An empty one asks for every repository.
func NewRequestedRepos(list string) RequestedRepos {
	requested := RequestedRepos{list: list, seen: map[string]bool{}}
	for _, name := range strings.Split(list, ",") {
		if name = strings.TrimSpace(name); name != "" {
			requested.seen[name] = false
		}
	}
	return requested
}

// All reports whether every repository was asked for.
func (r RequestedRepos) All() bool { return r.list == "" }

// String returns the list as the user typed it.
func (r RequestedRepos) String() string { return r.list }

// Wants reports whether a listed repository was asked for.
func (r RequestedRepos) Wants(name string) bool {
	if r.All() {
		return true
	}
	_, wanted := r.seen[name]
	if wanted {
		r.seen[name] = true
	}
	return wanted
}

// RecordMissing records the repositories no listing contained, unless what went wrong with
// them is already recorded. They may be in a project that could not be listed, or in one of
// the excluded projects, so the reason does not blame the name when there are any.
func (r RequestedRepos) RecordMissing(excludedProjects int) {
	reason := errRepoNotFound
	if anyUnlisted() {
		reason = errNotInListedProjects
	} else if excludedProjects > 0 {
		reason = errNotInCountedProjects
	}
	for _, name := range strings.Split(r.list, ",") {
		name = strings.TrimSpace(name)
		if seen, requested := r.seen[name]; seen || !requested || hasFailed(name) {
			continue
		}
		RecordFailedRepo(RepoRef{Name: name}, "", reason)
	}
}

func anyUnlisted() bool {
	discovery.Lock()
	defer discovery.Unlock()
	return len(discovery.unlisted) > 0
}

func hasFailed(name string) bool {
	discovery.Lock()
	defer discovery.Unlock()
	for _, repo := range discovery.failed {
		if repo.RepoSlug == name {
			return true
		}
	}
	return false
}
