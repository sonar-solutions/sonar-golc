package utils

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// PullRequestMonths is how many full calendar months pull requests are counted over.
const PullRequestMonths = 12

// monthFormat is how the report file writes the first month counted.
const monthFormat = "2006-01"

// PullRequestWindow is the period pull requests are counted over: from the start of its
// first month up to, but not including, End.
type PullRequestWindow struct {
	Start, End time.Time
}

// LastFullMonths returns the last PullRequestMonths full calendar months before now. The
// current month is left out: it is not over, so it would pull the average down.
func LastFullMonths(now time.Time) PullRequestWindow {
	now = now.UTC()
	end := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	return PullRequestWindow{Start: end.AddDate(0, -PullRequestMonths, 0), End: end}
}

// Month returns which of the window's months t is in, from 0. ok is false outside of it.
func (w PullRequestWindow) Month(t time.Time) (month int, ok bool) {
	t = t.UTC()
	if t.Before(w.Start) || !t.Before(w.End) {
		return 0, false
	}
	return (t.Year()-w.Start.Year())*12 + int(t.Month()) - int(w.Start.Month()), true
}

// PullRequestCount is how many pull requests one repository had in each month.
type PullRequestCount struct {
	Months [PullRequestMonths]int `json:"Months"` // without the ones opened by bots
	// Bots counts the pull requests left out of Months, by the bot that opened them.
	Bots map[string]int `json:"Bots,omitempty"`
	// Unavailable says why the pull requests could not be read. The counts are then empty.
	Unavailable string `json:"Unavailable,omitempty"`
}

// Total is every pull request counted.
func (c PullRequestCount) Total() int {
	total := 0
	for _, count := range c.Months {
		total += count
	}
	return total
}

// ByBots is every pull request left out because a bot opened it.
func (c PullRequestCount) ByBots() int {
	total := 0
	for _, count := range c.Bots {
		total += count
	}
	return total
}

// PerMonth writes the monthly average, never rounding some pull requests down to none.
func (c PullRequestCount) PerMonth() string { return pullRequestsPerMonth(c.Total()) }

func pullRequestsPerMonth(total int) string {
	if total > 0 && total < PullRequestMonths {
		return "<1"
	}
	return withThousandsSeparator(roundedMonthly(total))
}

func roundedMonthly(total int) int { return (total + PullRequestMonths/2) / PullRequestMonths }

func withThousandsSeparator(n int) string {
	digits := fmt.Sprint(n)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
}

// PullRequestReport holds the pull requests of every repository the scan set out to count,
// by the key a deselection matches on.
type PullRequestReport struct {
	FirstMonth   string                      `json:"FirstMonth"` // YYYY-MM
	Repositories map[string]PullRequestCount `json:"Repositories"`
}

// NewPullRequestReport returns an empty report over a window.
func NewPullRequestReport(window PullRequestWindow) PullRequestReport {
	return PullRequestReport{FirstMonth: window.Start.Format(monthFormat), Repositories: map[string]PullRequestCount{}}
}

// Count returns a repository's pull requests. One the report does not know was never
// asked for, and must not read as having none.
func (r *PullRequestReport) Count(key string) PullRequestCount {
	if count, ok := r.Repositories[key]; ok {
		return count
	}
	return PullRequestCount{Unavailable: "not counted"}
}

// PullRequestReportPath returns the location of the report for a base Results directory.
func PullRequestReportPath(baseResultsDir string) string {
	return filepath.Join(baseResultsDir, "config", "analysis_pull_requests.json")
}

// SavePullRequestReport writes the report under <baseResultsDir>/config.
func SavePullRequestReport(baseResultsDir string, report PullRequestReport) error {
	path := PullRequestReportPath(baseResultsDir)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(report, "", "    ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

// LoadPullRequestReport reads the report for a base Results directory. It is nil when the
// scan did not count pull requests, and the reports then leave them out altogether.
func LoadPullRequestReport(baseResultsDir string) *PullRequestReport {
	data, err := os.ReadFile(PullRequestReportPath(baseResultsDir))
	if err != nil {
		return nil
	}
	var report PullRequestReport
	if err := json.Unmarshal(data, &report); err != nil {
		return nil
	}
	if _, err := time.Parse(monthFormat, report.FirstMonth); err != nil {
		return nil
	}
	return &report
}

// PullRequestMonth is one bar of the chart.
type PullRequestMonth struct {
	Start time.Time
	Count int
}

// BotPullRequests is how many pull requests one bot opened.
type BotPullRequests struct {
	Bot   string
	Count int
}

// PullRequestSummary adds up the pull requests of several repositories.
type PullRequestSummary struct {
	Months []PullRequestMonth
	Total  int
	// Bots are the pull requests left out of the total, the busiest bot first.
	Bots   []BotPullRequests
	ByBots int
	// Counted and Unavailable are how many of the repositories could be read, and could not.
	Counted, Unavailable int
	// Reason is why the first repository that could not be read was not.
	Reason string
}

// Summarize adds up the pull requests of the repositories with these keys. It is nil when
// the scan did not count pull requests.
func (r *PullRequestReport) Summarize(keys []string) *PullRequestSummary {
	if r == nil {
		return nil
	}
	first, err := time.Parse(monthFormat, r.FirstMonth)
	if err != nil {
		return nil
	}
	summary := &PullRequestSummary{Months: make([]PullRequestMonth, PullRequestMonths)}
	for i := range summary.Months {
		summary.Months[i].Start = first.AddDate(0, i, 0)
	}
	bots := map[string]int{}
	for _, key := range keys {
		count := r.Count(key)
		if count.Unavailable != "" {
			summary.Unavailable++
			if summary.Reason == "" {
				summary.Reason = count.Unavailable
			}
			continue
		}
		summary.Counted++
		for i, n := range count.Months {
			summary.Months[i].Count += n
			summary.Total += n
		}
		for bot, n := range count.Bots {
			bots[bot] += n
			summary.ByBots += n
		}
	}
	for bot, n := range bots {
		summary.Bots = append(summary.Bots, BotPullRequests{Bot: bot, Count: n})
	}
	sort.Slice(summary.Bots, func(i, j int) bool {
		if summary.Bots[i].Count != summary.Bots[j].Count {
			return summary.Bots[i].Count > summary.Bots[j].Count
		}
		return strings.ToLower(summary.Bots[i].Bot) < strings.ToLower(summary.Bots[j].Bot)
	})
	return summary
}

// PerMonth writes the monthly average.
func (s PullRequestSummary) PerMonth() string { return pullRequestsPerMonth(s.Total) }

// Busiest is the size of the largest month, which the chart's bars are drawn against.
func (s PullRequestSummary) Busiest() int {
	busiest := 0
	for _, month := range s.Months {
		busiest = max(busiest, month.Count)
	}
	return busiest
}

// First and Last are the first and the last month counted.
func (s PullRequestSummary) First() time.Time { return s.Months[0].Start }
func (s PullRequestSummary) Last() time.Time  { return s.Months[len(s.Months)-1].Start }
