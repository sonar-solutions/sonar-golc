// Package pullrequests counts the pull requests of the repositories being scanned, while
// the scan clones them. The platforms' own packages read the pull requests; this one keeps
// the counts, and stops the counting when a platform refuses it or cannot be reached.
package pullrequests

import (
	"sync"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

// PullRequest is what counting needs to know about one.
type PullRequest struct {
	Created time.Time
	// Bot names the bot that opened it. Empty when a person did.
	Bot string
}

// Tally collects the pull requests of each repository, from several goroutines.
//
// A repository only counts once Done is called for it. Until then it is unavailable, so
// one that was still being read when the counting stopped never shows part of its count.
type Tally struct {
	window utils.PullRequestWindow

	mu       sync.Mutex
	counts   map[string]utils.PullRequestCount
	finished map[string]bool
}

// NewTally returns a tally for the repositories with these keys.
func NewTally(window utils.PullRequestWindow, keys []string) *Tally {
	counts := make(map[string]utils.PullRequestCount, len(keys))
	for _, key := range keys {
		counts[key] = utils.PullRequestCount{}
	}
	return &Tally{window: window, counts: counts, finished: make(map[string]bool, len(keys))}
}

// Window is the period being counted.
func (t *Tally) Window() utils.PullRequestWindow { return t.window }

// Add counts pull requests of a repository. The ones outside the window, and the
// repositories the scan is not counting, are ignored, so a caller can pass on whatever the
// platform returned.
func (t *Tally) Add(key string, pullRequests ...PullRequest) {
	t.mu.Lock()
	defer t.mu.Unlock()
	count, wanted := t.counts[key]
	if !wanted || t.finished[key] {
		return
	}
	for _, pr := range pullRequests {
		month, inside := t.window.Month(pr.Created)
		if !inside {
			continue
		}
		if pr.Bot == "" {
			count.Months[month]++
			continue
		}
		if count.Bots == nil {
			count.Bots = map[string]int{}
		}
		count.Bots[pr.Bot]++
	}
	t.counts[key] = count
}

// Done records that every pull request of these repositories has been added.
func (t *Tally) Done(keys ...string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, key := range keys {
		t.finished[key] = true
	}
}

// Fail records why the pull requests of these repositories could not be read.
func (t *Tally) Fail(reason string, keys ...string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, key := range keys {
		if _, wanted := t.counts[key]; wanted && !t.finished[key] {
			t.counts[key] = unavailable(reason)
			t.finished[key] = true
		}
	}
}

// maxReason is how many characters of a reason are kept: it can hold a platform's message,
// and has to fit in the reports.
const maxReason = 200

func unavailable(reason string) utils.PullRequestCount {
	if runes := []rune(reason); len(runes) > maxReason {
		reason = string(runes[:maxReason]) + "..."
	}
	return utils.PullRequestCount{Unavailable: reason}
}

// Settle records how reading the pull requests of these repositories ended. It returns the
// error when it stops the whole count.
func (t *Tally) Settle(err error, keys ...string) error {
	switch {
	case err == nil:
		t.Done(keys...)
	case StopsCounting(err):
		return err
	default:
		t.Fail(err.Error(), keys...)
	}
	return nil
}

// report returns the counts. The repositories that were never finished are unavailable for
// the given reason.
func (t *Tally) report(unfinished string) utils.PullRequestReport {
	t.mu.Lock()
	defer t.mu.Unlock()
	report := utils.NewPullRequestReport(t.window)
	for key, count := range t.counts {
		if !t.finished[key] {
			count = unavailable(unfinished)
		}
		report.Repositories[key] = count
	}
	return report
}
