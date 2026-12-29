package pullrequests

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

var (
	window = utils.LastFullMonths(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC))
	inside = time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
)

func TestTally(t *testing.T) {
	tally := NewTally(window, []string{"done", "half", "refused"})
	tally.Add("done", PullRequest{Created: inside}, PullRequest{Created: inside, Bot: "renovate"},
		PullRequest{Created: window.End}, PullRequest{Created: window.Start.Add(-time.Second)})
	tally.Done("done", "elsewhere")
	tally.Add("done", PullRequest{Created: inside}) // too late
	tally.Add("half", PullRequest{Created: inside})
	tally.Add("elsewhere", PullRequest{Created: inside})
	tally.Add("refused", PullRequest{Created: inside})
	tally.Fail("no permission", "refused", "done", "elsewhere")

	report := tally.report("stopped")
	if len(report.Repositories) != 3 {
		t.Errorf("repositories = %v, want only the ones being scanned", report.Repositories)
	}
	if done := report.Repositories["done"]; done.Total() != 1 || done.Months[11] != 1 || done.ByBots() != 1 || done.Unavailable != "" {
		t.Errorf("done = %+v", done)
	}
	for key, reason := range map[string]string{"half": "stopped", "refused": "no permission"} {
		if got := report.Repositories[key]; got.Unavailable != reason || got.Total() != 0 {
			t.Errorf("%s = %+v, want it unavailable because %q and without a partial count", key, got, reason)
		}
	}
}

func TestSettle(t *testing.T) {
	tally := NewTally(window, []string{"read", "private", "limited"})
	if err := tally.Settle(nil, "read"); err != nil {
		t.Error(err)
	}
	if err := tally.Settle(&RequestError{Status: http.StatusForbidden}, "private"); err != nil {
		t.Errorf("one repository without permission stopped the count: %v", err)
	}
	if err := tally.Settle(&RequestError{Status: http.StatusTooManyRequests, RateLimited: true}, "limited"); err == nil {
		t.Error("the API limit did not stop the count")
	}
	report := tally.report("stopped")
	if report.Repositories["read"].Unavailable != "" || !strings.Contains(report.Repositories["private"].Unavailable, "cannot read pull requests") ||
		report.Repositories["limited"].Unavailable != "stopped" {
		t.Errorf("report = %+v", report)
	}
}

func TestRunKeepsWhatWasCountedBeforeItStopped(t *testing.T) {
	run := Start(NewTally(window, []string{"a", "b"}), func(_ context.Context, tally *Tally) error {
		tally.Done("a")
		return errors.New("refused")
	})
	report, err := run.Wait(time.Minute)
	if err == nil || report.Repositories["a"].Unavailable != "" || report.Repositories["b"].Unavailable != "refused" {
		t.Errorf("report = %+v, error = %v", report, err)
	}
	if !run.Finished() {
		t.Error("the run is not finished after waiting for it")
	}
}

func TestRunCompletes(t *testing.T) {
	run := Start(NewTally(window, []string{"a"}), func(_ context.Context, tally *Tally) error {
		tally.Done("a")
		return nil
	})
	if report, err := run.Wait(time.Minute); err != nil || report.Repositories["a"].Unavailable != "" {
		t.Errorf("report = %+v, error = %v", report, err)
	}
}

func TestRunGivesUpAfterTheLimit(t *testing.T) {
	stopped := make(chan struct{})
	run := Start(NewTally(window, []string{"a", "b"}), func(ctx context.Context, tally *Tally) error {
		tally.Done("a")
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	})
	if run.Finished() {
		t.Error("the run is finished while it is still counting")
	}
	report, err := run.Wait(50 * time.Millisecond)
	if err == nil || report.Repositories["b"].Unavailable != OutOfTime {
		t.Errorf("report = %+v, error = %v", report, err)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Error("counting went on after the limit")
	}
}

func TestRunThatFinishedIsNeverOutOfTime(t *testing.T) {
	for range 50 {
		run := Start(NewTally(window, []string{"a"}), func(_ context.Context, tally *Tally) error {
			tally.Done("a")
			return nil
		})
		<-run.finished
		if _, err := run.Wait(0); err != nil {
			t.Fatal(err)
		}
	}
}

func TestForEach(t *testing.T) {
	var mu sync.Mutex
	sum := 0
	err := ForEach(context.Background(), []int{1, 2, 3, 4, 5, 6, 7, 8, 9}, func(_ context.Context, n int) error {
		mu.Lock()
		defer mu.Unlock()
		sum += n
		return nil
	})
	if err != nil || sum != 45 {
		t.Errorf("sum = %d, error = %v", sum, err)
	}
	if err := ForEach(context.Background(), nil, func(context.Context, int) error { return errors.New("called") }); err != nil {
		t.Error(err)
	}
}

func TestForEachStopsAtTheFirstError(t *testing.T) {
	var calls atomic.Int32
	refused := errors.New("refused")
	err := ForEach(context.Background(), make([]int, 1000), func(context.Context, int) error {
		calls.Add(1)
		return refused
	})
	if !errors.Is(err, refused) {
		t.Errorf("error = %v", err)
	}
	if n := calls.Load(); n > Workers {
		t.Errorf("%d calls after a refusal, want at most one for each worker", n)
	}
}

// server answers every request with a status and a body, and counts them.
func server(t *testing.T, header http.Header, replies ...string) (string, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := int(calls.Add(1))
		status, body, _ := strings.Cut(replies[min(n, len(replies))-1], " ")
		for name, values := range header {
			w.Header()[name] = values
		}
		var code int
		fmt.Sscan(status, &code)
		w.WriteHeader(code)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &calls
}

func TestClientTellsRefusalsApart(t *testing.T) {
	tests := []struct {
		name   string
		header http.Header
		reply  string
		stops  bool
		says   string
	}{
		{"rejected token", nil, `401 {"message":"Bad credentials"}`, true, "token was rejected (HTTP 401: Bad credentials)"},
		{"limit", nil, `429 `, true, "API limit was reached (HTTP 429)"},
		{"GitHub's secondary limit", http.Header{"Retry-After": {"60"}}, `403 {}`, true, "API limit"},
		{"GitHub's hourly limit", http.Header{"X-Ratelimit-Remaining": {"0"}}, `403 {}`, true, "API limit"},
		{"limit named in the message", nil, `403 {"message":"You have exceeded a secondary rate limit"}`, true, "API limit"},
		{"missing scope", nil, `403 {"error":{"message":"Your credentials lack one or more required privilege scopes."}}`, true, "cannot read pull requests"},
		{"missing scope on GitLab", nil, `403 {"error":"insufficient_scope"}`, true, "insufficient_scope"},
		{"one private repository", nil, `403 {"errors":[{"message":"You are not permitted"}]}`, false, "You are not permitted"},
		{"missing repository", nil, `404 <html>`, false, "not found"},
		{"other refusal", nil, `400 {}`, false, "refused the request (HTTP 400)"},
		{"long message", nil, `400 {"message":"` + strings.Repeat("é", 5000) + `"}`, false, "(HTTP 400: " + strings.Repeat("é", maxDetail) + "...)"},
		{"sign-in page", nil, `200 <html>`, false, "not readable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			address, calls := server(t, tt.header, tt.reply)
			client := &Client{Authorize: func(*http.Request) { /* the server does not check */ }}
			err := client.Get(context.Background(), address, &struct{}{})
			if err == nil || !strings.Contains(err.Error(), tt.says) {
				t.Fatalf("error = %v, want one saying %q", err, tt.says)
			}
			if StopsCounting(err) != tt.stops {
				t.Errorf("StopsCounting = %v, want %v", !tt.stops, tt.stops)
			}
			if tt.reply[0] == '4' && calls.Load() != 1 {
				t.Errorf("a refused request was sent %d times", calls.Load())
			}
		})
	}
}

func TestClientTriesAFailingServerOnceMore(t *testing.T) {
	client := &Client{Authorize: func(req *http.Request) { req.Header.Set("Authorization", "Bearer t") }}
	var reply struct{ N int }

	address, calls := server(t, nil, "502 ", `200 {"N":7}`)
	if err := client.Query(context.Background(), address, "{n}", nil, &reply); err != nil || reply.N != 7 || calls.Load() != 2 {
		t.Errorf("reply = %+v after %d calls, error = %v", reply, calls.Load(), err)
	}
	address, calls = server(t, nil, "502 ")
	if err := client.Get(context.Background(), address, &reply); err == nil || StopsCounting(err) || calls.Load() != 2 {
		t.Errorf("error = %v after %d calls", err, calls.Load())
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := client.Get(cancelled, address, &reply); !StopsCounting(err) {
		t.Errorf("a cancelled request does not stop the count: %v", err)
	}
	if err := client.Get(context.Background(), "http://127.0.0.1:0/", &reply); err == nil {
		t.Error("no error for a server that is not there")
	}
	if err := client.Get(context.Background(), ":", &reply); err == nil {
		t.Error("no error for a broken address")
	}
}
