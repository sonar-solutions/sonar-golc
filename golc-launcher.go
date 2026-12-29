//go:build launcher
// +build launcher

package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SonarSource-Demos/sonar-golc/assets"
	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

//go:embed all:dist
var distFS embed.FS

// The launcher page shares its styles with the results pages, through shared.html.
//
//go:embed templates/launcher.html templates/shared.html
var launcherTemplates embed.FS

var launcherPage = template.Must(template.ParseFS(launcherTemplates, "templates/*.html"))

var launcherPort = getEnvPortWithLegacy("GOLC_PORT", "GOLC_WEBUI_PORT", 8091)
var resultsAllPort = getEnvPort("GOLC_RESULTS_PORT", 8090)

func getEnvPort(envKey string, defaultVal int) int {
	if s := os.Getenv(envKey); s != "" {
		if p, err := strconv.Atoi(s); err == nil && p > 0 && p < 65536 {
			return p
		}
	}
	return defaultVal
}

// getEnvPortWithLegacy reads the port from envKey, falling back to legacyKey so
// configurations written before the variable was renamed keep working.
func getEnvPortWithLegacy(envKey, legacyKey string, defaultVal int) int {
	if p := getEnvPort(envKey, 0); p != 0 {
		return p
	}
	return getEnvPort(legacyKey, defaultVal)
}

// ─── State ───────────────────────────────────────────────────────────────────

type Phase string

const (
	PhaseIdle      Phase = "idle"
	PhaseIdentify  Phase = "identifying"
	PhaseAnalyzing Phase = "analyzing"
	PhaseReporting Phase = "reporting"
	PhaseComplete  Phase = "complete"
	PhaseError     Phase = "error"
)

const (
	contentTypeHeader   = "Content-Type"
	contentTypeJSON     = "application/json"
	errPostOnly         = "POST only"
	labelIdentifyingFmt = "Identifying repositories (%d/%d)"
)

type ProgressEvent struct {
	Type    string `json:"type"`            // "progress" | "log" | "complete" | "error"
	Message string `json:"message"`         // displayed in log terminal (original log line when available)
	Label   string `json:"label,omitempty"` // progress-bar label; falls back to Message when empty
	Phase   Phase  `json:"phase"`
	Current int    `json:"current"`
	Total   int    `json:"total"`
	Pct     int    `json:"pct"`
}

// repoProgress is a repository or folder being analyzed, and the step it has reached.
type repoProgress struct {
	name    string
	step    string
	started time.Time
}

// scanProgress is what the log lines say about the scan so far.
type scanProgress struct {
	phase    Phase
	label    string
	current  int // done, whether counted or skipped
	total    int
	skipped  int
	pctFloor int            // progress bar never moves backward
	active   []repoProgress // in the order they started
	recent   []string       // last ones counted, newest first
}

type AppState struct {
	mu sync.RWMutex
	scanProgress
	running     bool
	stopped     bool // by the user, so it did not fail
	platform    string
	startedAt   time.Time
	finishedAt  time.Time
	errMsg      string
	eventBuf    []ProgressEvent
	clients     []chan ProgressEvent
	golcCmd     *exec.Cmd
	resultsProc *os.Process
	resultsPort int // port the current ResultsAll instance is bound to
}

var appState = &AppState{scanProgress: scanProgress{phase: PhaseIdle}}

func (s *AppState) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scanProgress = scanProgress{phase: PhaseIdle}
	s.running = false
	s.stopped = false
	s.platform = ""
	s.startedAt, s.finishedAt = time.Time{}, time.Time{}
	s.errMsg = ""
	s.eventBuf = nil
}

func (s *AppState) addClient(ch chan ProgressEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clients = append(s.clients, ch)
}

func (s *AppState) removeClient(ch chan ProgressEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, c := range s.clients {
		if c == ch {
			s.clients = append(s.clients[:i], s.clients[i+1:]...)
			return
		}
	}
}

func (s *AppState) broadcast(ev ProgressEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.eventBuf = append(s.eventBuf, ev)
	// cap buffer at 500 entries
	if len(s.eventBuf) > 500 {
		s.eventBuf = s.eventBuf[len(s.eventBuf)-500:]
	}
	for _, ch := range s.clients {
		select {
		case ch <- ev:
		default:
		}
	}
}

// ─── Config helpers ───────────────────────────────────────────────────────────

// platformDefaults provides the non-user-facing defaults for each platform.
var platformDefaults = map[string]map[string]interface{}{
	"Github": {
		"DevOps": "github", "Url": "https://api.github.com/", "Apiver": "2022-11-28",
		"Baseapi": "github.com", "Protocol": "https", "FileExclusion": "",
		"Multithreading": true, "Workers": float64(10), "NumberWorkerRepos": float64(10),
		"ResultAll": true, "Org": true, "Factor": float64(33),
		"DefaultBranch": true, "SkipMissingBranch": false, "Stats": false, "ResultByFile": true,
		"FolderKeywords": []interface{}{}, "FileNamePatterns": []interface{}{},
		"WorkDir": "", "Repos": "", "Project": "", "Branch": "", "CloneTimeout": float64(15),
		"CountPullRequests": true,
	},
	"GithubEnterprise": {
		"DevOps": "github", "Apiver": "2022-11-28", "FileExclusion": "",
		"Multithreading": true, "Workers": float64(10), "NumberWorkerRepos": float64(10),
		"ResultAll": true, "Org": true, "Factor": float64(33),
		"DefaultBranch": true, "SkipMissingBranch": false, "Stats": false, "ResultByFile": true,
		"FolderKeywords": []interface{}{}, "FileNamePatterns": []interface{}{},
		"WorkDir": "", "Repos": "", "Project": "", "Branch": "", "CloneTimeout": float64(15),
		"CountPullRequests": true,
	},
	"Gitlab": {
		"DevOps": "gitlab", "Url": "https://gitlab.com/", "Apiver": "v4",
		"Baseapi": "api/", "Protocol": "https", "FileExclusion": "",
		"Multithreading": true, "Workers": float64(10), "NumberWorkerRepos": float64(10),
		"ResultAll": true, "Org": true, "Factor": float64(33),
		"DefaultBranch": true, "SkipMissingBranch": false, "Stats": false, "ResultByFile": true,
		"FolderKeywords": []interface{}{}, "FileNamePatterns": []interface{}{},
		"WorkDir": "", "Repos": "", "Project": "", "Branch": "", "CloneTimeout": float64(15),
		"CountPullRequests": true,
	},
	"BitBucket": {
		"DevOps": "bitbucket", "Url": "https://api.bitbucket.org/", "Apiver": "2.0",
		"Baseapi": "bitbucket.org", "Protocol": "https", "FileExclusion": "",
		"Multithreading": true, "Workers": float64(10), "NumberWorkerRepos": float64(10),
		"ResultAll": true, "Org": true, "Factor": float64(33),
		"DefaultBranch": true, "SkipMissingBranch": false, "Stats": false, "ResultByFile": true,
		"FolderKeywords": []interface{}{}, "FileNamePatterns": []interface{}{},
		"WorkDir": "", "Repos": "", "Project": "", "Branch": "", "CloneTimeout": float64(15),
		"CountPullRequests": true,
	},
	"BitBucketSRV": {
		"DevOps": "bitbucket_dc", "Apiver": "1.0", "Baseapi": "rest/api/",
		"FileExclusion":  "",
		"Multithreading": true, "Workers": float64(10), "NumberWorkerRepos": float64(10),
		"ResultAll": true, "Org": true, "Factor": float64(33),
		"DefaultBranch": true, "SkipMissingBranch": false, "Stats": false, "ResultByFile": true,
		"FolderKeywords": []interface{}{}, "FileNamePatterns": []interface{}{},
		"WorkDir": "", "Repos": "", "Project": "", "Branch": "", "CloneTimeout": float64(15),
		"CountPullRequests": true,
	},
	"Azure": {
		"DevOps": "azure", "Url": "https://dev.azure.com/", "Apiver": "7.1",
		"Baseapi": "_apis/git/", "Protocol": "https", "FileExclusion": "",
		"Multithreading": true, "Workers": float64(10), "NumberWorkerRepos": float64(10),
		"ResultAll": true, "Org": true, "Factor": float64(33),
		"DefaultBranch": true, "SkipMissingBranch": false, "Stats": false, "ResultByFile": true,
		"FolderKeywords": []interface{}{}, "FileNamePatterns": []interface{}{},
		"WorkDir": "", "Repos": "", "Project": "", "Branch": "", "CloneTimeout": float64(15),
		"CountPullRequests": true,
	},
	"File": {
		"DevOps": "file", "FileExclusion": "", "FileLoad": ".cloc_file_load",
		"ResultAll": true, "ResultByFile": true, "ScanSubDirs": true,
		"FolderKeywords": []interface{}{}, "FileNamePatterns": []interface{}{},
	},
}

// Azure DevOps Server reuses the hosted service's connector and every one of its
// settings; the only difference is that the user supplies the server address, so there is
// no default Url. Deriving it keeps the two from drifting apart - a copy would have to be
// updated twice every time an Azure default changes.
func init() {
	server := make(map[string]interface{}, len(platformDefaults["Azure"]))
	for k, v := range platformDefaults["Azure"] {
		server[k] = v
	}
	delete(server, "Url")
	platformDefaults["AzureServer"] = server
}

// sanitizePlatformKey maps a user-supplied platform name to a compile-time
// string literal, ensuring no tainted value ever reaches exec.Command.
func sanitizePlatformKey(key string) (string, bool) {
	switch key {
	case "Github":
		return "Github", true
	case "GithubEnterprise":
		return "GithubEnterprise", true
	case "Gitlab":
		return "Gitlab", true
	case "BitBucket":
		return "BitBucket", true
	case "BitBucketSRV":
		return "BitBucketSRV", true
	case "Azure":
		return "Azure", true
	case "AzureServer":
		return "AzureServer", true
	case "File":
		return "File", true
	default:
		return "", false
	}
}

func loadFullConfig() (map[string]interface{}, error) {
	data, err := os.ReadFile("config.json")
	if err != nil {
		return nil, err
	}
	var cfg map[string]interface{}
	return cfg, json.Unmarshal(data, &cfg)
}

func getPlatformConfig(platformKey string) (map[string]interface{}, error) {
	full, err := loadFullConfig()
	if err != nil {
		return nil, err
	}
	platforms, _ := full["platforms"].(map[string]interface{})
	if platforms == nil {
		return map[string]interface{}{}, nil
	}
	pc, _ := platforms[platformKey].(map[string]interface{})
	if pc == nil {
		return map[string]interface{}{}, nil
	}
	return pc, nil
}

func savePlatformConfig(platformKey string, platformCfg map[string]interface{}) error {
	full, err := loadFullConfig()
	if err != nil {
		// If config.json doesn't exist yet, build a minimal one
		full = map[string]interface{}{
			"platforms": map[string]interface{}{},
			// version1 rather than a literal: a hardcoded version here would silently
			// drift from the one the scanner enforces, and the UI would then write
			// config files its own scanner rejects.
			"Release": map[string]interface{}{"Version": version1},
		}
	}
	platforms, ok := full["platforms"].(map[string]interface{})
	if !ok {
		platforms = map[string]interface{}{}
		full["platforms"] = platforms
	}

	// Merge defaults then user values
	merged := map[string]interface{}{}
	for k, v := range platformDefaults[platformKey] {
		merged[k] = v
	}
	for k, v := range platformCfg {
		merged[k] = v
	}
	platforms[platformKey] = merged

	data, err := json.MarshalIndent(full, "", "    ")
	if err != nil {
		return err
	}
	return os.WriteFile("config.json", data, 0644)
}

// ─── Progress parsing ─────────────────────────────────────────────────────────

var (
	// Matches total repo/project/branch count for all platforms:
	//   GitHub/BB/Azure: "Total Repositories that will be analyzed: N"
	//   GitLab:          "TotalProject(s) that will be analyzed: N"
	// Note: per-project "number of Repo(s) found is: N" lines are intentionally
	// excluded here — they are handled by rePerProjectRepoCount below.
	reTotal = regexp.MustCompile(`(?i)(?:number of (?:repositor|director)|TotalProject[^:]*|Total\s+(?:Repositor|Project)[^:]*)\D*(\d+)`)

	// GitLab only: "✅ Group <name>: N project(s) to analyze" — logged after
	// filterValidProjects so the count reflects only repos that will actually be
	// analyzed (empty/archived excluded). This gives an accurate progress total.
	reGitLabGroup = regexp.MustCompile(`(?i)Group\s*<([^>]+)>:\s*(\d+)\s+project.*?to analyze`)

	// Azure/Bitbucket: "number of Project(s) found/to analyze" fires once before
	// per-project loops begin. Reset the running repo total so it can be rebuilt
	// by accumulating per-project rePerProjectRepoCount matches.
	reProjectFound = regexp.MustCompile(`(?i)number of [Pp]roject\(s\)`)

	// Azure/Bitbucket: "number of Repo(s) found is: N" fires once per project.
	// Accumulate into total so the progress bar denominator grows as each
	// project's repos are discovered (same pattern as reGitLabGroup for GitLab).
	rePerProjectRepoCount = regexp.MustCompile(`(?i)number of Repo\(s\) found is:\s*(\d+)`)

	reAnalyzed = regexp.MustCompile(`(?i)(?:The repository|directory) <([^>]+)> has been analyzed`)

	// The number of repositories or folders about to be analyzed, from the line that
	// starts the analysis: "Analysis of Repos (124) ..."
	reAnalysisStart = regexp.MustCompile(`Analysis of (?:Repos|Directories)(?: \((\d+)\))?`)

	// The step a repository or folder has reached, written by logRepoStep in golc.go.
	reRepoStep = regexp.MustCompile(`(` + stepCloning + `|` + stepCounting + `|` + stepReporting + `|` + stepSkipped + `) <([^>]+)>`)

	// Matches per-repo discovery lines across all platforms, capturing multi-word names.
	//   GitHub:     "N Repo: name - Branch: main"
	//   BB DC:      "Repo: <name> - Branch: <main>"
	//   Azure/BB:   "Repo N: name - Branch: main"
	//   GitLab:     "N Project: Swag Shop - Branch: main"
	reRepoDiscover = regexp.MustCompile(`(?i)(?:Repo(?:\s+\d+)?:|(?:\d+\s+)?Project:)\s+<?([^>]+?)>?\s+[-–]`)
)

func normalizeLogMessage(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// parseIntMatch returns the integer in the given capture group if the regex matches and the value is positive.
func parseIntMatch(re *regexp.Regexp, s string, group int) (int, bool) {
	m := re.FindStringSubmatch(s)
	if len(m) <= group {
		return 0, false
	}
	n, err := strconv.Atoi(m[group])
	return n, err == nil && n > 0
}

// extractGroupMatch returns the text of a capture group, or empty string if unmatched.
func extractGroupMatch(re *regexp.Regexp, s string, group int) string {
	m := re.FindStringSubmatch(s)
	if len(m) > group {
		return m[group]
	}
	return ""
}

func applyPerProjectRepoCount(clean string, st *scanProgress, ev *ProgressEvent) {
	if n, ok := parseIntMatch(rePerProjectRepoCount, clean, 1); ok {
		st.total += n
	}
	ev.Type = "progress"
	ev.Message = normalizeLogMessage(clean)
	ev.Label = fmt.Sprintf(labelIdentifyingFmt, st.current, st.total)
}

func applyGitLabGroupCount(clean string, st *scanProgress, ev *ProgressEvent) {
	if n, ok := parseIntMatch(reGitLabGroup, clean, 2); ok {
		st.total += n
	}
	ev.Type = "progress"
	ev.Message = normalizeLogMessage(clean)
	ev.Label = fmt.Sprintf(labelIdentifyingFmt, st.current, st.total)
}

func applyRepoDiscovery(clean string, st *scanProgress, ev *ProgressEvent) {
	st.current++
	repo := extractGroupMatch(reRepoDiscover, clean, 1)
	ev.Type = "progress"
	ev.Message = normalizeLogMessage(clean)
	if repo != "" {
		ev.Label = fmt.Sprintf("Identifying branches (%d/%d): %s", st.current, st.total, repo)
	} else {
		ev.Label = fmt.Sprintf(labelIdentifyingFmt, st.current, st.total)
	}
}

func applyRepoAnalyzed(clean string, st *scanProgress, ev *ProgressEvent) {
	st.current++
	repo := extractGroupMatch(reAnalyzed, clean, 1)
	ev.Type = "progress"
	ev.Message = normalizeLogMessage(clean)
	st.finish(repo)
	if repo != "" {
		st.recent = append([]string{repo}, st.recent[:min(len(st.recent), maxRecentRepos-1)]...)
		ev.Label = fmt.Sprintf("Counting lines of code: %s (%d/%d)", repo, st.current, st.total)
	} else {
		ev.Label = fmt.Sprintf("Counting lines of code (%d/%d)", st.current, st.total)
	}
}

// maxRecentRepos is how many of the last repositories counted the page names.
const maxRecentRepos = 3

// finish takes a repository off the in-progress list.
func (st *scanProgress) finish(name string) {
	st.active = slices.DeleteFunc(slices.Clone(st.active), func(r repoProgress) bool { return r.name == name })
}

// applyRepoStep records the step a repository has reached. The lists are replaced rather
// than changed in place, because the status handler may be reading them.
func applyRepoStep(clean string, st *scanProgress, ev *ProgressEvent) {
	step, name := extractGroupMatch(reRepoStep, clean, 1), extractGroupMatch(reRepoStep, clean, 2)
	ev.Type = "progress"
	ev.Message = normalizeLogMessage(clean)
	if step == stepSkipped {
		st.finish(name)
		st.current++
		st.skipped++
		return
	}
	active := slices.Clone(st.active)
	if i := slices.IndexFunc(active, func(r repoProgress) bool { return r.name == name }); i >= 0 {
		active[i].step = step
	} else {
		active = append(active, repoProgress{name: name, step: step, started: time.Now()})
	}
	st.active = active
}

// applyIdentifyPhaseUpdate handles all sub-cases within the PhaseIdentify stage.
func applyIdentifyPhaseUpdate(clean string, st *scanProgress, ev *ProgressEvent) {
	switch {
	case reProjectFound.MatchString(clean):
		// Azure/Bitbucket: project count line resets running repo total.
		st.total = 0
		ev.Type = "progress"
		ev.Message = normalizeLogMessage(clean)
		ev.Label = "Identifying repositories..."
	case reTotal.MatchString(clean):
		// All platforms: definitive total once discovery is complete.
		if n, ok := parseIntMatch(reTotal, clean, 1); ok {
			st.total = n
		}
		ev.Type = "progress"
		ev.Message = normalizeLogMessage(clean)
		ev.Label = fmt.Sprintf(labelIdentifyingFmt, st.current, st.total)
	case rePerProjectRepoCount.MatchString(clean):
		applyPerProjectRepoCount(clean, st, ev)
	case reGitLabGroup.MatchString(clean):
		applyGitLabGroupCount(clean, st, ev)
	case reRepoDiscover.MatchString(clean):
		applyRepoDiscovery(clean, st, ev)
	case strings.Contains(clean, "largest Repository"):
		ev.Type = "progress"
		ev.Message = normalizeLogMessage(clean)
		ev.Label = "Repositories identified"
	}
}

// applyProgressCase dispatches the log line to the appropriate phase handler.
// IMPORTANT: phase-transition cases must come BEFORE the catch-all
// "case st.phase == PhaseIdentify" so that lines arriving while in
// PhaseIdentify (e.g. "Analysis of Repos") can still trigger a transition.
func applyProgressCase(clean string, st *scanProgress, ev *ProgressEvent) {
	switch {
	// ── Phase entry / transition — checked first regardless of current phase ──
	case strings.Contains(clean, "Analysis of devops platform objects"):
		st.phase = PhaseIdentify
		ev.Type = "progress"
		ev.Message = normalizeLogMessage(clean)
		ev.Label = "Identifying repositories..."
	case reAnalysisStart.MatchString(clean):
		st.phase = PhaseAnalyzing
		st.current = 0
		if n, ok := parseIntMatch(reAnalysisStart, clean, 1); ok {
			st.total = n
		}
		ev.Type = "progress"
		ev.Message = normalizeLogMessage(clean)
		ev.Label = "Counting lines of code..."
	case strings.Contains(clean, waitingForPullRequests):
		ev.Type = "progress"
		ev.Message = normalizeLogMessage(clean)
		ev.Label = waitingForPullRequests
	case strings.Contains(clean, "Analyse Report"):
		st.phase = PhaseReporting
		ev.Type = "progress"
		ev.Message = normalizeLogMessage(clean)
		ev.Label = "Generating global report..."
	case strings.Contains(clean, "Time elapsed"):
		st.phase = PhaseComplete
		ev.Type = "complete"
		ev.Message = normalizeLogMessage(clean)
	// ── Within-phase updates — must come after all transition cases ──
	case st.phase == PhaseIdentify:
		applyIdentifyPhaseUpdate(clean, st, ev)
	case reAnalyzed.MatchString(clean):
		applyRepoAnalyzed(clean, st, ev)
	case reRepoStep.MatchString(clean):
		applyRepoStep(clean, st, ev)
	}
}

func parseProgress(line string, st *scanProgress) *ProgressEvent {
	clean := stripANSI(line)
	ev := &ProgressEvent{Type: "log", Message: normalizeLogMessage(clean), Phase: st.phase}
	applyProgressCase(clean, st, ev)
	ev.Phase = st.phase
	ev.Current = st.current
	ev.Total = st.total
	pct := calcPct(st)
	if pct > st.pctFloor {
		st.pctFloor = pct
	}
	if ev.Label != "" {
		st.label = ev.Label
	}
	ev.Pct = st.pctFloor
	return ev
}

func calcPct(st *scanProgress) int {
	round := func(f float64) int { return int(math.Round(f)) }
	switch st.phase {
	case PhaseIdle:
		return 0
	case PhaseIdentify:
		if st.total == 0 {
			return 5
		}
		return 5 + round(float64(st.current)/float64(st.total)*30) // 5–35%
	case PhaseAnalyzing:
		if st.total == 0 {
			return 38
		}
		return 38 + round(float64(st.current)/float64(st.total)*56) // 38–94%
	case PhaseReporting:
		return 96
	case PhaseComplete:
		return 100
	case PhaseError:
		return 100
	}
	return 0
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func stripANSI(s string) string {
	return ansiRe.ReplaceAllString(s, "")
}

// shouldBroadcastLog returns false for spinner animation frames and for the
// empty timestamp-prefix fragments produced when golc embeds a \r in a log
// message (the custom formatter outputs "[YYYY-MM-DD HH:MM:SS] LEVEL \r<msg>"
// and readLines splits on \r, leaving a fragment with no message content).
func shouldBroadcastLog(line string) bool {
	clean := stripANSI(line)
	// Custom-formatter lines: [2026-04-27 12:12:04] LEVEL message
	if strings.HasPrefix(clean, "[20") {
		// Split into at most 4 parts: ["[date", "time]", "LEVEL", "message"]
		parts := strings.SplitN(clean, " ", 4)
		if len(parts) < 4 || strings.TrimSpace(parts[3]) == "" {
			return false // no message content — discard the empty prefix fragment
		}
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(clean))
	for _, kw := range []string{"waiting for workers", "error", "warning"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// readLines reads from r and calls fn for each non-empty line. '\n' is the
// line terminator; '\r' bytes are silently discarded so that log lines
// containing an embedded \r (e.g. "\r\t✅ Repo: …") are emitted as a single
// complete line rather than split into a bare prefix and a content fragment.
func readLines(r io.Reader, fn func(string)) {
	buf := make([]byte, 32*1024)
	var pending strings.Builder
	for {
		n, err := r.Read(buf)
		for _, b := range buf[:n] {
			if b == '\n' {
				if pending.Len() > 0 {
					fn(pending.String())
					pending.Reset()
				}
			} else if b != '\r' {
				pending.WriteByte(b)
			}
		}
		if err != nil { // io.EOF or real error
			break
		}
	}
	if pending.Len() > 0 {
		fn(pending.String())
	}
}

// ─── Analysis runner ──────────────────────────────────────────────────────────

func findBinary(name string) (string, error) {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	// Check same dir as current executable
	exe, err := os.Executable()
	if err == nil {
		candidate := filepath.Join(filepath.Dir(exe), name)
		if _, err2 := os.Stat(candidate); err2 == nil {
			return candidate, nil
		}
	}
	// Check CWD
	cwd, _ := os.Getwd()
	candidate := filepath.Join(cwd, name)
	if _, err2 := os.Stat(candidate); err2 == nil {
		return candidate, nil
	}
	return "", fmt.Errorf("binary %q not found", name)
}

// findFreePort returns the preferred port if it is available, otherwise asks
// the OS for any free port.
func findFreePort(preferred int) int {
	l, err := net.Listen("tcp", fmt.Sprintf(":%d", preferred))
	if err == nil {
		l.Close()
		return preferred
	}
	// Preferred port is busy — let the OS pick one.
	l, err = net.Listen("tcp", ":0")
	if err != nil {
		return preferred // last resort: try the preferred and let it fail
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return port
}

// killPort kills any process listening on the given TCP port.
// Uses lsof on macOS/Linux and netstat on Windows.
func killPort(port int) {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("localhost:%d", port), 200*time.Millisecond)
	if err != nil {
		return // nothing listening
	}
	conn.Close()

	var pids []int
	switch runtime.GOOS {
	case "windows":
		pids = pidsByPortWindows(port)
	default:
		pids = pidsByPortUnix(port)
	}
	for _, pid := range pids {
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Kill()
		}
	}
}

// windowsSystem32 returns the absolute path to a System32 executable, so the
// command is never resolved through a caller-controlled PATH.
func windowsSystem32(exe string) string {
	systemRoot := os.Getenv("SystemRoot")
	if systemRoot == "" {
		systemRoot = `C:\Windows`
	}
	return filepath.Join(systemRoot, "System32", exe)
}

// firstExistingPath returns the first absolute path that exists, or "" if none
// of them do. Used to address a helper binary without searching PATH.
func firstExistingPath(paths ...string) string {
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// pidsByPortUnix uses lsof to find PIDs bound to a TCP port on macOS/Linux.
func pidsByPortUnix(port int) []int {
	portArg := fmt.Sprintf(":%d", port)
	// lsof may live in /usr/sbin (macOS) or /usr/bin (Linux).
	for _, bin := range []string{"/usr/sbin/lsof", "/usr/bin/lsof", "lsof"} {
		out, err := exec.Command(bin, "-ti", portArg).Output()
		if err != nil {
			continue
		}
		return parsePidList(string(out))
	}
	return nil
}

// pidsByPortWindows uses netstat -ano to find PIDs bound to a TCP port on Windows.
func pidsByPortWindows(port int) []int {
	netstatPath := windowsSystem32("netstat.exe")
	out, err := exec.Command(netstatPath, "-ano").Output()
	if err != nil {
		return nil
	}
	portSuffix := fmt.Sprintf(":%d", port)
	var pids []int
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		// Expected format: Proto  LocalAddr  ForeignAddr  State  PID
		if len(fields) < 5 {
			continue
		}
		if !strings.HasSuffix(fields[1], portSuffix) {
			continue
		}
		if strings.ToUpper(fields[3]) != "LISTENING" {
			continue
		}
		if pid, err := strconv.Atoi(fields[4]); err == nil && pid > 0 {
			pids = append(pids, pid)
		}
	}
	return pids
}

// parsePidList splits whitespace-separated PID output (lsof -t format).
func parsePidList(s string) []int {
	var pids []int
	for _, f := range strings.Fields(s) {
		if pid, err := strconv.Atoi(f); err == nil && pid > 0 {
			pids = append(pids, pid)
		}
	}
	return pids
}

func runAnalysis(platformKey string) {
	safePlatformKey, ok := sanitizePlatformKey(platformKey)
	if !ok {
		appState.broadcast(ProgressEvent{
			Type:    "error",
			Message: "unknown platform: " + platformKey,
			Phase:   PhaseError,
		})
		appState.mu.Lock()
		appState.running = false
		appState.phase = PhaseError
		appState.mu.Unlock()
		return
	}

	golcBin, err := os.Executable()
	if err != nil {
		appState.broadcast(ProgressEvent{
			Type:    "error",
			Message: "could not resolve executable path: " + err.Error(),
			Phase:   PhaseError,
		})
		appState.mu.Lock()
		appState.running = false
		appState.phase = PhaseError
		appState.mu.Unlock()
		return
	}

	// Delete Results dir before running analysis
	_ = os.RemoveAll("Results")

	cmd := exec.Command(golcBin, "--internal-run", safePlatformKey)
	cmd.Stdin = strings.NewReader("")

	outR, outW, _ := os.Pipe()
	cmd.Stdout = outW
	cmd.Stderr = outW

	if err := cmd.Start(); err != nil {
		appState.broadcast(ProgressEvent{
			Type:    "error",
			Message: "Failed to start golc: " + err.Error(),
			Phase:   PhaseError,
		})
		appState.mu.Lock()
		appState.running = false
		appState.phase = PhaseError
		appState.golcCmd = nil
		appState.mu.Unlock()
		_ = outW.Close()
		_ = outR.Close()
		return
	}
	outW.Close()
	appState.mu.Lock()
	appState.golcCmd = cmd
	appState.mu.Unlock()

	appState.broadcast(ProgressEvent{
		Type:    "progress",
		Message: "Starting GoLC analysis for platform: " + platformKey,
		Phase:   PhaseIdentify,
		Pct:     2,
	})

	// Local parse state
	parseState := &scanProgress{phase: PhaseIdentify}
	var lastLine string

	// Read using raw chunks split on \r or \n so the spinner's \r-terminated
	// animation frames don't accumulate into a single "line" and overflow a
	// bufio.Scanner buffer (default 64 KB → ErrTooLong → pipe closed → SIGPIPE).
	readLines(outR, func(line string) {
		lastLine = line
		ev := parseProgress(line, parseState)
		appState.mu.Lock()
		appState.scanProgress = *parseState
		appState.mu.Unlock()
		// Drop spinner animation frames (type="log" from non-logrus lines).
		// Progress/complete/error events are always forwarded.
		if ev.Type != "log" || shouldBroadcastLog(line) {
			appState.broadcast(*ev)
		}
	})

	outR.Close()
	exitErr := cmd.Wait()

	appState.mu.Lock()
	appState.running = false
	appState.finishedAt = time.Now()
	appState.golcCmd = nil
	if exitErr != nil && parseState.phase != PhaseComplete {
		reason := failureReason(lastLine)
		appState.phase = PhaseError
		appState.errMsg = reason
		appState.mu.Unlock()
		if reason == "" {
			reason = exitErr.Error()
		}
		appState.broadcast(ProgressEvent{
			Type:    "error",
			Message: "Analysis failed: " + reason,
			Phase:   PhaseError,
			Pct:     100,
		})
	} else {
		appState.phase = PhaseComplete
		appState.mu.Unlock()
		appState.broadcast(ProgressEvent{
			Type:    "complete",
			Message: "Analysis complete. Click 'View results' to open the dashboard.",
			Phase:   PhaseComplete,
			Pct:     100,
		})
	}
}

// failureReason explains a failed analysis. When the last line GoLC printed is
// an ERROR or FATAL log line ("[2026-12-07 10:00:00] ERROR ❌ <reason>"), that reason is
// why GoLC stopped. Anything else printed last (a crash trace, an info line) gives no
// reason, since an earlier, unrelated error line would be misleading.
func failureReason(lastLine string) string {
	line := stripANSI(lastLine)
	_, reason, ok := strings.Cut(line, "] ERROR ")
	if !ok {
		_, reason, _ = strings.Cut(line, "] FATAL ")
	}
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(reason), "❌"))
}

// ─── HTTP handlers ────────────────────────────────────────────────────────────

func handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(contentTypeHeader, "text/html; charset=utf-8")
	_ = launcherPage.ExecuteTemplate(w, "launcher.html", map[string]interface{}{"ResultsAllPort": utils.ResultsPublicPort(resultsAllPort)})
}

func handleGetConfig(w http.ResponseWriter, r *http.Request) {
	platform := r.URL.Query().Get("platform")
	if platform == "" {
		http.Error(w, "missing platform", 400)
		return
	}
	cfg, err := getPlatformConfig(platform)
	if err != nil {
		// Return empty object — no config yet
		cfg = map[string]interface{}{}
	}
	w.Header().Set(contentTypeHeader, contentTypeJSON)
	_ = json.NewEncoder(w).Encode(cfg)
}

type RunRequest struct {
	Platform string                 `json:"platform"`
	Config   map[string]interface{} `json:"config"`
}

func handleRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, errPostOnly, 405)
		return
	}

	appState.mu.RLock()
	already := appState.running
	appState.mu.RUnlock()
	if already {
		http.Error(w, "analysis already running", 409)
		return
	}

	var req RunRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Platform == "" {
		http.Error(w, "invalid request body", 400)
		return
	}

	if _, ok := platformDefaults[req.Platform]; !ok {
		http.Error(w, "unknown platform", 400)
		return
	}

	// Persist config
	if err := savePlatformConfig(req.Platform, req.Config); err != nil {
		http.Error(w, "failed to save config: "+err.Error(), 500)
		return
	}

	appState.reset()
	appState.mu.Lock()
	appState.running = true
	appState.platform = req.Platform
	appState.startedAt = time.Now()
	appState.phase = PhaseIdentify
	appState.mu.Unlock()

	go runAnalysis(req.Platform)

	w.Header().Set(contentTypeHeader, contentTypeJSON)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "started"})
}

func handleEvents(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(contentTypeHeader, "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", 500)
		return
	}

	ch := make(chan ProgressEvent, 50)
	appState.addClient(ch)
	defer appState.removeClient(ch)

	// Replay buffered events so reconnecting clients catch up
	appState.mu.RLock()
	buffered := make([]ProgressEvent, len(appState.eventBuf))
	copy(buffered, appState.eventBuf)
	appState.mu.RUnlock()

	send := func(ev ProgressEvent) {
		data, _ := json.Marshal(ev)
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}

	for _, ev := range buffered {
		send(ev)
	}

	// Send a heartbeat every 20s to keep the connection alive
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case ev := <-ch:
			send(ev)
		case <-ticker.C:
			fmt.Fprintf(w, ": heartbeat\n\n")
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

// maxActiveRepos caps the repositories the page lists as in progress. Folders are all
// analyzed at once, so there can be hundreds.
const maxActiveRepos = 10

type activeRepo struct {
	Name      string `json:"name"`
	Step      string `json:"step"`
	ElapsedMs int64  `json:"elapsedMs"`
}

type statusResponse struct {
	Platform    string       `json:"platform"`
	Running     bool         `json:"running"`
	Stopped     bool         `json:"stopped"`
	Phase       Phase        `json:"phase"`
	Label       string       `json:"label"`
	Current     int          `json:"current"`
	Total       int          `json:"total"`
	Skipped     int          `json:"skipped"`
	Pct         int          `json:"pct"`
	Error       string       `json:"error"`
	ElapsedMs   int64        `json:"elapsedMs"`
	Active      []activeRepo `json:"active"` // longest running first
	ActiveTotal int          `json:"activeTotal"`
	Recent      []string     `json:"recent"`
}

// handleStatus is what the page follows a scan with. Times are sent as elapsed, because
// the browser's clock need not agree with this machine's.
func handleStatus(w http.ResponseWriter, r *http.Request) {
	appState.mu.RLock()
	defer appState.mu.RUnlock()

	now := time.Now()
	resp := statusResponse{
		Platform:    appState.platform,
		Running:     appState.running,
		Stopped:     appState.stopped,
		Phase:       appState.phase,
		Label:       appState.label,
		Current:     appState.current,
		Total:       appState.total,
		Skipped:     appState.skipped,
		Pct:         calcPct(&appState.scanProgress),
		Error:       appState.errMsg,
		Active:      []activeRepo{},
		ActiveTotal: len(appState.active),
		Recent:      appState.recent,
	}
	if !appState.startedAt.IsZero() {
		end := now
		if !appState.finishedAt.IsZero() {
			end = appState.finishedAt
		}
		resp.ElapsedMs = end.Sub(appState.startedAt).Milliseconds()
	}
	for _, repo := range appState.active[:min(len(appState.active), maxActiveRepos)] {
		resp.Active = append(resp.Active, activeRepo{repo.name, repo.step, now.Sub(repo.started).Milliseconds()})
	}

	w.Header().Set(contentTypeHeader, contentTypeJSON)
	_ = json.NewEncoder(w).Encode(resp)
}

type summaryResponse struct {
	LinesOfCode  string              `json:"linesOfCode"`
	Repositories int                 `json:"repositories"`
	Skipped      []utils.SkippedRepo `json:"skipped"`
	Unlisted     []utils.Unlisted    `json:"unlisted"`
}

// handleSummary gives the outcome of the last scan, from the files it wrote. A scan that
// failed may have left no total, but still say which repositories it could not analyze.
func handleSummary(w http.ResponseWriter, r *http.Request) {
	var report utils.Globalinfo
	if data, err := os.ReadFile("Results/GlobalReport.json"); err == nil {
		_ = json.Unmarshal(data, &report)
	}
	var unlisted []utils.Unlisted
	if summary := utils.LoadScanSummary("Results"); summary != nil {
		unlisted = summary.Unlisted
	}
	w.Header().Set(contentTypeHeader, contentTypeJSON)
	_ = json.NewEncoder(w).Encode(summaryResponse{
		LinesOfCode:  report.TotalLinesOfCode,
		Repositories: report.NumberRepos,
		Skipped:      utils.LoadSkippedRepos("Results"),
		Unlisted:     unlisted,
	})
}

func handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, errPostOnly, 405)
		return
	}
	appState.mu.Lock()
	cmd := appState.golcCmd
	if cmd != nil { // a late request must not turn a stopped scan into a failed one
		appState.stopped = true
	}
	appState.mu.Unlock()

	if cmd == nil || cmd.Process == nil {
		http.Error(w, "no analysis running", 409)
		return
	}
	_ = cmd.Process.Kill()
	w.Header().Set(contentTypeHeader, contentTypeJSON)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "stopped"})
}

func handleOpenResults(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, errPostOnly, 405)
		return
	}

	bin, err := findBinary("ResultsAll")

	appState.mu.Lock()
	// Always kill the old ResultsAll — it caches data at startup and must be
	// restarted to pick up results from a new analysis.
	if appState.resultsProc != nil {
		_ = appState.resultsProc.Kill()
		appState.resultsProc = nil
	}
	// Kill any stale ResultsAll from a previous session that may hold the port.
	if appState.resultsPort != 0 {
		killPort(appState.resultsPort)
	}

	if err != nil {
		port := appState.resultsPort
		if port == 0 {
			port = resultsAllPort
		}
		appState.mu.Unlock()
		writeResultsLocation(w, port, "ResultsAll binary not found")
		return
	}

	// Pick a free port — prefer the configured default, fall back to any free one.
	port := findFreePort(resultsAllPort)
	appState.resultsPort = port

	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), fmt.Sprintf("GOLC_RESULTS_PORT=%d", port))
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if cmd.Start() == nil {
		appState.resultsProc = cmd.Process
	}
	appState.mu.Unlock()

	// Give ResultsAll a moment to bind the port.
	time.Sleep(800 * time.Millisecond)

	writeResultsLocation(w, port, "")
}

// writeResultsLocation tells the page where the dashboard is. The page opens it
// on the host it was itself loaded from, so only the port comes from here: the
// bound port, or GOLC_RESULTS_PUBLIC_PORT when Docker publishes it elsewhere.
func writeResultsLocation(w http.ResponseWriter, boundPort int, note string) {
	port := utils.ResultsPublicPort(boundPort)
	resp := map[string]interface{}{"url": fmt.Sprintf("http://localhost:%d", port), "port": port}
	if note != "" {
		resp["note"] = note
	}
	w.Header().Set(contentTypeHeader, contentTypeJSON)
	_ = json.NewEncoder(w).Encode(resp)
}

func handleDownloadDebug(w http.ResponseWriter, r *http.Request) {
	const debugLog = "Logs/debug.log"
	f, err := os.Open(debugLog)
	if err != nil {
		http.Error(w, "debug.log not found", http.StatusNotFound)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="debug.log"`)
	_, _ = io.Copy(w, f)
}

var staticHandler = func() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic("embedded dist/ not found: " + err.Error())
	}
	return http.StripPrefix("/dist/", http.FileServer(http.FS(sub)))
}()

func handleStatic(w http.ResponseWriter, r *http.Request) {
	staticHandler.ServeHTTP(w, r)
}

// openBrowser launches the default browser to url on macOS, Windows, and Linux.
// Each handler is addressed by absolute path rather than searched for on PATH, so
// the URL opener cannot be shadowed by a writeable directory earlier in it.
// Failing to open is not fatal: main prints the URL for the user to copy.
func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("/usr/bin/open", url)
	case "windows":
		// empty second argument avoids issues with URLs containing '&'
		cmd = exec.Command(windowsSystem32("cmd.exe"), "/c", "start", "", url)
	default:
		// xdg-open's location varies by distribution.
		opener := firstExistingPath("/usr/bin/xdg-open", "/bin/xdg-open", "/usr/local/bin/xdg-open")
		if opener == "" {
			return
		}
		cmd = exec.Command(opener, url)
	}
	_ = cmd.Start()
}

// ─── Main ─────────────────────────────────────────────────────────────────────

func main() {
	utils.ChdirToBinaryDir()

	// Report the build and exit. Without this the stamped version was unreachable: there
	// was no way to ask a binary which release it came from.
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "-v") {
		fmt.Printf("GoLC %s\n", assets.Version)
		os.Exit(0)
	}

	// When invoked as an internal analysis subprocess, run the GoLC engine and exit.
	if len(os.Args) > 1 && os.Args[1] == "--internal-run" {
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "usage: golc-launcher --internal-run <platform>")
			os.Exit(1)
		}
		runGolcInProcess(os.Args[2])
		os.Exit(0)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", handleIndex)
	mux.HandleFunc("/api/config", handleGetConfig)
	mux.HandleFunc("/api/run", handleRun)
	mux.HandleFunc("/api/stop", handleStop)
	mux.HandleFunc("/api/events", handleEvents)
	mux.HandleFunc("/api/status", handleStatus)
	mux.HandleFunc("/api/summary", handleSummary)
	mux.HandleFunc("/api/open-results", handleOpenResults)
	mux.HandleFunc("/api/download-debug", handleDownloadDebug)
	mux.HandleFunc("/dist/", handleStatic)

	port := findFreePort(launcherPort)
	url := fmt.Sprintf("http://localhost:%d", port)

	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		fmt.Fprintln(os.Stderr, "server error:", err)
		os.Exit(1)
	}

	fmt.Printf("GoLC Web UI started on %s\n", url)
	openBrowser(url)

	if err := http.Serve(ln, mux); err != nil {
		fmt.Fprintln(os.Stderr, "server error:", err)
		os.Exit(1)
	}
}
