package scanner

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/SonarSource-Demos/sonar-golc/assets"
	"github.com/SonarSource-Demos/sonar-golc/pkg/analyzer"
)

// Languages SonarQube groups must add up under one name, while each file is still scanned
// with its own comment syntax: "//" is a comment in Scss but not in CSS.
func TestSummaryGroupsLanguagesAsSonarQubeDoes(t *testing.T) {
	dir := t.TempDir()
	var files []analyzer.FileMetadata
	for _, f := range []struct{ name, language, content string }{
		{"a.css", "CSS", "/* c */\na {\n  color: red;\n}\n"},
		{"b.scss", "Scss", "// c\na {\n  color: red;\n}\n"},
		{"c.twig", "Twig", "{# c #}\n<p>x</p>\n"},
		{"d.go", "Go", "// c\npackage d\n"},
	} {
		path := filepath.Join(dir, f.name)
		if err := os.WriteFile(path, []byte(f.content), 0o644); err != nil {
			t.Fatalf("setup: %v", err)
		}
		files = append(files, analyzer.FileMetadata{FilePath: path, Language: f.language})
	}

	sc := NewScanner(assets.Languages)
	results, err := sc.Scan(files)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	summary := sc.Summary(results)

	want := map[string]struct{ files, code, comments int }{
		"CSS":  {2, 6, 2},
		"HTML": {1, 1, 1},
		"Go":   {1, 1, 1},
	}
	if len(summary.Languages) != len(want) {
		t.Errorf("got %d languages, want %d", len(summary.Languages), len(want))
	}
	for name, w := range want {
		got, ok := summary.Languages[name]
		if !ok {
			t.Errorf("%q is missing from the summary", name)
			continue
		}
		if summary.FilesByLanguage[name] != w.files || got.CodeLines != w.code || got.Comments != w.comments {
			t.Errorf("%q has %d files, %d code, %d comments; want %+v",
				name, summary.FilesByLanguage[name], got.CodeLines, got.Comments, w)
		}
	}
	if summary.TotalCodeLines != 8 {
		t.Errorf("total is %d lines of code, want 8", summary.TotalCodeLines)
	}
}
