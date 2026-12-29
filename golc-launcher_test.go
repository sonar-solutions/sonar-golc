//go:build launcher && engine

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
	"github.com/briandowns/spinner"
)

// follow gives the progress after each of these log lines.
func follow(st *scanProgress, lines ...string) {
	for _, line := range lines {
		parseProgress("[2026-12-07 10:00:00] INFO "+line, st)
	}
}

func activeSteps(st *scanProgress) string {
	var steps []string
	for _, repo := range st.active {
		steps = append(steps, repo.name+"="+repo.step)
	}
	return strings.Join(steps, " ")
}

func TestProgressFollowsEachRepository(t *testing.T) {
	st := &scanProgress{phase: PhaseIdentify}
	follow(st, "🔎 Analysis of Repos (3) ...")
	if st.phase != PhaseAnalyzing || st.total != 3 || st.current != 0 {
		t.Fatalf("after the start: phase %s, %d of %d; want analyzing, 0 of 3", st.phase, st.current, st.total)
	}

	follow(st, "\t⏳ Cloning <org/big>", "\t⏳ Cloning <org/small>", "\t⏳ Cloning <org/broken>", "\t⏳ Counting <org/small>")
	if got, want := activeSteps(st), "org/big=Cloning org/small=Counting org/broken=Cloning"; got != want {
		t.Errorf("in progress = %q, want %q", got, want)
	}

	follow(st, "\t⏳ Skipped <org/broken>", "\t\t\t\t✅ 1 The repository <org/small> has been analyzed")
	if got, want := activeSteps(st), "org/big=Cloning"; got != want {
		t.Errorf("in progress = %q, want %q", got, want)
	}
	if st.current != 2 || st.skipped != 1 {
		t.Errorf("done %d, skipped %d; want 2 and 1", st.current, st.skipped)
	}
	if want := []string{"org/small"}; !slices.Equal(st.recent, want) {
		t.Errorf("last counted = %v, want %v", st.recent, want)
	}
}

func TestProgressNamesOnlyTheLastRepositoriesCounted(t *testing.T) {
	st := &scanProgress{phase: PhaseAnalyzing, total: 5}
	for _, name := range []string{"a", "b", "c", "d"} {
		follow(st, "✅ 1 The repository <"+name+"> has been analyzed")
	}
	if want := []string{"d", "c", "b"}; !slices.Equal(st.recent, want) {
		t.Errorf("last counted = %v, want %v, newest first", st.recent, want)
	}
}

// The page depends on the lines the scanner really writes, so this follows its own log.
func TestProgressUnderstandsTheScannersLog(t *testing.T) {
	performed := func(path string) func(string) {
		return func(dest string) {
			var count atomic.Int64
			params := RepoParams{ProjectKey: "org", RepoSlug: "repo", MainBranch: "master", PathToScan: path, WorkDir: t.TempDir()}
			performRepoAnalysis(params, dest, spinner.New(spinner.CharSets[35], time.Second), make(chan int, 1), &count, analysisOptions{ResultAll: true, ResultByFile: true})
		}
	}
	tests := []struct {
		name    string
		scan    func(dest string)
		steps   []string
		skipped int
	}{
		{"repository", performed(makeLocalRepo(t)), []string{"org/repo=Cloning", "org/repo=Counting", "org/repo=Reporting", ""}, 0},
		{"repository that cannot be cloned", performed(filepath.Join(t.TempDir(), "missing")), []string{"org/repo=Cloning", ""}, 1},
		{"folder", func(dest string) {
			AnalyseReposListFile([]utils.FileModeDir{{Path: writeSourceDir(t), Name: "src"}}, analysisOptions{ResultAll: true, ResultByFile: true}, dest)
		}, []string{"", "src=Counting", "src=Reporting", ""}, 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dest := t.TempDir()
			createDirectories(dest, directoriesToCreate)
			out := captureLog(t)
			test.scan(dest)

			st := &scanProgress{phase: PhaseAnalyzing}
			var steps []string
			for line := range strings.Lines(out.String()) {
				parseProgress(line, st)
				if now := activeSteps(st); len(steps) == 0 && (now != "" || test.steps[0] == "") || len(steps) > 0 && steps[len(steps)-1] != now {
					steps = append(steps, now)
				}
			}
			if !slices.Equal(steps, test.steps) {
				t.Errorf("steps = %q, want %q; log:\n%s", steps, test.steps, out.String())
			}
			if st.current != 1 || st.skipped != test.skipped {
				t.Errorf("done %d, skipped %d; want 1 and %d", st.current, st.skipped, test.skipped)
			}
		})
	}
}

func TestProgressSaysWhenOnlyPullRequestsAreLeft(t *testing.T) {
	st := &scanProgress{phase: PhaseAnalyzing, current: 3, total: 3}
	parseProgress("[2026-12-29 10:00:00] INFO ⏳ "+waitingForPullRequests+", at most 5 more minutes ...", st)
	if st.label != waitingForPullRequests || st.phase != PhaseAnalyzing || st.current != 3 {
		t.Errorf("progress = %+v", st)
	}
	// The page looks for the same words.
	if page := get(t, handleIndex).Body.String(); !strings.Contains(page, "'"+waitingForPullRequests+"'") {
		t.Errorf("the page does not recognize %q", waitingForPullRequests)
	}
}

func TestEveryPlatformCountsPullRequestsByDefault(t *testing.T) {
	for name, defaults := range platformDefaults {
		if on := defaults["CountPullRequests"] == true; on != (name != "File") {
			t.Errorf("%s: CountPullRequests = %v", name, defaults["CountPullRequests"])
		}
	}
}

func TestFailureReason(t *testing.T) {
	tests := []struct{ line, want string }{
		{"[2026-12-07 10:00:00] ERROR ❌ The token was rejected", "The token was rejected"},
		{"[2026-12-07 10:00:00] FATAL No repositories", "No repositories"},
		{"\x1b[31m[2026-12-07 10:00:00] ERROR ❌ Not found\x1b[0m", "Not found"},
		{"[2026-12-07 10:00:00] INFO Time elapsed", ""},
		{"goroutine 1 [running]:", ""},
		{"", ""},
	}
	for _, test := range tests {
		if got := failureReason(test.line); got != test.want {
			t.Errorf("failureReason(%q) = %q, want %q", test.line, got, test.want)
		}
	}
}

func get(t *testing.T, handler http.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	handler(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	return w
}

func TestLauncherPageRenders(t *testing.T) {
	page := get(t, handleIndex).Body.String()
	// The end of the page is only there when the whole template rendered.
	for _, want := range []string{`id="screen-setup"`, `id="screen-run"`, "</html>"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page has no %s", want)
		}
	}
	for name := range platformDefaults {
		if !strings.Contains(page, name+":") && !strings.Contains(page, name+": ") {
			t.Errorf("the page does not offer %s", name)
		}
	}
}

func TestStatusListsWhatIsInProgress(t *testing.T) {
	t.Cleanup(appState.reset)
	appState.reset()
	started := time.Now().Add(-time.Minute)
	appState.running, appState.startedAt = true, started
	appState.phase, appState.total = PhaseAnalyzing, 20
	for range maxActiveRepos + 2 {
		appState.active = append(appState.active, repoProgress{name: "org/repo", step: stepCloning, started: started})
	}

	var status statusResponse
	if err := json.Unmarshal(get(t, handleStatus).Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if len(status.Active) != maxActiveRepos || status.ActiveTotal != maxActiveRepos+2 {
		t.Errorf("lists %d of %d in progress, want %d of %d", len(status.Active), status.ActiveTotal, maxActiveRepos, maxActiveRepos+2)
	}
	if status.ElapsedMs < 60000 || status.Active[0].ElapsedMs < 60000 {
		t.Errorf("elapsed %d ms, repository %d ms; want at least a minute", status.ElapsedMs, status.Active[0].ElapsedMs)
	}
}

func TestSummaryReadsTheResults(t *testing.T) {
	t.Chdir(t.TempDir())
	read := func() (summary summaryResponse) {
		if err := json.Unmarshal(get(t, handleSummary).Body.Bytes(), &summary); err != nil {
			t.Fatal(err)
		}
		return summary
	}
	if got := read(); got.LinesOfCode != "" || len(got.Skipped) != 0 {
		t.Errorf("without results the summary is %+v, want it empty", got)
	}

	for path, content := range map[string]string{
		"Results/GlobalReport.json":       `{"TotalLinesOfCode":"1.22K","NumberRepos":2}`,
		utils.SkippedReposPath("Results"): `{"SkippedRepositories":[{"RepoSlug":"big","Reason":"clone timed out"}]}`,
		utils.ScanSummaryPath("Results"):  `{"Unlisted":[{"Kind":"group","Name":"mistyped","Reason":"404"}]}`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := read()
	if got.LinesOfCode != "1.22K" || got.Repositories != 2 || len(got.Skipped) != 1 || got.Skipped[0].RepoSlug != "big" {
		t.Errorf("summary = %+v, want 1.22K lines, 2 repositories and big skipped", got)
	}
	if want := []utils.Unlisted{{Kind: "group", Name: "mistyped", Reason: "404"}}; !slices.Equal(got.Unlisted, want) {
		t.Errorf("unlisted = %+v, want %+v", got.Unlisted, want)
	}
}

func TestStoppingAgainKeepsTheScanStopped(t *testing.T) {
	t.Cleanup(appState.reset)
	appState.reset()
	appState.stopped = true

	w := httptest.NewRecorder()
	handleStop(w, httptest.NewRequest(http.MethodPost, "/api/stop", nil))
	if w.Code != http.StatusConflict {
		t.Errorf("status %d, want %d: nothing is running", w.Code, http.StatusConflict)
	}
	if !appState.stopped {
		t.Error("a second stop request made the stopped scan look failed")
	}
}
