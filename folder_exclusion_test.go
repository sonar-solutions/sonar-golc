//go:build resultsall
// +build resultsall

package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

// setupFolderFixture gives the "keep" repository of the shared fixture files in folders:
// 1000 lines of Go, 600 of them in vendor and 400 in src, and 50 of YAML in vendor.
func setupFolderFixture(t *testing.T) {
	t.Helper()
	setupResultsFixture(t)
	write := func(path string, v any) {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("Results/byfile-report/Result_acme__keep__main_byfile.json", map[string]any{
		"TotalLines": 1300, "TotalBlankLines": 130, "TotalComments": 120, "TotalCodeLines": 1050,
		"Results": []utils.RepoFile{
			{File: "vendor/lib/a.go", Language: "Go", Lines: 600, BlankLines: 60, Comments: 40, CodeLines: 500},
			{File: "vendor/b.go", Language: "Go", Lines: 120, BlankLines: 10, Comments: 10, CodeLines: 100},
			{File: "vendor/c.yml", Language: "YAML", Lines: 60, BlankLines: 5, Comments: 5, CodeLines: 50},
			{File: "src/main.go", Language: "Go", Lines: 520, BlankLines: 55, Comments: 65, CodeLines: 400},
		},
	})
	write("Results/bylanguage-report/Result_acme__keep__main.json", map[string]any{
		"Results": []map[string]any{
			{"Language": "Go", "Files": 3, "Lines": 1240, "BlankLines": 125, "Comments": 115, "CodeLines": 1000},
			{"Language": "YAML", "Files": 1, "Lines": 60, "BlankLines": 5, "Comments": 5, "CodeLines": 50},
		},
	})
	pd, err := loadApplicationData()
	if err != nil {
		t.Fatal(err)
	}
	publish(pd)
}

func leaveOut(t *testing.T, folder string) *RepoFolderResponse {
	t.Helper()
	resp, err := applyRepoFolderChange(RepoFolderRequest{Key: keyKeep, Folder: folder, Counted: counted(false)})
	if err != nil {
		t.Fatalf("leaving out %s: %v", folder, err)
	}
	return resp
}

func TestLeavingAFolderOutRecountsEverything(t *testing.T) {
	setupFolderFixture(t)
	resp := leaveOut(t, "vendor")
	if resp.CodeLines != 400 || resp.TotalLinesOfCode != "650" {
		t.Errorf("response = %+v, want 400 lines in keep and 650 in total", resp)
	}

	pd := snapshot()
	if got := languageRow(t, pd, "Go"); got.CountedLines != 400 {
		t.Errorf("Go counts %d lines, want 400", got.CountedLines)
	}
	// The switch of a language left out by default says what it would add, which no longer
	// includes the folder's lines.
	if got := languageRow(t, pd, "YAML"); got.CodeLines != 0 || !got.Excluded {
		t.Errorf("YAML = %+v, want no lines left, still listed", got)
	}
	keep := pd.Repositories[0]
	if keep.Repository != repoKeep || keep.Lines != 520 || keep.BlankLines != 55 || keep.Comments != 65 {
		t.Errorf("row = %+v, want src's lines alone", keep)
	}

	out := renderTemplate(t, pd)
	for _, want := range []string{"1 folder in keep.", "600 lines less than the full scan, which was 1.25K.",
		`<a href="/repository/keep/main">Review</a>`, "1 folder left out"} {
		if !strings.Contains(out, want) {
			t.Errorf("results page missing %q", want)
		}
	}

	detail, err := getRepositoryDetailData(repoKeep, branchMain)
	if err != nil {
		t.Fatal(err)
	}
	if detail.TotalCodeLines != 400 || detail.FullCodeLines != 1000 || detail.FoldersCodeLines != 600 ||
		detail.TotalFiles != 1 || detail.TotalLines != 520 {
		t.Errorf("detail = %+v", detail)
	}
	page := renderPage(t, "repository.html", detail)
	for _, want := range []string{"600 of 1.00K left out", "<b>Left out:</b> <code>vendor</code>, 600 lines", `value="vendor">Put back`} {
		if !strings.Contains(page, want) {
			t.Errorf("repository page missing %q", want)
		}
	}
}

func TestFolderSelectionReachesTheReports(t *testing.T) {
	setupFolderFixture(t)
	leaveOut(t, "vendor")

	rec := httptest.NewRecorder()
	handleReport(rec, httptest.NewRequest(http.MethodGet, "/reports/"+reportGlobalCustomized, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Disposition"), "GlobalReport_selection.pdf") {
		t.Fatalf("status %d, disposition %q", rec.Code, rec.Header().Get("Content-Disposition"))
	}
	pdf := pdfText(t, customizedVariant.globalPDFPath())
	for _, want := range []string{"650", "Folders Left Out (1)", "vendor", "LOC LEFT OUT"} {
		if !strings.Contains(pdf, want) {
			t.Errorf("PDF missing %q", want)
		}
	}
	csv, err := os.ReadFile(customizedVariant.summaryCSVPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(csv), "keep,main,520,55,65,400,Go,400") {
		t.Errorf("CSV does not leave the folder out:\n%s", csv)
	}

	// The full scan is not affected.
	if err := ensureReports(fullScanVariant); err != nil {
		t.Fatal(err)
	}
	if full := pdfText(t, fullScanVariant.globalPDFPath()); !strings.Contains(full, rawTotalLOC) || strings.Contains(full, "Folders Left Out") {
		t.Error("the full-scan PDF should count every folder")
	}

	// Another folder makes the cached report stale.
	before := reportStamp(customizedVariant, nil, utils.LoadLanguageExclusion(resultsBaseDir))
	if _, err := applyRepoFolderChange(RepoFolderRequest{Key: keyKeep, Folder: "vendor", Counted: counted(true)}); err != nil {
		t.Fatal(err)
	}
	leaveOut(t, "vendor/lib")
	if before == reportStamp(customizedVariant, nil, utils.LoadLanguageExclusion(resultsBaseDir)) {
		t.Error("a different folder should give the report a different stamp")
	}
}

func TestPuttingAFolderBackReturnsToTheFullScan(t *testing.T) {
	setupFolderFixture(t)
	leaveOut(t, "vendor")
	if err := ensureReports(customizedVariant); err != nil {
		t.Fatal(err)
	}
	if _, err := applyRepoFolderChange(RepoFolderRequest{Key: keyKeep, Folder: "vendor", Counted: counted(true)}); err != nil {
		t.Fatal(err)
	}
	pd := snapshot()
	if pd.SelectionActive || pd.GlobalReport.TotalLinesOfCode != rawTotalLOC {
		t.Errorf("active %v, total %s; want the full scan again", pd.SelectionActive, pd.GlobalReport.TotalLinesOfCode)
	}
	if _, err := os.Stat(customizedReportsDir); !os.IsNotExist(err) {
		t.Error("the reports of the old selection should be gone")
	}
}

func TestLeavingAParentOutCoversItsFolders(t *testing.T) {
	setupFolderFixture(t)
	leaveOut(t, "vendor/lib")
	if resp := leaveOut(t, "vendor"); !reflect.DeepEqual(resp.Folders, []string{"vendor"}) {
		t.Errorf("Folders = %v, want vendor alone", resp.Folders)
	}
	// Its folders are switched with it, not on their own.
	_, err := applyRepoFolderChange(RepoFolderRequest{Key: keyKeep, Folder: "vendor/lib", Counted: counted(true)})
	var refused errRepoLanguageRequest
	if !errors.As(err, &refused) {
		t.Errorf("counting a folder inside one left out: err = %v, want it refused", err)
	}
}

func TestFolderRequestsAreChecked(t *testing.T) {
	setupFolderFixture(t)
	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handleRepoFolders(rec, httptest.NewRequest(http.MethodPost, "/api/repo-folders", strings.NewReader(body)))
		return rec
	}
	for body, want := range map[string]int{
		`not json`:                  http.StatusBadRequest,
		`{"Key":"` + keyKeep + `"}`: http.StatusBadRequest,
		`{"Key":"` + keyKeep + `","Folder":"/","Counted":false}`:           http.StatusBadRequest,
		`{"Key":"acme__nope__main","Folder":"vendor","Counted":false}`:     http.StatusNotFound,
		`{"Key":"` + keyKeep + `","Folder":"nope","Counted":false}`:        http.StatusNotFound,
		`{"Key":"` + keyKeep + `","Folder":"../etc","Counted":false}`:      http.StatusNotFound,
		`{"Key":"` + keyKeep + `","Folder":"vendor/b.go","Counted":false}`: http.StatusNotFound,
	} {
		if rec := post(body); rec.Code != want {
			t.Errorf("%s: status %d, want %d (%s)", body, rec.Code, want, rec.Body)
		}
	}
	rec := httptest.NewRecorder()
	handleRepoFolders(rec, httptest.NewRequest(http.MethodGet, "/api/repo-folders", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: status %d, want 405", rec.Code)
	}
	if utils.LoadLanguageExclusion(resultsBaseDir).HasFolderCuts() {
		t.Error("a refused request should save nothing")
	}
}

// Leaving out the last folder that counts asks to leave the repository out instead, and
// the repository comes back as it was before that.
func TestLeavingTheLastFolderOutAsksToDeselect(t *testing.T) {
	setupFolderFixture(t)
	leaveOut(t, "vendor")

	req := RepoFolderRequest{Key: keyKeep, Folder: "src", Counted: counted(false)}
	_, err := applyRepoFolderChange(req)
	var ask errNothingLeft
	if !errors.As(err, &ask) || ask.conflict.Repository != repoKeep || ask.conflict.Folder != "src" {
		t.Fatalf("err = %v, want a confirmation for src in keep", err)
	}
	if snapshot().DeselectedCount != 0 {
		t.Fatal("nothing should change before it is confirmed")
	}

	req.Deselect = true
	resp, err := applyRepoFolderChange(req)
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Deselected || !reflect.DeepEqual(resp.Folders, []string{"vendor"}) {
		t.Errorf("response = %+v, want keep deselected with vendor still left out", resp)
	}
	// While it is left out its folders cannot be changed.
	if _, err := applyRepoFolderChange(RepoFolderRequest{Key: keyKeep, Folder: "vendor", Counted: counted(true)}); err == nil {
		t.Error("a repository left out should refuse folder changes")
	}
	if _, err := applyDeselection(nil); err != nil {
		t.Fatal(err)
	}
	if got := snapshot().Repositories[0].CodeLines; got != 400 {
		t.Errorf("keep came back with %d lines, want 400", got)
	}
}

// Folders and languages are saved apart, so changing one keeps the other, and the reset
// clears both.
func TestFoldersAndLanguagesAreIndependent(t *testing.T) {
	setupFolderFixture(t)
	leaveOut(t, "vendor/lib")
	if _, err := applyLanguageExclusion([]string{}); err != nil { // count YAML too
		t.Fatal(err)
	}
	if got := snapshot().Repositories[0].CodeLines; got != 550 {
		t.Errorf("keep = %d lines, want 550: its 1050 less the folder's 500", got)
	}
	if _, err := applyRepoLanguageChange(RepoLanguageRequest{Key: keyKeep, Language: "YAML", Counted: counted(false)}); err != nil {
		t.Fatal(err)
	}
	if got := snapshot().Repositories[0].CodeLines; got != 500 {
		t.Errorf("keep = %d lines, want 500", got)
	}
	if err := resetSelection(); err != nil {
		t.Fatal(err)
	}
	if pd := snapshot(); pd.SelectionActive || pd.GlobalReport.TotalLinesOfCode != rawTotalLOC {
		t.Errorf("after the reset: active %v, total %s", pd.SelectionActive, pd.GlobalReport.TotalLinesOfCode)
	}
}
