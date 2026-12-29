package pullrequests

import (
	"context"
	"sync"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

// Workers is how many requests are sent at the same time. Low on purpose: counting runs
// beside the clones, and platforms refuse clients that send too many at once.
const Workers = 4

// CountFunc reads the pull requests of every repository into the tally. It returns an error
// when it had to stop before the end.
type CountFunc func(ctx context.Context, tally *Tally) error

// Run is a count in progress.
type Run struct {
	tally    *Tally
	finished chan struct{}
	err      error // set before finished is closed
}

// Start begins counting beside the rest of the scan.
func Start(tally *Tally, count CountFunc) *Run {
	run := &Run{tally: tally, finished: make(chan struct{})}
	go func() {
		defer close(run.finished)
		run.err = count(context.Background(), tally)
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

// Wait returns the counts once the count is over. It has no time limit, and needs none: each
// request has one, no list is followed in circles, and the count ends by itself when the
// platform refuses it or is down. The
// error says why some repositories have no count, and is nil when all were reached.
func (r *Run) Wait() (utils.PullRequestReport, error) {
	<-r.finished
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
