package utils

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestRenderGlobalPDF_NoMojibakeStatCard renders the global PDF with an accented
// largest-repository name and asserts the stat card text is translated to the font
// encoding — no raw multi-byte UTF-8 sequence should survive into the (decompressed)
// PDF content stream. Guards the gofpdf latin1 mojibake bug for the stat cards.
func TestRenderGlobalPDF_NoMojibakeStatCard(t *testing.T) {
	_, cleanup := setupGlobalReportEnv(t)
	defer cleanup()
	if err := os.MkdirAll("Results", 0755); err != nil {
		t.Fatalf("mkdir Results: %v", err)
	}

	ginfo := Globalinfo{
		Organization:           "verify-org", // ASCII, so any leak is from the stat card
		TotalLinesOfCode:       "29",
		LargestRepository:      "café-service", // accented, user-controlled
		LinesOfCodeLargestRepo: "18",
		DevOpsPlatform:         "azure",
		NumberRepos:            2,
	}
	langs := []LanguageData{{Language: "Golang", CodeLines: 29, Percentage: 100, CodeLinesF: "29"}}
	var pdf bytes.Buffer
	if err := renderGlobalPDF(&pdf, globalPDFContent{
		Languages:   langs,
		Info:        ginfo,
		RawTotalLOC: ginfo.TotalLinesOfCode,
		RepoTotals:  []RepoTotal{{Repo: "café-service", Branch: "main", CodeLines: 18, TopLanguages: []LanguageShare{{Language: "Golang", CodeLinesF: "18"}}}},
	}); err != nil {
		t.Fatalf("renderGlobalPDF: %v", err)
	}

	var text bytes.Buffer
	for _, m := range regexp.MustCompile(`(?s)stream\r?\n(.*?)\r?\nendstream`).FindAllSubmatch(pdf.Bytes(), -1) {
		if zr, err := zlib.NewReader(bytes.NewReader(m[1])); err == nil {
			_, _ = io.Copy(&text, zr)
			_ = zr.Close()
		}
	}
	// Guard against a false pass: the stat-card text must actually be in the
	// extracted stream, otherwise the assertion below is meaningless.
	if !bytes.Contains(text.Bytes(), []byte("Largest Repo")) {
		t.Fatal("could not find stat-card text in decompressed PDF; extraction likely failed")
	}
	// é -> C3 A9 in UTF-8; after translation it becomes single-byte cp1252 0xE9.
	if bytes.Contains(text.Bytes(), []byte{0xC3, 0xA9}) {
		t.Error("untranslated UTF-8 (é) leaked into GlobalReport.pdf stat card")
	}
}

const resultMainJSON = "Result_org__repo__main.json"

// helper to set up a temp workspace and chdir into it
func setupGlobalReportEnv(t *testing.T) (string, func()) {
	t.Helper()
	tempDir, err := os.MkdirTemp("", "test_globalreport_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	orig, _ := os.Getwd()
	if err := os.Chdir(tempDir); err != nil {
		t.Fatalf("failed to chdir: %v", err)
	}
	cleanup := func() {
		_ = os.Chdir(orig)
		_ = os.RemoveAll(tempDir)
	}
	return tempDir, cleanup
}

func writeResultJSON(t *testing.T, dir, name string, data FileData) {
	t.Helper()
	path := filepath.Join(dir, name)
	b, _ := json.Marshal(data)
	if err := os.WriteFile(path, b, 0644); err != nil {
		t.Fatalf("failed to write %s: %v", path, err)
	}
}

func TestIsEligibleResultFile(t *testing.T) {
	dir, cleanup := setupGlobalReportEnv(t)
	defer cleanup()
	// create candidate files
	result := filepath.Join(dir, resultMainJSON)
	byfile := filepath.Join(dir, "Result_org__repo__main_byfile.json")
	other := filepath.Join(dir, "random.json")
	os.WriteFile(result, []byte("{}"), 0644)
	os.WriteFile(byfile, []byte("{}"), 0644)
	os.WriteFile(other, []byte("{}"), 0644)

	fiRes, _ := os.Stat(result)
	fiBy, _ := os.Stat(byfile)
	fiO, _ := os.Stat(other)
	if !isEligibleResultFile(fiRes, result) {
		t.Errorf("expected %s to be eligible", result)
	}
	if isEligibleResultFile(fiBy, byfile) {
		t.Errorf("did not expect %s to be eligible", byfile)
	}
	if isEligibleResultFile(fiO, other) {
		t.Errorf("did not expect %s to be eligible", other)
	}
}

func TestAccumulateLanguageTotalsFromFile(t *testing.T) {
	dir, cleanup := setupGlobalReportEnv(t)
	defer cleanup()
	path := filepath.Join(dir, resultMainJSON)
	writeResultJSON(t, dir, resultMainJSON, FileData{
		Results: []LanguageData1{
			{Language: "Go", CodeLines: 100},
			{Language: "Java", CodeLines: 50},
			{Language: " ", CodeLines: 999}, // ignored
		},
	})
	totals := map[string]int{}
	fileLOC, top, err := accumulateLanguageTotalsFromFile(path, totals, map[string]int{}, DefaultLanguageExclusion())
	if err != nil {
		t.Fatalf("accumulateLanguageTotalsFromFile error: %v", err)
	}
	if totals["Go"] != 100 || totals["Java"] != 50 {
		t.Errorf("unexpected totals: %+v", totals)
	}
	if fileLOC != 150 {
		t.Errorf("accumulateLanguageTotalsFromFile fileLOC = %d, want 150", fileLOC)
	}
	// And its top languages for the reports' language lines, largest first.
	if len(top) != 2 || top[0].Language != "Go" || top[1].Language != "Java" {
		t.Errorf("accumulateLanguageTotalsFromFile top = %+v, want Go then Java", top)
	}
	if _, ok := totals[""]; ok {
		t.Errorf("blank language should be ignored")
	}
}

func TestCollectLanguageTotalsSkipsByfile(t *testing.T) {
	dir, cleanup := setupGlobalReportEnv(t)
	defer cleanup()
	// arrange result files
	writeResultJSON(t, dir, "Result_org__a__main.json", FileData{
		Results: []LanguageData1{{Language: "Go", CodeLines: 10}},
	})
	writeResultJSON(t, dir, "Result_org__b__main_byfile.json", FileData{
		Results: []LanguageData1{{Language: "Go", CodeLines: 1000}},
	})
	writeResultJSON(t, dir, "random.json", FileData{
		Results: []LanguageData1{{Language: "Go", CodeLines: 999}},
	})
	totals, err := collectLanguageTotals(dir)
	if err != nil {
		t.Fatalf("collectLanguageTotals error: %v", err)
	}
	if totals["Go"] != 10 {
		t.Errorf("expected 10, got %d", totals["Go"])
	}
}

// TestParseResultFileName exercises the canonical Result_<Org>__<Repo>__<Branch>
// parser shared by the reports and the LargestRepository selection loop in
// golc.go. The non-empty `wantRepo` cases would all regress to blank under the
// pre-double-underscore single-_ split.
func TestParseResultFileName(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		wantOrg    string
		wantRepo   string
		wantBranch string
		wantOK     bool
	}{
		{"simple", "Result_org__repo__main.json", "org", "repo", "main", true},
		{"underscore in org", "Result_my_group__repo__main.json", "my_group", "repo", "main", true},
		{"underscore in repo", "Result_org__my_app__main.json", "org", "my_app", "main", true},
		{"underscore in branch", "Result_org__repo__feat_xyz.json", "org", "repo", "feat_xyz", true},
		{"byfile", "Result_org__repo__main_byfile.json", "org", "repo", "main", true},
		{"literal __ in branch survives", "Result_org__repo__feat__xyz.json", "org", "repo", "feat__xyz", true},
		{"missing branch", "Result_org__repo.json", "", "", "", false},
		{"missing prefix", "other_org__repo__main.json", "", "", "", false},
		{"legacy single-_ rejected", "Result_org_repo_main.json", "", "", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			org, repo, branch, ok := ParseResultFileName(tt.input)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if !ok {
				return
			}
			if org != tt.wantOrg || repo != tt.wantRepo || branch != tt.wantBranch {
				t.Errorf("got (%q, %q, %q), want (%q, %q, %q)",
					org, repo, branch, tt.wantOrg, tt.wantRepo, tt.wantBranch)
			}
		})
	}
}

func TestWriteGlobalReport(t *testing.T) {
	base := t.TempDir()
	branch := ProjectBranch{Org: "acme", RepoSlug: "svc", MainBranch: testBranchMain}
	writeRepoFixtures(t, base, "github", []ProjectBranch{branch}, 100)

	var pdf bytes.Buffer
	if err := WriteGlobalReport(&pdf, base, ReportSelection{}); err == nil {
		t.Error("a report without GlobalReport.json should be an error")
	}
	if pdf.Len() != 0 {
		t.Errorf("a failed report wrote %d bytes", pdf.Len())
	}

	info, _ := json.Marshal(Globalinfo{Organization: "acme", TotalLinesOfCode: "100", NumberRepos: 1})
	if err := os.WriteFile(filepath.Join(base, "GlobalReport.json"), info, 0644); err != nil {
		t.Fatal(err)
	}
	if err := WriteGlobalReport(&pdf, base, ReportSelection{}); err != nil {
		t.Fatalf("WriteGlobalReport: %v", err)
	}
	if !bytes.HasPrefix(pdf.Bytes(), []byte("%PDF-")) {
		t.Error("the report is not a PDF")
	}
}

func TestRepositoriesSharingANameAreQualifiedInTheReport(t *testing.T) {
	base := t.TempDir()
	writeRepoFixtures(t, base, "gitlab", []ProjectBranch{
		{Org: "acme", Namespace: "acme/pay/api", RepoSlug: "api", MainBranch: testBranchMain},
		{Org: "acme", Namespace: "acme/ord/eu/api", RepoSlug: "api", MainBranch: testBranchMain},
		{Org: "acme", Namespace: "acme/ord/web", RepoSlug: "web", MainBranch: "release/1.0"},
	}, 100, 200, 300)
	_, totals, err := CollectResultTotals(base, nil, LanguageExclusion{})
	if err != nil {
		t.Fatal(err)
	}
	nameRepositories(totals, repositoryLabels(base))
	var got []string
	for _, repo := range RankTopRepositories(totals, 3) {
		got = append(got, repo.Repo+" "+repo.Branch)
	}
	if want := "web release/1.0,acme/ord/eu/api main,acme/pay/api main"; strings.Join(got, ",") != want {
		t.Errorf("repositories are called %v, want %s", got, want)
	}
	folders := t.TempDir()
	writeRepoFixtures(t, folders, "file", []ProjectBranch{{RepoSlug: "web", MainBranch: "file"}}, 10)
	if got := repositoryLabels(folders)["web"]; got != (repositoryLabel{repo: "web"}) {
		t.Errorf("a local folder is labelled %+v, want its name without a branch", got)
	}
	if labels := repositoryLabels(t.TempDir()); len(labels) != 0 {
		t.Errorf("labels = %v without an inventory, want none", labels)
	}
}

func TestWriteFullScanReports(t *testing.T) {
	base := t.TempDir()
	writeRepoFixtures(t, base, "github", []ProjectBranch{{Org: "acme", RepoSlug: "svc", MainBranch: testBranchMain}}, 100)

	// Without the totals there is no PDF, but the CSV does not depend on them.
	if err := WriteFullScanReports(base); err == nil {
		t.Error("a missing GlobalReport.json should be reported")
	}
	if pdfs, _ := filepath.Glob(filepath.Join(base, "*.pdf")); len(pdfs) != 0 {
		t.Errorf("a failed report should leave no file behind, got %v", pdfs)
	}

	info, _ := json.Marshal(Globalinfo{Organization: "acme", TotalLinesOfCode: "100", NumberRepos: 1, ScanDate: "2026-12-29"})
	if err := os.WriteFile(filepath.Join(base, "GlobalReport.json"), info, 0644); err != nil {
		t.Fatal(err)
	}
	if err := WriteFullScanReports(base); err != nil {
		t.Fatalf("WriteFullScanReports: %v", err)
	}
	for name, start := range map[string]string{"GoLC_acme_2026-12-29_full-scan.pdf": "%PDF-", "GoLC_acme_2026-12-29_full-scan_repositories.csv": "#,Organization,"} {
		content, err := os.ReadFile(filepath.Join(base, name))
		if err != nil || !strings.HasPrefix(string(content), start) {
			t.Errorf("%s starts with %.20q, %v; want %q", name, content, err, start)
		}
	}
}

// The saved reports count what the scan's own total counts: JSON and YAML are left out.
func TestFullScanReportsLeaveTheDefaultLanguagesOut(t *testing.T) {
	base := t.TempDir()
	writeRepoFixture(t, base, "github", ProjectBranch{Org: "acme", RepoSlug: "svc", MainBranch: testBranchMain}, 1000,
		[]LanguageShare{{Language: "Go", CodeLines: 700}, {Language: "JSON", CodeLines: 200}, {Language: "YAML", CodeLines: 100}})
	info, _ := json.Marshal(Globalinfo{Organization: "acme", TotalLinesOfCode: "700", NumberRepos: 1,
		ExcludedLanguages: DefaultLanguageExclusion().Languages()})
	if err := os.WriteFile(filepath.Join(base, "GlobalReport.json"), info, 0644); err != nil {
		t.Fatal(err)
	}
	if err := WriteFullScanReports(base); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(base, ReportFileName(RepositoryCSVFile, base, FullScan)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "acme,,svc,main,2000,3,4,700,Go,700,,") {
		t.Errorf("the CSV should count Go alone, 700 lines:\n%s", content)
	}
}
