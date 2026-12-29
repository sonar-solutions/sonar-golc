//go:build resultsall
// +build resultsall

package main

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

// pdfText extracts the drawn text strings from a PDF so assertions can check what a
// reader would actually see, rather than only that a file exists.
func pdfText(raw []byte) string {
	var decoded strings.Builder
	for _, m := range regexp.MustCompile(`(?s)stream\r?\n(.*?)endstream`).FindAllSubmatch(raw, -1) {
		r, err := zlib.NewReader(bytes.NewReader(m[1]))
		if err != nil {
			continue
		}
		var buf bytes.Buffer
		if _, err := buf.ReadFrom(r); err == nil {
			decoded.Write(buf.Bytes())
		}
		_ = r.Close()
	}
	// PDF string literals escape parentheses, so "(filtered)" is stored as
	// "\(filtered\)". The escape-aware alternation is required: a plain `\((.*?)\)`
	// stops at the escaped closing paren and truncates the label, which silently
	// breaks any assertion about parenthesized text.
	var text strings.Builder
	for _, m := range regexp.MustCompile(`\(((?:\\.|[^\\()])*)\)`).FindAllStringSubmatch(decoded.String(), -1) {
		text.WriteString(m[1])
	}
	return strings.NewReplacer(`\(`, "(", `\)`, ")", `\\`, `\`).Replace(text.String())
}

// Fixture identities and report names, named rather than repeated as literals so a
// rename is one edit and a typo is a compile error.
const (
	orgAcme    = "acme"
	repoKeep   = "keep"
	repoDrop   = "drop"
	branchMain = "main"

	reportPDF = "global-report.pdf"
	reportCSV = "repository-summary.csv"

	msgApplyDeselection = "applyDeselection: %v"
)

// keyDrop is the deselection key the page submits for the fixture's smaller repository.
var keyDrop = utils.DeselectionKey(orgAcme, repoDrop, branchMain)

// The fixture's arithmetic, named so assertions read as intent rather than magic
// strings: repoKeep contributes 1000 code lines and repoDrop 250, so the full scan totals
// 1250 and deselecting repoDrop leaves 1000.
var (
	rawTotalLOC      = utils.FormatCodeLines(1250)
	filteredTotalLOC = utils.FormatCodeLines(1000)
)

// setupResultsFixture builds a minimal but complete Results tree in a temp working
// directory: two repositories, one large and one small, with the by-file and
// by-language reports and the global artifacts the page reads.
func setupResultsFixture(t *testing.T) {
	t.Helper()

	dir := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	for _, sub := range []string{
		"Results/config",
		"Results/byfile-report",
		"Results/bylanguage-report",
	} {
		if err := os.MkdirAll(sub, 0755); err != nil {
			t.Fatal(err)
		}
	}

	writeJSON := func(path string, v any) {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}

	writeJSON("Results/config/analysis_result_github.json", map[string]any{
		"NumRepositories": 2,
		"ProjectBranches": []map[string]any{
			{"Org": orgAcme, "RepoSlug": repoKeep, "MainBranch": branchMain},
			{"Org": orgAcme, "RepoSlug": repoDrop, "MainBranch": branchMain},
		},
	})

	writeJSON("Results/byfile-report/Result_acme__keep__main_byfile.json", map[string]int{
		"TotalLines": 1200, "TotalBlankLines": 100, "TotalComments": 100, "TotalCodeLines": 1000,
	})
	writeJSON("Results/byfile-report/Result_acme__drop__main_byfile.json", map[string]int{
		"TotalLines": 300, "TotalBlankLines": 20, "TotalComments": 30, "TotalCodeLines": 250,
	})

	writeJSON("Results/bylanguage-report/Result_acme__keep__main.json", map[string]any{
		"Results": []map[string]any{{"Language": "Go", "CodeLines": 1000}},
	})
	writeJSON("Results/bylanguage-report/Result_acme__drop__main.json", map[string]any{
		"Results": []map[string]any{{"Language": "Java", "CodeLines": 250}},
	})

	writeJSON("Results/GlobalReport.json", map[string]any{
		"Organization":           orgAcme,
		"TotalLinesOfCode":       "1.25K",
		"LargestRepository":      repoKeep,
		"LinesOfCodeLargestRepo": "1.00K",
		"DevOpsPlatform":         "github",
		"NumberRepos":            2,
		"ScanDate":               "2026-12-29",
	})
}

// tablePageData builds a PageData the way loadApplicationData does, so template tests
// exercise the same field wiring the server produces instead of setting fields by hand and
// drifting from it. `all` is in ranked order; the named keys are the deselected ones.
func tablePageData(platform string, all []RepositoryData, deselectedKeys ...string) PageData {
	set := utils.DeselectionSet{}
	for _, k := range deselectedKeys {
		set[k] = true
	}
	kept, removed := partitionDeselected(all, set)
	return PageData{
		Platform:            platform,
		Repositories:        kept,
		Deselected:          removed,
		TableRows:           buildTableRows(all, set),
		DeselectedCount:     len(removed),
		ScannedRepositories: len(all),
		SelectionActive:     len(removed) > 0,
	}
}

func TestApplyDeselectionFiltersEveryTotal(t *testing.T) {
	setupResultsFixture(t)

	resp, err := applyDeselection([]string{keyDrop})
	if err != nil {
		t.Fatalf(msgApplyDeselection, err)
	}

	if resp.DeselectedCount != 1 {
		t.Errorf("DeselectedCount = %d, want 1", resp.DeselectedCount)
	}
	if resp.CountedRepositories != 1 {
		t.Errorf("CountedRepositories = %d, want 1", resp.CountedRepositories)
	}
	// 1000 kept, 250 removed. The raw figure must still be reported so the drop is
	// visible rather than silent.
	if want := utils.FormatCodeLines(1000); resp.TotalLinesOfCode != want {
		t.Errorf("TotalLinesOfCode = %q, want %q", resp.TotalLinesOfCode, want)
	}
	if resp.RawTotalLinesOfCode != "1.25K" {
		t.Errorf("RawTotalLinesOfCode = %q, want 1.25K", resp.RawTotalLinesOfCode)
	}

	// The published view must agree with the response.
	pd := snapshot()
	if len(pd.Repositories) != 1 || pd.Repositories[0].Repository != repoKeep {
		t.Errorf("Repositories = %+v, want only keep", pd.Repositories)
	}
	if len(pd.Deselected) != 1 || pd.Deselected[0].Repository != repoDrop {
		t.Errorf("Deselected = %+v, want only drop", pd.Deselected)
	}

	// The regenerated language breakdown must have dropped Java entirely, since the
	// only Java came from the deselected repository. This is the check that the page
	// chart and the reports describe the same repository set.
	for _, lang := range pd.RawLanguages {
		if strings.TrimSpace(lang.Language) == "Java" && lang.CodeLines != 0 {
			t.Errorf("Java still present with %d lines after deselecting its only repo", lang.CodeLines)
		}
	}
}

func TestApplyDeselectionIsReversible(t *testing.T) {
	setupResultsFixture(t)

	if _, err := applyDeselection([]string{keyDrop}); err != nil {
		t.Fatalf(msgApplyDeselection, err)
	}

	// Resetting to the full scan must restore the original figures exactly — that is
	// what makes the feature safe to experiment with in front of a customer.
	resp, err := applyDeselection(nil)
	if err != nil {
		t.Fatalf("applyDeselection(nil): %v", err)
	}
	if resp.DeselectedCount != 0 {
		t.Errorf("DeselectedCount = %d, want 0", resp.DeselectedCount)
	}
	if resp.CountedRepositories != 2 {
		t.Errorf("CountedRepositories = %d, want 2", resp.CountedRepositories)
	}

	pd := snapshot()
	if pd.GlobalReport.TotalLinesOfCode != "1.25K" {
		t.Errorf("TotalLinesOfCode = %q, want the scanned 1.25K", pd.GlobalReport.TotalLinesOfCode)
	}
	if pd.GlobalReport.NumberRepos != 2 {
		t.Errorf("NumberRepos = %d, want 2", pd.GlobalReport.NumberRepos)
	}
	if len(pd.Deselected) != 0 {
		t.Errorf("Deselected = %+v, want empty", pd.Deselected)
	}
	if got := utils.LoadDeselectedRepos(resultsBaseDir); len(got) != 0 {
		t.Errorf("persisted selection = %+v, want empty", got)
	}
}

func TestApplyDeselectionIgnoresUnknownKeys(t *testing.T) {
	setupResultsFixture(t)

	// Keys come from the browser, so anything not matching an analyzed repository
	// must be dropped rather than persisted as a no-op entry.
	resp, err := applyDeselection([]string{"not__a__repo", keyDrop})
	if err != nil {
		t.Fatalf(msgApplyDeselection, err)
	}
	if resp.Ignored != 1 {
		t.Errorf("Ignored = %d, want 1", resp.Ignored)
	}
	if resp.DeselectedCount != 1 {
		t.Errorf("DeselectedCount = %d, want 1", resp.DeselectedCount)
	}
	for _, rec := range utils.LoadDeselectedRepos(resultsBaseDir) {
		if rec.Key == "not__a__repo" {
			t.Error("unknown key was persisted")
		}
	}
}

func TestApplyDeselectionDeduplicatesKeys(t *testing.T) {
	setupResultsFixture(t)

	key := keyDrop
	resp, err := applyDeselection([]string{key, key})
	if err != nil {
		t.Fatalf(msgApplyDeselection, err)
	}
	if resp.DeselectedCount != 1 {
		t.Errorf("DeselectedCount = %d, want 1", resp.DeselectedCount)
	}
}

func TestApplyDeselectionRefusesToDeselectEverything(t *testing.T) {
	setupResultsFixture(t)

	_, err := applyDeselection([]string{
		utils.DeselectionKey(orgAcme, repoKeep, branchMain),
		keyDrop,
	})
	if err == nil {
		t.Fatal("expected an error when every repository is deselected")
	}

	// The rejected request must leave nothing behind: no persisted selection and no
	// regenerated zero-LOC reports.
	if got := utils.LoadDeselectedRepos(resultsBaseDir); len(got) != 0 {
		t.Errorf("persisted selection = %+v, want empty after a rejected request", got)
	}
}

func TestHandleDeselectedRejectsBadInput(t *testing.T) {
	setupResultsFixture(t)

	t.Run("malformed body", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/deselected", strings.NewReader("{not json"))
		rec := httptest.NewRecorder()
		handleDeselected(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusBadRequest)
		}
	})

	t.Run("wrong method", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodDelete, "/api/deselected", nil)
		rec := httptest.NewRecorder()
		handleDeselected(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
		}
	})

	t.Run("deselecting everything", func(t *testing.T) {
		body, _ := json.Marshal(DeselectionRequest{Keys: []string{
			utils.DeselectionKey(orgAcme, repoKeep, branchMain),
			keyDrop,
		}})
		req := httptest.NewRequest(http.MethodPost, "/api/deselected", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handleDeselected(rec, req)
		// 422, not 500: the request is well-formed and the server is healthy — the
		// instruction is just one that can never be carried out, so a caller must not be
		// told to retry it.
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusUnprocessableEntity)
		}
		if !strings.Contains(rec.Body.String(), "at least one must remain counted") {
			t.Errorf("response should explain the constraint, got %q", rec.Body.String())
		}
	})
}

func TestHandleDeselectedRoundTrip(t *testing.T) {
	setupResultsFixture(t)

	pd, err := loadApplicationData()
	if err != nil {
		t.Fatalf("loadApplicationData: %v", err)
	}
	publish(pd)

	body, _ := json.Marshal(DeselectionRequest{Keys: []string{keyDrop}})
	rec := httptest.NewRecorder()
	handleDeselected(rec, httptest.NewRequest(http.MethodPost, "/api/deselected", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}

	// GET must then report what was deselected.
	rec = httptest.NewRecorder()
	handleDeselected(rec, httptest.NewRequest(http.MethodGet, "/api/deselected", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", rec.Code)
	}
	var got []RepositoryData
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("GET body is not valid JSON: %v", err)
	}
	if len(got) != 1 || got[0].Repository != repoDrop {
		t.Errorf("GET returned %+v, want one entry for drop", got)
	}
}

// serveReport drives the real download handler and returns the recorder.
func serveReport(t *testing.T, name string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handleReport(rec, httptest.NewRequest(http.MethodGet, "/reports/"+name, nil))
	return rec
}

// readReport downloads a report and returns what a reader would see of it.
func readReport(t *testing.T, name string) string {
	t.Helper()
	rec := serveReport(t, name)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: status = %d (body: %s)", name, rec.Code, rec.Body.String())
	}
	if strings.HasSuffix(name, ".pdf") {
		return pdfText(rec.Body.Bytes())
	}
	return rec.Body.String()
}

// The download name must say what the file covers, since it gets detached from the
// dashboard and shared.
func TestReportsAreNamedAfterWhatTheyCover(t *testing.T) {
	setupResultsFixture(t)
	check := func(scope string) {
		t.Helper()
		for name, want := range map[string]string{
			reportPDF: "attachment; filename=GoLC_acme_2026-12-29_" + scope + ".pdf",
			reportCSV: "attachment; filename=GoLC_acme_2026-12-29_" + scope + "_repositories.csv",
		} {
			rec := serveReport(t, name)
			if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
				t.Errorf("%s: status %d with %d bytes", name, rec.Code, rec.Body.Len())
			}
			if got := rec.Header().Get("Content-Disposition"); got != want {
				t.Errorf("%s: Content-Disposition = %q, want %q", name, got, want)
			}
		}
	}

	check("full-scan")
	if _, err := applyDeselection([]string{keyDrop}); err != nil {
		t.Fatalf(msgApplyDeselection, err)
	}
	check("selection")
	if _, err := applyDeselection(nil); err != nil {
		t.Fatalf("applyDeselection(nil): %v", err)
	}
	check("full-scan")
}

// The full scan's reports in Results are the scan's to write: a download must neither replace
// them nor leave a copy that goes stale with the next change of the selection.
func TestDownloadingLeavesNothingInResults(t *testing.T) {
	setupResultsFixture(t)
	list := func() (files []string) {
		t.Helper()
		err := filepath.WalkDir(resultsBaseDir, func(path string, _ os.DirEntry, err error) error {
			files = append(files, path)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	before := list()
	readReport(t, reportPDF)
	readReport(t, reportCSV)
	if after := list(); !reflect.DeepEqual(before, after) {
		t.Errorf("Results holds %v after the downloads, want %v", after, before)
	}
}

func TestReportThatCannotBeBuiltIsAnError(t *testing.T) {
	setupResultsFixture(t)
	if err := os.Remove("Results/GlobalReport.json"); err != nil {
		t.Fatal(err)
	}
	rec := serveReport(t, reportPDF)
	if rec.Code != http.StatusInternalServerError || rec.Header().Get("Content-Disposition") != "" {
		t.Errorf("status = %d, disposition %q; want 500 and no file", rec.Code, rec.Header().Get("Content-Disposition"))
	}
}

func TestReportsFollowTheSelection(t *testing.T) {
	setupResultsFixture(t)

	full := readReport(t, reportPDF)
	if !strings.Contains(full, rawTotalLOC) {
		t.Errorf("full-scan report should show the unfiltered total %s", rawTotalLOC)
	}
	for _, unwanted := range []string{"Total LOC (filtered)", "Deselected"} {
		if strings.Contains(full, unwanted) {
			t.Errorf("the full-scan report must not mention %q", unwanted)
		}
	}

	if _, err := applyDeselection([]string{keyDrop}); err != nil {
		t.Fatalf(msgApplyDeselection, err)
	}
	selection := readReport(t, reportPDF)
	// The headline card says the number is filtered, so a reader glancing at the first page
	// cannot mistake it for the whole scan, whose total is stated for comparison. What was
	// left out is disclosed.
	for _, want := range []string{filteredTotalLOC, rawTotalLOC, "Total LOC (filtered)", "Deselected", repoDrop} {
		if !strings.Contains(selection, want) {
			t.Errorf("selection report missing %q", want)
		}
	}
	csv := readReport(t, reportCSV)
	for _, want := range []string{"TOTAL,,,1 repositories,,1200,100,100,1000,", "DESELECTED,acme,,drop,main,300,20,30,250,Java,250"} {
		if !strings.Contains(csv, want) {
			t.Errorf("CSV missing %q:\n%s", want, csv)
		}
	}
}

func TestGlobalPDFListsTopRepositories(t *testing.T) {
	setupResultsFixture(t)

	text := readReport(t, reportPDF)

	if !strings.Contains(text, "Repositories by Lines of Code") {
		t.Fatal("global report should list the largest repositories")
	}
	for _, want := range []string{repoKeep, repoDrop, "Go 1.00K", "SHARE %"} {
		if !strings.Contains(text, want) {
			t.Errorf("top-repositories table missing %q", want)
		}
	}
	// The section header states how many are shown, and both fixture repos qualify.
	if !strings.Contains(text, "Top 2 Repositories") {
		t.Error("heading should state how many repositories are listed")
	}
	// Primary languages come from the per-repository files.
	if !strings.Contains(text, "Go") || !strings.Contains(text, "Java") {
		t.Error("each listed repository should show its main language")
	}
}

func TestGlobalPDFTopRepositoriesRespectSelection(t *testing.T) {
	setupResultsFixture(t)

	if _, err := applyDeselection([]string{keyDrop}); err != nil {
		t.Fatalf(msgApplyDeselection, err)
	}
	custom := readReport(t, reportPDF)
	// A report that excludes a repository from its totals must not then rank it among
	// the largest — that would contradict the very figures on its first page.
	if !strings.Contains(custom, "Top 1 Repositories") {
		t.Error("the report should rank only the repositories it counts")
	}
	if strings.Contains(custom, "Java") {
		t.Error("the deselected repository's language should not appear in the ranking")
	}

}

func TestSummaryCSVCarriesLanguages(t *testing.T) {
	setupResultsFixture(t)
	csv := readReport(t, reportCSV)
	// The top languages have fixed columns so a spreadsheet can pivot on them.
	for _, want := range []string{"#,Organization,Project,Repository,Branch,", "Language 1", "Language 3 Code Lines", "1,acme,,keep,main,1200,100,100,1000,Go,1000"} {
		if !strings.Contains(csv, want) {
			t.Errorf("summary CSV missing %q:\n%s", want, csv)
		}
	}
}

func TestUnknownReportIs404(t *testing.T) {
	setupResultsFixture(t)
	if rec := serveReport(t, "not-a-report.pdf"); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

func TestPageLanguagesFollowTheSelection(t *testing.T) {
	setupResultsFixture(t)

	if _, err := applyDeselection([]string{keyDrop}); err != nil {
		t.Fatalf(msgApplyDeselection, err)
	}

	// Java came only from the deselected repository, so it must be gone.
	for _, lang := range snapshot().RawLanguages {
		if lang.Language == "Java" {
			t.Errorf("Java should not appear: its only repository was deselected")
		}
	}
}

// Both pages offer the same two downloads, of what the page counts.
func TestNavigationOffersThePDFAndTheCSV(t *testing.T) {
	setupResultsFixture(t)
	detail, err := getRepositoryDetailData(keyKeep)
	if err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{
		"results page":    renderTemplate(t, tablePageData("github", nil)),
		"repository page": renderPage(t, "repository.html", detail),
	} {
		if n := strings.Count(out, `href="/reports/`); n != 2 {
			t.Errorf("%s links to %d reports, want two", name, n)
		}
		for _, want := range []string{`href="/reports/` + reportPDF + `"`, "Download PDF", `href="/reports/` + reportCSV + `"`, "Download CSV"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s missing %q", name, want)
			}
		}
		for _, unwanted := range []string{"apiButton", `href="/download"`, ".zip"} {
			if strings.Contains(out, unwanted) {
				t.Errorf("%s still offers %q", name, unwanted)
			}
		}
	}
}

// Two projects can each hold a repository of the same name. Each has its own row, page and
// switches.
func TestSameNamedRepositoriesAreToldApart(t *testing.T) {
	setupResultsFixture(t)
	if err := os.Remove("Results/config/analysis_result_github.json"); err != nil {
		t.Fatal(err)
	}
	write := func(path string, v any) {
		t.Helper()
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(resultsBaseDir, path), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	projects := map[string]int{"Payments": 200, "Orders": 100}
	branches := []utils.ProjectBranch{}
	for project, lines := range projects {
		branches = append(branches, utils.ProjectBranch{Org: orgAcme, ProjectKey: project, RepoSlug: "api", MainBranch: branchMain})
		stem := "Result_" + project + "__api__main"
		write("byfile-report/"+stem+"_byfile.json", map[string]int{"TotalLines": lines, "TotalBlankLines": 0, "TotalComments": 0, "TotalCodeLines": lines})
		write("bylanguage-report/"+stem+".json", map[string]any{"Results": []map[string]any{
			{"Language": "Go", "CodeLines": lines - 3}, {"Language": "Java", "CodeLines": 1},
			{"Language": "Ruby", "CodeLines": 1}, {"Language": "PHP", "CodeLines": 1}}})
	}
	write("config/analysis_result_azure.json", utils.AnalysisResult{NumRepositories: 2, ProjectBranches: branches})
	write("GlobalReport.json", map[string]any{"Organization": orgAcme, "TotalLinesOfCode": "300", "DevOpsPlatform": "azure", "NumberRepos": 2})

	pd, err := loadApplicationData()
	if err != nil {
		t.Fatal(err)
	}
	publish(pd)
	if len(pd.Repositories) != 2 || !pd.NamesOwner() {
		t.Fatalf("repositories = %+v, want both, with their project", pd.Repositories)
	}
	out := renderTemplate(t, pd)
	for project, lines := range projects {
		key := utils.DeselectionKey(project, "api", branchMain)
		// Its name, and the "+1" for the languages the row has no room for.
		if n := strings.Count(out, `href="/repository/`+key+`"`); n != 2 || !strings.Contains(out, project) {
			t.Errorf("%d links lead to the repository of %s, want 2", n, project)
		}
		detail, err := getRepositoryDetailData(key)
		if err != nil {
			t.Fatal(err)
		}
		if detail.TotalCodeLines != lines || detail.Project != project {
			t.Errorf("%s: page shows %q with %d lines, want %d", project, detail.Project, detail.TotalCodeLines, lines)
		}
	}

	if pdf := readReport(t, reportPDF); !strings.Contains(pdf, "Payments/api") || !strings.Contains(pdf, "Orders/api") {
		t.Error("the PDF should say which project each repository is in")
	}

	// Leaving one out keeps the other.
	if _, err := applyDeselection([]string{utils.DeselectionKey("Orders", "api", branchMain)}); err != nil {
		t.Fatalf(msgApplyDeselection, err)
	}
	csv := readReport(t, reportCSV)
	for _, want := range []string{"1,acme,Payments,api,main,200,", "DESELECTED,acme,Orders,api,main,100,"} {
		if !strings.Contains(csv, want) {
			t.Errorf("CSV missing %q:\n%s", want, csv)
		}
	}
}

func TestRepositoryTableShowsTopLanguages(t *testing.T) {
	setupResultsFixture(t)

	pd, err := loadApplicationData()
	if err != nil {
		t.Fatalf("loadApplicationData: %v", err)
	}

	var keep *RepositoryData
	for i := range pd.Repositories {
		if pd.Repositories[i].Repository == repoKeep {
			keep = &pd.Repositories[i]
		}
	}
	if keep == nil {
		t.Fatal("fixture repository 'keep' missing")
	}
	if len(keep.TopLanguages) != 1 || keep.TopLanguages[0].Language != "Go" {
		t.Errorf("TopLanguages = %+v, want one entry for Go", keep.TopLanguages)
	}
	if keep.PrimaryLanguage() != "Go" {
		t.Errorf("PrimaryLanguage() = %q, want Go", keep.PrimaryLanguage())
	}

	out := renderTemplate(t, pd)
	if !strings.Contains(out, "Top languages") {
		t.Error("repository table should have a Top languages column")
	}
	if !strings.Contains(out, `data-column="language"`) {
		t.Error("the Top Languages column should be sortable")
	}
	if !strings.Contains(out, `data-language="Go"`) {
		t.Error("rows should carry the primary language as a sort key")
	}
	if !strings.Contains(out, "Go") || !strings.Contains(out, keep.TopLanguages[0].CodeLinesF) {
		t.Error("the cell should show the language and its code lines")
	}
}

func TestDeselectedRowKeepsItsPosition(t *testing.T) {
	// A deselected repository must stay where it ranks. Moving it to the bottom loses the
	// size ordering the table is read for, and makes the row hard to find again to undo.
	all := []RepositoryData{
		{Key: "acme__big__main", Repository: "big", Branch: branchMain, CodeLines: 900},
		{Key: "acme__mid__main", Repository: "mid", Branch: branchMain, CodeLines: 500},
		{Key: "acme__small__main", Repository: "small", Branch: branchMain, CodeLines: 100},
	}
	// Deselect the middle one — the position most likely to be disturbed.
	out := renderTemplate(t, tablePageData("github", all, "acme__mid__main"))

	body := out[strings.Index(out, `<tbody id="repositoryTableBody">`):]
	body = body[:strings.Index(body, "</tbody>")]

	order := regexp.MustCompile(`data-key="([^"]*)"`).FindAllStringSubmatch(body, -1)
	got := make([]string, 0, len(order))
	for _, m := range order {
		got = append(got, m[1])
	}
	want := []string{"acme__big__main", "acme__mid__main", "acme__small__main"}
	if len(got) != len(want) {
		t.Fatalf("rendered %d rows, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d = %q, want %q (deselected row must not move)", i, got[i], want[i])
		}
	}

	// Numbering skips the deselected row rather than renumbering around it, which is what
	// the em dash in its row column stands for.
	nums := regexp.MustCompile(`<td class="row-num muted">([^<]*)</td>`).FindAllStringSubmatch(body, -1)
	gotNums := make([]string, 0, len(nums))
	for _, m := range nums {
		gotNums = append(gotNums, m[1])
	}
	wantNums := []string{"1", "&mdash;", "2"}
	for i := range wantNums {
		if i >= len(gotNums) || gotNums[i] != wantNums[i] {
			t.Errorf("row numbers = %v, want %v", gotNums, wantNums)
			break
		}
	}

	// And it is still the deselected one, muted and re-selectable.
	if !strings.Contains(body, `class="left-out"`) || strings.Count(body, " checked") != 2 {
		t.Errorf("expected one unchecked deselected row and two checked rows; body=%q", body)
	}
}

func TestRepositoryTableShowsDashWhenLanguagesUnknown(t *testing.T) {
	// A repository whose by-language result file is missing must read as unknown rather
	// than as an empty cell that looks like a rendering bug.
	out := renderTemplate(t, tablePageData("github", []RepositoryData{
		{Key: "acme__nolang__main", Repository: "nolang", Branch: branchMain},
	}))
	if !strings.Contains(out, `class="langs"><span class="muted">&mdash;</span>`) {
		t.Error("a repository with no language data should render an em dash")
	}
}

func TestRepositoryTableColumnCountsLineUp(t *testing.T) {
	out := renderTemplate(t, tablePageData("github", []RepositoryData{
		{Key: "acme__keep__main", Repository: repoKeep, Branch: branchMain},
	}))
	header := out[strings.Index(out, "<thead>"):strings.Index(out, `<tbody id="repositoryTableBody">`)]
	row := out[strings.Index(out, `<tbody id="repositoryTableBody">`):]
	row = row[:strings.Index(row, "</tr>")]
	if columns, cells := strings.Count(header, "<th>")+strings.Count(header, "<th "), strings.Count(row, "<td"); columns != cells {
		t.Errorf("the header has %d columns and a row %d cells", columns, cells)
	}
}

func TestPartitionDeselectedPage(t *testing.T) {
	repos := []RepositoryData{
		{Number: 1, Key: "acme__a__main", Repository: "a"},
		{Number: 2, Key: "acme__b__main", Repository: "b"},
		{Number: 3, Key: "acme__c__main", Repository: "c"},
	}
	kept, removed := partitionDeselected(repos, utils.DeselectionSet{"acme__b__main": true})

	if len(kept) != 2 || len(removed) != 1 {
		t.Fatalf("kept %d removed %d, want 2 and 1", len(kept), len(removed))
	}
	if kept[0].Number != 1 || kept[1].Number != 2 || removed[0].Number != 1 {
		t.Error("each group should be renumbered from 1")
	}
}

func TestAdjustGlobalInfoPageUntouchedWhenNothingDeselected(t *testing.T) {
	in := Globalinfo{
		TotalLinesOfCode:       "9.99M",
		LargestRepository:      "mono",
		LinesOfCodeLargestRepo: "1.00M",
		NumberRepos:            7,
		ExcludedLanguages:      utils.DefaultExcludedLanguages,
	}
	if got := adjustGlobalInfo(in, []LanguageData{{Language: "Go", CodeLines: 1}}, nil, 0, utils.DefaultLanguageExclusion()); !reflect.DeepEqual(got, in) {
		t.Errorf("adjustGlobalInfo changed an unfiltered report:\n got %+v\nwant %+v", got, in)
	}
}

func TestRepositoryTableRendersSelectionControls(t *testing.T) {
	pd := tablePageData("github", []RepositoryData{
		{Key: "acme__keep__main", Repository: repoKeep, Branch: branchMain, CodeLines: 1000, CodeLinesF: "1.00K"},
		{Key: "acme__drop__main", Repository: repoDrop, Branch: branchMain, CodeLines: 250, CodeLinesF: "250"},
	}, "acme__drop__main")
	pd.LeftOut = buildLeftOutView(pd.TableRows, nil, utils.DefaultLanguageExclusion(), 1250)
	out := renderTemplate(t, pd)

	// No Apply button: a checkbox applies as soon as it changes.
	if strings.Contains(out, "Apply selection") {
		t.Error("rendered page still has an Apply button")
	}
	for _, want := range []string{
		"submitRepositories(() => { box.checked = !box.checked; })",
		`id="btnResetSelection"`,
		`id="selectAll"`,
		`class="repo-select"`,
		`value="acme__keep__main"`,
		`value="acme__drop__main"`,
		`class="left-out"`,
		"1 of 2 counted",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered page missing %q", want)
		}
	}

	// The banner has to state both what was removed and the unfiltered total.
	for _, want := range []string{"Left out by you:</b> drop.", "250 lines less than the full scan, which was 1.25K."} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered page missing %q", want)
		}
	}
}

func TestRepositoryTableOmitsBannerWhenUnfiltered(t *testing.T) {
	out := renderTemplate(t, PageData{
		Platform: "github",
		Repositories: []RepositoryData{
			{Number: 1, Key: "acme__keep__main", Repository: repoKeep, Branch: branchMain},
		},
	})
	if strings.Contains(out, `class="left-out"`) {
		t.Error("no deselected rows should render on an unfiltered page")
	}
	if strings.Contains(out, `id="leftOut"`) {
		t.Error("the exclusion banner should be omitted on an unfiltered page")
	}
}

func TestClearedSelectionSurvivesReload(t *testing.T) {
	setupResultsFixture(t)

	// Simulate the scan clearing a stale selection, as golc does at the end of a run.
	if err := utils.SaveDeselectedRepos(resultsBaseDir, []utils.DeselectedRepo{
		{Key: keyDrop, Repo: repoDrop},
	}); err != nil {
		t.Fatal(err)
	}
	if err := utils.ClearDeselectedRepos(resultsBaseDir); err != nil {
		t.Fatal(err)
	}

	pd, err := loadApplicationData()
	if err != nil {
		t.Fatalf("loadApplicationData: %v", err)
	}
	if pd.DeselectedCount != 0 {
		t.Errorf("DeselectedCount = %d, want 0 after a clear", pd.DeselectedCount)
	}
	if len(pd.Repositories) != 2 {
		t.Errorf("got %d repositories, want 2", len(pd.Repositories))
	}
	if _, err := os.Stat(filepath.Join(resultsBaseDir, "config", "deselected_repos.json")); !os.IsNotExist(err) {
		t.Errorf("selection file should be gone, stat err = %v", err)
	}
}
