package goloc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/SonarSource-Demos/sonar-golc/assets"
	"github.com/SonarSource-Demos/sonar-golc/pkg/scanner"
	"github.com/SonarSource-Demos/sonar-golc/pkg/utils"
)

// The result files are named OutputName plus the directory's name, unless Name says
// otherwise - which the File platform relies on to keep two same-named directories from
// writing the same files.
func TestNewGClocReportName(t *testing.T) {
	dir := t.TempDir()

	tests := []struct {
		name string
		want string
	}{
		{"", "Result_" + filepath.Base(dir)},
		{"team_app", "Result_team_app"},
	}
	for _, tc := range tests {
		gc, err := NewGCloc(Params{Path: dir, Name: tc.name, OutputName: "Result_"}, assets.Languages)
		if err != nil {
			t.Fatalf("NewGCloc: %v", err)
		}
		if gc.Params.OutputName != tc.want {
			t.Errorf("Name %q: OutputName = %q, want %q", tc.name, gc.Params.OutputName, tc.want)
		}
	}
}

// The by-file result names each file by its whole path inside the scanned directory, with
// the language it was counted under: the results page builds its folders from both.
func TestByFileResultHasFullPathsAndLanguages(t *testing.T) {
	src, out := t.TempDir(), t.TempDir()
	deep := filepath.Join(src, "a", "b", "c", "d")
	if err := os.MkdirAll(deep, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(out, "byfile-report"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deep, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gc, err := NewGCloc(Params{Path: src, Name: "app", OutputName: "Result_", OutputPath: out,
		ByFile: true, Order: "DESC", ReportFormats: []string{"json"}}, assets.Languages)
	if err != nil {
		t.Fatal(err)
	}
	if err := gc.Run(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(out, "byfile-report", "Result_app_byfile.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report struct{ Results []utils.RepoFile }
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Results) != 1 || report.Results[0].File != "a/b/c/d/main.go" || report.Results[0].Language != "Go" {
		t.Errorf("Results = %+v, want a/b/c/d/main.go in Go", report.Results)
	}
	// The JSON is all a scan writes for a repository's files.
	if files, err := filepath.Glob(filepath.Join(out, "byfile-report", "*")); err != nil || len(files) != 1 {
		t.Errorf("byfile-report holds %v, %v; want the JSON alone", files, err)
	}
}

func TestMakePathsRelative(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "work", "repo")
	outside := filepath.Join(string(filepath.Separator), "elsewhere", "x.go")
	files := []scanner.FileResult{
		{Path: filepath.Join(root, "src", "x.go")},
		{Path: filepath.Join(root, "..config", "y.go")}, // a folder name, not the parent
		{Path: root}, // a single file was scanned
		{Path: outside},
	}
	makePathsRelative(files, root)
	for i, want := range []string{"src/x.go", "..config/y.go", "repo", filepath.ToSlash(outside)} {
		if files[i].Path != want {
			t.Errorf("path %d = %q, want %q", i, files[i].Path, want)
		}
	}
}
