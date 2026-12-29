package pullrequests

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

// Workers is how many requests are sent at the same time. Low on purpose: counting runs
// beside the clones, and platforms refuse clients that send too many at once.
const Workers = 4

// OutOfTime is why the repositories not reached in time have no count.
const OutOfTime = "counting pull requests took too long"

// CountFunc reads the pull requests of every repository into the tally. It returns an error
// when it had to stop before the end.
type CountFunc func(ctx context.Context, tally *Tally) error

// Run is a count in progress.
type Run struct {
	tally    *Tally
	cancel   context.CancelFunc
	finished chan struct{}
	err      error // set before finished is closed
}

// Start begins counting beside the rest of the scan.
func Start(tally *Tally, count CountFunc) *Run {
	ctx, cancel := context.WithCancel(context.Background())
	run := &Run{tally: tally, cancel: cancel, finished: make(chan struct{})}
	go func() {
		defer close(run.finished)
		run.err = count(ctx, tally)
	}()
	return run
}

// Finished reports whether the count is over.
func (r *Run) Finished() bool {
	select {
	case <-r.finished:
		return true
	default:
		return false
	}
}

// Wait returns the counts, giving the count at most limit to finish. The error says why
// some repositories have none, and is nil when the count reached every one of them.
func (r *Run) Wait(limit time.Duration) (utils.PullRequestReport, error) {
	defer r.cancel()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-r.finished:
	case <-timer.C:
		// Both may be ready, and select then picks either.
		if !r.Finished() {
			return r.tally.report(OutOfTime), errors.New(OutOfTime)
		}
	}
	if r.err != nil {
		return r.tally.report(r.err.Error()), r.err
	}
	return r.tally.report("not counted"), nil
}

// ForEach runs work on every item, a few at a time. The first error stops the rest and is
// returned.
func ForEach[T any](ctx context.Context, items []T, work func(ctx context.Context, item T) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	queue := make(chan T)
	var workers sync.WaitGroup
	for range min(Workers, len(items)) {
		workers.Go(func() {
			for item := range queue {
				if ctx.Err() != nil {
					continue
				}
				if err := work(ctx, item); err != nil {
					cancel(err)
				}
			}
		})
	}
	for _, item := range items {
		queue <- item
	}
	close(queue)
	workers.Wait()
	return context.Cause(ctx)
}
