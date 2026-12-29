package utils

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jung-kurt/gofpdf"
)

func day(value string) time.Time {
	t, err := time.Parse(time.DateOnly, value)
	if err != nil {
		panic(err)
	}
	return t
}

func TestLastFullMonthsLeavesOutTheCurrentMonth(t *testing.T) {
	tests := []struct{ now, start, end string }{
		{"2026-12-29", "2025-12-01", "2026-12-01"},
		{"2027-01-01", "2026-01-01", "2027-01-01"},
		{"2028-02-29", "2027-02-01", "2028-02-01"},
		{"2026-03-31", "2025-03-01", "2026-03-01"},
	}
	for _, tt := range tests {
		window := LastFullMonths(day(tt.now))
		if !window.Start.Equal(day(tt.start)) || !window.End.Equal(day(tt.end)) {
			t.Errorf("LastFullMonths(%s) = %s to %s, want %s to %s", tt.now, window.Start, window.End, tt.start, tt.end)
		}
	}
}

func TestPullRequestWindowMonth(t *testing.T) {
	window := LastFullMonths(day("2026-12-29"))
	tests := []struct {
		when  time.Time
		month int
		ok    bool
	}{
		{day("2025-12-01"), 0, true},
		{day("2026-01-01").Add(-time.Second), 0, true},
		{day("2026-01-01"), 1, true},
		{day("2026-12-01").Add(-time.Second), 11, true},
		{day("2026-12-01"), 0, false},
		{day("2025-12-01").Add(-time.Second), 0, false},
		// 1 December in Tokyo is still November in UTC, which every date is counted in.
		{time.Date(2026, 12, 1, 8, 0, 0, 0, time.FixedZone("JST", 9*3600)), 11, true},
	}
	for _, tt := range tests {
		if month, ok := window.Month(tt.when); month != tt.month || ok != tt.ok {
			t.Errorf("Month(%s) = %d, %v, want %d, %v", tt.when, month, ok, tt.month, tt.ok)
		}
	}
}

func TestPullRequestsPerMonth(t *testing.T) {
	for total, want := range map[int]string{0: "0", 1: "<1", 11: "<1", 12: "1", 17: "1", 18: "2", 18_000: "1,500"} {
		count := PullRequestCount{}
		count.Months[3] = total
		if got := count.PerMonth(); got != want {
			t.Errorf("%d in a year = %q per month, want %q", total, got, want)
		}
	}
}

func samplePullRequests() PullRequestReport {
	report := NewPullRequestReport(LastFullMonths(day("2026-12-29")))
	report.Repositories["acme__api__main"] = PullRequestCount{Months: [12]int{0: 10, 11: 14}, Bots: map[string]int{"renovate": 5, "zed": 1}}
	report.Repositories["acme__web__main"] = PullRequestCount{Months: [12]int{11: 3}, Bots: map[string]int{"renovate": 2, "alpha": 1}}
	report.Repositories["acme__secret__main"] = PullRequestCount{Unavailable: "no permission"}
	return report
}

func TestSummarizeCountsOnlyTheRepositoriesAskedFor(t *testing.T) {
	report := samplePullRequests()

	all := report.Summarize([]string{"acme__api__main", "acme__web__main", "acme__secret__main"})
	if all.Total != 27 || all.ByBots != 9 || all.Counted != 2 || all.Unavailable != 1 || all.Reason != "no permission" {
		t.Errorf("summary = %+v", all)
	}
	if want := []BotPullRequests{{"renovate", 7}, {"alpha", 1}, {"zed", 1}}; !reflect.DeepEqual(all.Bots, want) {
		t.Errorf("bots = %v, want %v", all.Bots, want)
	}
	if all.Months[0].Count != 10 || all.Months[11].Count != 17 || all.Busiest() != 17 {
		t.Errorf("months = %v", all.Months)
	}
	if !all.First().Equal(day("2025-12-01")) || !all.Last().Equal(day("2026-11-01")) {
		t.Errorf("from %s to %s", all.First(), all.Last())
	}

	if one := report.Summarize([]string{"acme__web__main"}); one.Total != 3 || one.ByBots != 3 || one.PerMonth() != "<1" {
		t.Errorf("one repository = %+v", one)
	}
	// A repository the count never heard of is missing, not empty.
	if unknown := report.Summarize([]string{"acme__new__main"}); unknown.Unavailable != 1 || unknown.Counted != 0 {
		t.Errorf("unknown repository = %+v", unknown)
	}
}

func TestPullRequestReportIsAbsentUnlessSaved(t *testing.T) {
	dir := t.TempDir()
	if LoadPullRequestReport(dir) != nil || LoadPullRequestReport(dir).Summarize([]string{"a"}) != nil {
		t.Error("a scan that did not count pull requests has a report")
	}
	report := samplePullRequests()
	if err := SavePullRequestReport(dir, report); err != nil {
		t.Fatal(err)
	}
	if got := LoadPullRequestReport(dir); got == nil || !reflect.DeepEqual(*got, report) {
		t.Errorf("loaded %+v, want %+v", got, report)
	}
	for _, broken := range []string{"{", `{"FirstMonth":"soon"}`} {
		if err := os.WriteFile(PullRequestReportPath(dir), []byte(broken), 0644); err != nil {
			t.Fatal(err)
		}
		if LoadPullRequestReport(dir) != nil {
			t.Errorf("%s was accepted as a report", broken)
		}
	}
}

func TestSavePullRequestReportFails(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := SavePullRequestReport(file, samplePullRequests()); err == nil {
		t.Error("no error for a folder that cannot be created")
	}
}

// writePullRequestResults writes the results of a scan of api, web and secret.
func writePullRequestResults(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write := func(path, content string) {
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	var branches []string
	for i, repo := range []string{"api", "web", "secret"} {
		lines := 300 - 100*i
		branches = append(branches, fmt.Sprintf(`{"Org":"acme","RepoSlug":%q,"MainBranch":"main"}`, repo))
		write("byfile-report/Result_acme__"+repo+"__main_byfile.json",
			fmt.Sprintf(`{"TotalLines":%d,"TotalBlankLines":0,"TotalComments":0,"TotalCodeLines":%d,"Results":[]}`, lines, lines))
		write("bylanguage-report/Result_acme__"+repo+"__main.json",
			fmt.Sprintf(`{"TotalCodeLines":%d,"Results":[{"Language":"Go","CodeLines":%d}]}`, lines, lines))
	}
	write("config/analysis_result_github.json", `{"NumRepositories":3,"ProjectBranches":[`+strings.Join(branches, ",")+`]}`)
	write("GlobalReport.json", `{"Organization":"acme","TotalLinesOfCode":"600","DevOpsPlatform":"github","NumberRepos":3,"ExcludedLanguages":["JSON","YAML"]}`)
	return dir
}

func csvRows(t *testing.T, dir string, selection ReportSelection) [][]string {
	t.Helper()
	var out bytes.Buffer
	if err := WriteRepositoryCSV(&out, dir, selection); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&out).ReadAll() // also fails when a row has another width
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestRepositoryCSVHasPullRequestsAtTheEnd(t *testing.T) {
	dir := writePullRequestResults(t)
	if header := csvRows(t, dir, ReportSelection{})[0]; slices.Contains(header, "PRs per Month") {
		t.Errorf("header of a scan without pull requests: %v", header)
	}
	if err := SavePullRequestReport(dir, samplePullRequests()); err != nil {
		t.Fatal(err)
	}
	last := func(row []string) []string { return row[len(row)-3:] }

	rows := csvRows(t, dir, ReportSelection{})
	for i, want := range [][]string{
		{"PRs per Month", "PRs 12 Months", "PRs Not Counted"},
		{"2.0", "24", "6"}, {"0.2", "3", "3"},
		{"not available", "not available", "not available"},
		{"2.2", "27", "9"},
	} {
		if !reflect.DeepEqual(last(rows[i]), want) {
			t.Errorf("row %d ends with %v, want %v", i, last(rows[i]), want)
		}
	}

	left := csvRows(t, dir, ReportSelection{Deselected: []DeselectedRepo{{Key: "acme__api__main"}, {Key: "acme__web__main"}}})
	if want := []string{"not available", "not available", "not available"}; !reflect.DeepEqual(last(left[2]), want) {
		t.Errorf("total with nothing readable = %v, want %v", last(left[2]), want)
	}
	if want := []string{"2.0", "24", "6"}; left[3][0] != "DESELECTED" || !reflect.DeepEqual(last(left[3]), want) {
		t.Errorf("deselected row = %v", left[3])
	}
}

func TestPullRequestLinesInThePDF(t *testing.T) {
	report := samplePullRequests()
	tests := []struct {
		keys []string
		want []string
	}{
		{[]string{"acme__api__main"}, []string{"Average: 2 per month. Total: 24 from December 2025 to November 2026, without bots."}},
		{[]string{"acme__api__main", "acme__secret__main"}, []string{
			"Average: 2 per month. Total: 24 from December 2025 to November 2026, without bots.",
			"Incomplete: the pull requests of 1 repository could not be read: no permission."}},
		{[]string{"acme__secret__main", "other"}, []string{
			"Not available: the pull requests of 2 repositories could not be read, for example: no permission."}},
	}
	for _, tt := range tests {
		if got := pullRequestLines(*report.Summarize(tt.keys)); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("lines for %v = %q, want %q", tt.keys, got, tt.want)
		}
	}
}

func TestGlobalReportDrawsPullRequests(t *testing.T) {
	dir := writePullRequestResults(t)
	size := func() int {
		var out bytes.Buffer
		if err := WriteGlobalReport(&out, dir, ReportSelection{Excluded: DefaultLanguageExclusion()}); err != nil {
			t.Fatal(err)
		}
		return out.Len()
	}
	without := size()
	if err := SavePullRequestReport(dir, samplePullRequests()); err != nil {
		t.Fatal(err)
	}
	if with := size(); with <= without {
		t.Errorf("the report did not grow: %d bytes, %d without pull requests", with, without)
	}
}

// The chart must move to the next page as a whole: once it crosses the end of a page, every
// month's label starts a page of its own.
func TestPullRequestChartIsNeverSplit(t *testing.T) {
	report := samplePullRequests()
	for _, keys := range [][]string{{"acme__api__main"}, {"acme__api__main", "acme__secret__main"}} {
		for y := 28.0; y < 274; y += 0.5 {
			pdf := gofpdf.New("P", "mm", "A4", "")
			pdf.SetMargins(15, 28, 15)
			pdf.SetAutoPageBreak(true, 23)
			pdf.AddPage()
			pdf.SetY(y)
			renderPullRequestsSection(pdf, pdf.UnicodeTranslatorFromDescriptor(""), report.Summarize(keys), 15, 180)
			if pages := pdf.PageNo(); pages > 2 || pages == 2 && pdf.GetY() < 60 {
				t.Fatalf("from %.1f mm with %d repositories: %d pages, ending at %.1f mm", y, len(keys), pages, pdf.GetY())
			}
		}
	}
}
