package utils

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var folderFiles = []RepoFile{
	{File: "sql/other/a.sql", Language: "PL/SQL", Lines: 120, BlankLines: 10, Comments: 10, CodeLines: 100},
	{File: "sql/other/deep/b.sql", Language: "PL/SQL", Lines: 60, CodeLines: 60},
	{File: "sql/core/c.sql", Language: "PL/SQL", Lines: 40, CodeLines: 40},
	{File: "sql-tools/run.py", Language: "Python", Lines: 30, CodeLines: 30},
	{File: "sql/other/conf.json", Language: "JSON", Lines: 500, CodeLines: 500},
	{File: "README.md", Language: "Markdown", Lines: 5},
}

func TestNewFolderCut(t *testing.T) {
	cut, err := NewFolderCut(folderFiles, []string{"/sql/other/", "sql/other/deep", "sql/other"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"sql/other"}; !reflect.DeepEqual(cut.Folders, want) {
		t.Errorf("Folders = %v, want %v", cut.Folders, want)
	}
	if want := (LineCounts{Files: 3, Lines: 680, BlankLines: 10, Comments: 10, CodeLines: 660}); cut.Total() != want {
		t.Errorf("Total() = %+v, want %+v", cut.Total(), want)
	}
	if got := cut.CountedCodeLines(DefaultLanguageExclusion()); got != 160 {
		t.Errorf("CountedCodeLines() = %d, want 160: JSON does not count", got)
	}

	// A folder whose name only starts the same is another folder.
	cut, err = NewFolderCut(folderFiles, []string{"sql"})
	if err != nil {
		t.Fatal(err)
	}
	if cut.CodeLines("Python") != 0 || cut.Holds("sql-tools") || !cut.Holds("sql/core") {
		t.Errorf("leaving out sql should not touch sql-tools: %+v", cut)
	}
}

func TestNewFolderCutRefusals(t *testing.T) {
	for _, folder := range []string{"nope", "README.md", "../sql/nope"} {
		if _, err := NewFolderCut(folderFiles, []string{folder}); !errors.Is(err, ErrUnknownFolder) {
			t.Errorf("%s: err = %v, want ErrUnknownFolder", folder, err)
		}
	}
	// Subtracting lines of an unknown language would leave the language totals wrong.
	if _, err := NewFolderCut([]RepoFile{{File: "a/b.go", CodeLines: 1}}, []string{"a"}); err == nil {
		t.Error("files without a language should be refused")
	}
}

func TestFolderCutsTravelWithTheSelection(t *testing.T) {
	dir := t.TempDir()
	cut, err := NewFolderCut(folderFiles, []string{"sql/other"})
	if err != nil {
		t.Fatal(err)
	}
	plain := DefaultLanguageExclusion()
	selection := plain.WithFolderCuts(map[string]FolderCut{"k": cut, "none": {}})

	if selection.IsDefault() || selection.Matches(plain.Languages()) || selection.Fingerprint() == plain.Fingerprint() {
		t.Error("a selection leaving a folder out should not pass for the default one")
	}
	if len(selection.FolderCuts()) != 1 {
		t.Error("a repository leaving nothing out should be dropped")
	}
	if len(selection.ForRepo("k").Folders().Folders) != 1 || len(selection.ForRepo("other").Folders().Folders) != 0 {
		t.Error("ForRepo should scope the folders to their repository")
	}
	if !strings.Contains(selection.Note(), "1 folder is left out of 1 repository.") {
		t.Errorf("Note() = %q", selection.Note())
	}
	if !selection.WithoutRepos(DeselectionSet{"k": true}).IsDefault() {
		t.Error("a deselected repository's folders should not count as a change")
	}

	if err := SaveFolderCuts(dir, selection); err != nil {
		t.Fatal(err)
	}
	if got := LoadLanguageExclusion(dir); !reflect.DeepEqual(got.FolderCuts(), selection.FolderCuts()) {
		t.Errorf("loaded %+v, want %+v", got.FolderCuts(), selection.FolderCuts())
	}
	// A new scan clears it with the languages.
	if err := ClearLanguageExclusion(dir); err != nil {
		t.Fatal(err)
	}
	if LoadLanguageExclusion(dir).HasFolderCuts() {
		t.Error("the folders should be cleared")
	}
	if err := os.WriteFile(RepoFoldersPath(dir), []byte("{"), 0644); err != nil {
		t.Fatal(err)
	}
	if LoadLanguageExclusion(dir).HasFolderCuts() {
		t.Error("an unreadable file should mean nothing is left out")
	}
}

func TestFolderNote(t *testing.T) {
	two := FolderCut{Folders: []string{"a", "b"}}
	for want, cuts := range map[string]map[string]FolderCut{
		"": nil,
		" 2 folders are left out of 1 repository.":   {"k": two},
		" 4 folders are left out of 2 repositories.": {"k": two, "l": two},
	} {
		if got := DefaultLanguageExclusion().WithFolderCuts(cuts).folderNote(); got != want {
			t.Errorf("folderNote() = %q, want %q", got, want)
		}
	}
}

func TestBuildFolderTree(t *testing.T) {
	cut, err := NewFolderCut(folderFiles, []string{"sql/other"})
	if err != nil {
		t.Fatal(err)
	}
	selection := DefaultLanguageExclusion().WithFolderCuts(map[string]FolderCut{"k": cut}).ForRepo("k")
	root := BuildFolderTree("repo", folderFiles, selection)

	if root.CodeLines != 230 || root.Files != 6 || root.LeftCode != 160 || root.LeftFiles != 3 {
		t.Errorf("root = %+v, want 230 lines in 6 files, 160 in 3 of them left out", root)
	}
	if len(root.Folders) != 2 || root.Folders[0].Name != "sql" || root.Folders[1].Name != "sql-tools" {
		t.Fatalf("folders are not largest first: %+v", root.Folders)
	}
	sql := root.Folders[0]
	if sql.Left || sql.LeftCode != 160 || !reflect.DeepEqual(sql.Languages, []string{"PL/SQL"}) {
		t.Errorf("sql = %+v, want it partly left out and mostly PL/SQL", sql)
	}
	other := sql.Folders[0]
	if other.Name != "other" || !other.Left || other.LeftCode != 0 || other.CodeLines != 160 {
		t.Errorf("sql/other = %+v, want it left out with its own lines", other)
	}
	if !reflect.DeepEqual(root.Languages, []string{"PL/SQL", "Python"}) {
		t.Errorf("root languages = %v", root.Languages)
	}
}

func TestReadFileTotals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.json")
	write := func(content string) {
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	// The totals are read whatever is around them, and what follows is not even parsed.
	write(`{"Extra":[1,{"TotalLines":9}],"TotalLines":4,"TotalBlankLines":1,"TotalComments":1,"TotalCodeLines":2,"Results":[oops`)
	got, err := readFileTotals(path)
	if want := (fileTotals{TotalLines: 4, TotalBlankLines: 1, TotalComments: 1, TotalCodeLines: 2}); err != nil || got != want {
		t.Errorf("readFileTotals() = %+v, %v; want %+v", got, err, want)
	}
	for _, bad := range []string{"", "not json", `{"TotalLines":"x"}`, `{"Extra":}`, `[]`, `{"TotalLines":4}`} {
		write(bad)
		if _, err := readFileTotals(path); err == nil {
			t.Errorf("%q should not be readable", bad)
		}
	}
	if _, err := readFileTotals(path + ".missing"); err == nil {
		t.Error("a missing file should be an error")
	}
}

func TestNotCountedReposAreSavedWithTheSummary(t *testing.T) {
	dir := t.TempDir()
	takeDiscoveryRecords() // whatever another test recorded
	if LoadNotCountedRepos(dir) != nil {
		t.Error("no file should mean no names")
	}
	RecordNotCounted(NotCountedEmpty, "acme", "zeta", time.Time{})
	RecordNotCounted(NotCountedArchived, "acme", "Alpha", time.Date(2017, 1, 10, 9, 0, 0, 0, time.UTC))
	PersistScanSummary(dir, NewScanSummary("github", 1, 1, 1, 0, 0), BranchChoice{})

	want := []NotCountedRepo{
		{Org: "acme", Repository: "Alpha", Reason: NotCountedArchived, LastPush: "2017-01-10"},
		{Org: "acme", Repository: "zeta", Reason: NotCountedEmpty},
	}
	if got := LoadNotCountedRepos(dir); !reflect.DeepEqual(got, want) {
		t.Errorf("LoadNotCountedRepos() = %+v, want %+v", got, want)
	}
	// The next scan starts from nothing.
	PersistScanSummary(dir, NewScanSummary("github", 1, 0, 0, 0, 0), BranchChoice{})
	if got := LoadNotCountedRepos(dir); len(got) != 0 {
		t.Errorf("a new scan kept %+v", got)
	}
}

func TestRenderFoldersLeftOutSection(t *testing.T) {
	cut, err := NewFolderCut(folderFiles, []string{"sql/other", "sql-tools"})
	if err != nil {
		t.Fatal(err)
	}
	pdf := newSectionPDF(t)
	excluded := DefaultLanguageExclusion().WithFolderCuts(map[string]FolderCut{"svc": cut, "gone": cut})
	renderFoldersLeftOutSection(pdf, pdf.UnicodeTranslatorFromDescriptor(""), excluded,
		[]RepoTotal{{Key: "svc", Repo: "svc"}, {Key: "plain", Repo: "plain"}}, 15, 180)

	text := pdfSectionText(t, pdf)
	// 190 is what counted: the JSON in sql/other never did. A deselected repository's
	// folders are not listed.
	for _, want := range []string{"Folders Left Out (2)", "sql/other", "sql-tools", "LOC LEFT OUT", "190"} {
		if !strings.Contains(text, want) {
			t.Errorf("section missing %q", want)
		}
	}
	if strings.Contains(text, "plain") {
		t.Error("a repository leaving nothing out should not be listed")
	}
}

func TestRenderFoldersLeftOutSectionLayout(t *testing.T) {
	pdf := newSectionPDF(t)
	tr := pdf.UnicodeTranslatorFromDescriptor("")
	before := pdf.GetY()
	renderFoldersLeftOutSection(pdf, tr, DefaultLanguageExclusion(), []RepoTotal{{Key: "k", Repo: "r"}}, 15, 180)
	if pdf.GetY() != before {
		t.Error("with no folder left out the section should draw nothing")
	}

	cuts := map[string]FolderCut{}
	var repoTotals []RepoTotal
	for i := range 20 {
		key := fmt.Sprintf("repo-%02d", i)
		cuts[key] = FolderCut{Folders: []string{"gen"}}
		repoTotals = append(repoTotals, RepoTotal{Key: key, Repo: key})
	}
	pdf.SetY(250)
	renderFoldersLeftOutSection(pdf, tr, DefaultLanguageExclusion().WithFolderCuts(cuts), repoTotals, 15, 180)
	if text := pdfSectionText(t, pdf); pdf.PageNo() < 2 || strings.Count(text, "LOC LEFT OUT") < 2 {
		t.Error("a list starting near the page bottom should break and repeat its headers")
	}
}

func TestFindRepository(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := FindRepository(dir, "app"); err == nil {
		t.Error("without a scan there is nothing to find")
	}
	inventory := filepath.Join(dir, "config", "analysis_result_github.json")
	if err := os.MkdirAll(filepath.Dir(inventory), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(content string) {
		if err := os.WriteFile(inventory, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"ProjectBranches":[{"Org":"acme","RepoSlug":"app","MainBranch":"main"}]}`)
	if _, branch, err := FindRepository(dir, "acme__app__main"); err != nil || branch.RepoSlug != "app" {
		t.Errorf("FindRepository() = %+v, %v; want app", branch, err)
	}
	if _, _, err := FindRepository(dir, "acme__nope__main"); err == nil {
		t.Error("an unknown key should be an error")
	}
	write("{")
	if _, _, err := FindRepository(dir, "acme__app__main"); err == nil {
		t.Error("a broken inventory should be an error")
	}
}

func TestReadRepoFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.json")
	if _, err := ReadRepoFiles(path); err == nil {
		t.Error("a missing file should be an error")
	}
	for content, wantFiles := range map[string]int{`{"Results":[{"File":"a/b.go","Language":"Go","CodeLines":3}]}`: 1, `{`: -1} {
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		files, err := ReadRepoFiles(path)
		if (err != nil) != (wantFiles < 0) || (err == nil && len(files) != wantFiles) {
			t.Errorf("ReadRepoFiles(%s) = %+v, %v", content, files, err)
		}
	}
}
