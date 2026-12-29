package analyzer

import (
	"path/filepath"
	"testing"
)

func TestFolderSegmentContainsKeyword(t *testing.T) {
	tests := []struct {
		segment string
		kw      string
		want    bool
	}{
		// Exact match
		{"test", "test", true},
		{"vendor", "vendor", true},
		// Delimiter-split matches
		{"integration-test", "test", true},
		{"test-helpers", "test", true},
		{"my_test_suite", "test", true},
		{"my.test.helpers", "test", true},
		// Multiple delimiters
		{"my.test_helpers", "test", true},
		// Case insensitivity
		{"Integration-Test", "test", true},
		{"TEST", "test", true},
		// Prefix substring — must NOT match
		{"protest", "test", false},
		{"testing", "test", false},
		// Suffix substring — must NOT match
		{"latest", "test", false},
		{"contest", "test", false},
		// Unrelated segments
		{"src", "test", false},
		{"main", "vendor", false},
		// Generated keyword
		{"generated-client", "generated", true},
		{"generated_code", "generated", true},
		{"ungenerated", "generated", false},

		// camelCase is deliberately NOT split. It is tempting, because it would let the
		// existing 'tests' keyword reach .NET's 'Foo.UnitTests' - the '.' split only
		// yields the single token 'unittests'. But the same split would make every
		// segment below match a build-output keyword and silently drop production code,
		// and measured over 2.0M lines of SonarQube ncloc the .NET keywords cost more
		// than they recovered (see the note on PRESET_TEST_KEYWORDS in golc-launcher.go).
		{"Core.UnitTests", "tests", false},
		{"Core.UnitTests", "test", false},
		{"Core.Tests", "tests", true},
		{"LatestBuild", "build", false},
		{"BinTree", "bin", false},
		{"OutputFormatter", "out", false},
		// 'Integration.Vsix' is production code in a .NET solution, and the '.' split
		// means the shipped 'integration' keyword does reach it. Asserted so the cost is
		// visible in the test suite rather than discovered in a customer's numbers.
		{"Integration.Vsix", "integration", true},
	}

	for _, tc := range tests {
		got := folderSegmentContainsKeyword(tc.segment, tc.kw)
		if got != tc.want {
			t.Errorf("folderSegmentContainsKeyword(%q, %q) = %v, want %v", tc.segment, tc.kw, got, tc.want)
		}
	}
}

func TestCanAdd_FolderKeywords(t *testing.T) {
	extensions := map[string]string{".go": "Go"}
	a := NewAnalyzer(
		"/repo",
		nil,
		nil,
		nil,
		extensions,
		[]string{"test", "vendor"},
		nil,
	)

	tests := []struct {
		path string
		want bool
	}{
		// Keyword matches at any depth
		{filepath.Join("/repo", "test", "foo.go"), false},
		{filepath.Join("/repo", "src", "integration-test", "foo.go"), false},
		{filepath.Join("/repo", "src", "test_helpers", "foo.go"), false},
		{filepath.Join("/repo", "vendor", "lib", "foo.go"), false},
		// Non-matching paths
		{filepath.Join("/repo", "src", "main.go"), true},
		{filepath.Join("/repo", "protest", "foo.go"), true}, // substring, not whole word
		{filepath.Join("/repo", "latest", "foo.go"), true},  // substring, not whole word
	}

	for _, tc := range tests {
		got := a.canAdd(tc.path, ".go")
		if got != tc.want {
			t.Errorf("canAdd(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestCanAdd_FileNamePatterns(t *testing.T) {
	extensions := map[string]string{".go": "Go", ".js": "JavaScript"}
	a := NewAnalyzer(
		"/repo",
		nil,
		nil,
		nil,
		extensions,
		nil,
		[]string{"*_test.go", "*.min.js"},
	)

	tests := []struct {
		path string
		ext  string
		want bool
	}{
		{filepath.Join("/repo", "src", "foo_test.go"), ".go", false},
		{filepath.Join("/repo", "src", "bundle.min.js"), ".js", false},
		{filepath.Join("/repo", "src", "main.go"), ".go", true},
		{filepath.Join("/repo", "src", "app.js"), ".js", true},
	}

	for _, tc := range tests {
		got := a.canAdd(tc.path, tc.ext)
		if got != tc.want {
			t.Errorf("canAdd(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

// The generated-code patterns the UI ships by default. GoLC has no build model, so a
// generator's output is recognised by name or not at all; these are the conventions that
// only a generator produces, so a hand-written file cannot collide with them.
func TestCanAdd_GeneratedCodeDefaultPatterns(t *testing.T) {
	extensions := map[string]string{
		".cs": "C#", ".vb": "VB.NET", ".go": "Go", ".py": "Python", ".cc": "C++", ".h": "C",
	}
	a := NewAnalyzer(
		"/repo",
		nil,
		nil,
		nil,
		extensions,
		nil,
		[]string{"*.Designer.*", "*.g.cs", "*.generated.*", "*.pb.go", "*_pb2.py", "*.pb.cc", "*.pb.h"},
	)

	tests := []struct {
		name string
		path string
		ext  string
		want bool
	}{
		{"resx designer", filepath.Join("/repo", "src", "Resources.Designer.cs"), ".cs", false},
		{"VB designer", filepath.Join("/repo", "src", "Settings.Designer.vb"), ".vb", false},
		{"XAML codegen", filepath.Join("/repo", "src", "MainWindow.g.cs"), ".cs", false},
		{"generated convention", filepath.Join("/repo", "src", "Client.generated.cs"), ".cs", false},
		{"protobuf Go", filepath.Join("/repo", "api", "service.pb.go"), ".go", false},
		{"protobuf Python", filepath.Join("/repo", "api", "service_pb2.py"), ".py", false},
		{"protobuf C++ source", filepath.Join("/repo", "api", "service.pb.cc"), ".cc", false},
		{"protobuf C++ header", filepath.Join("/repo", "api", "service.pb.h"), ".h", false},

		// Hand-written files that must survive. "Designer" and "generator" as ordinary
		// words, and a Go file whose name merely ends in "pb".
		{"a class about designers", filepath.Join("/repo", "src", "DesignerService.cs"), ".cs", true},
		{"a class about generation", filepath.Join("/repo", "src", "CodeGenerator.cs"), ".cs", true},
		{"not a protobuf output", filepath.Join("/repo", "src", "pb.go"), ".go", true},
		{"ordinary source", filepath.Join("/repo", "src", "Program.cs"), ".cs", true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := a.canAdd(tc.path, tc.ext); got != tc.want {
				t.Errorf("canAdd(%q) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}

// Docker file variants carry no Docker suffix of their own, so they are matched by name.
// The cases are the ones measured against SonarQube 2026.5: counted where want is set,
// not counted where it is empty.
func TestGetFileExtension_DockerfileVariants(t *testing.T) {
	extensions := map[string]string{
		"Dockerfile": "Docker", "dockerfile": "Docker", ".dockerfile": "Docker",
		"Containerfile": "Docker", "containerfile": "Docker", ".containerfile": "Docker",
		".yaml": "YAML",
	}
	a := NewAnalyzer("/repo", nil, nil, nil, extensions, nil, nil)

	tests := []struct {
		name string
		want string
	}{
		{"Dockerfile", "Dockerfile"},
		{"Dockerfile.prod", "Dockerfile"},
		{"Dockerfile.prod.bak", "Dockerfile"},
		{"Dockerfile.", "Dockerfile"},
		{"Dockerfile-dev", "Dockerfile"},
		{"Dockerfile_dev", "Dockerfile"},
		{"dockerfile.dev", "dockerfile"},
		{"Containerfile", "Containerfile"},
		{"Containerfile.prod", "Containerfile"},
		{"containerfile.ci", "containerfile"},
		{"app.dockerfile", ".dockerfile"},
		{"app.containerfile", ".containerfile"},
		// An extension another language claims keeps the file in that language.
		{"Dockerfile.yaml", ".yaml"},
		// Not Docker files: the name must start the file name, with its exact case, and be
		// followed by a separator.
		{"MyDockerfile", "MyDockerfile"},
		{"DOCKERFILE", "DOCKERFILE"},
		{"Dockerfiles", "Dockerfiles"},
		{"api.Dockerfile.j2", ".j2"},
	}

	for _, tc := range tests {
		got := a.getFileExtension(filepath.Join("/repo", "svc", tc.name))
		if got != tc.want {
			t.Errorf("getFileExtension(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// SonarQube analyses Foo.PY, c.PGSQL and b.JCL like their lower-case spellings, so suffixes
// are matched regardless of case - in the language table and in the user's include and
// exclude lists alike. Exact file names keep their case: DOCKERFILE is not a Docker file.
func TestExtensionsMatchRegardlessOfCase(t *testing.T) {
	extensions := map[string]string{".py": "Python", ".R": "R", "Dockerfile": "Docker", ".dockerfile": "Docker"}
	a := NewAnalyzer("/repo", nil, nil, nil, extensions, nil, nil)

	tests := []struct {
		name string
		want string
	}{
		{"main.py", ".py"},
		{"Main.PY", ".py"},
		{"script.r", ".r"},
		{"script.R", ".r"},
		{"app.Dockerfile", ".dockerfile"},
		{"Dockerfile", "Dockerfile"},
		{"DOCKERFILE", "DOCKERFILE"},
	}
	for _, tc := range tests {
		path := filepath.Join("/repo", tc.name)
		got := a.getFileExtension(path)
		if got != tc.want {
			t.Errorf("getFileExtension(%q) = %q, want %q", tc.name, got, tc.want)
		}
		_, counted := a.SupportedExtensions[got]
		if wantCounted := tc.name != "DOCKERFILE"; counted != wantCounted {
			t.Errorf("%q: counted = %v, want %v", tc.name, counted, wantCounted)
		}
	}
}

func TestExtensionFiltersMatchRegardlessOfCase(t *testing.T) {
	extensions := map[string]string{".js": "JavaScript", ".go": "Go"}

	excluding := NewAnalyzer("/repo", nil, map[string]bool{".JS": true}, nil, extensions, nil, nil)
	if excluding.canAdd(filepath.Join("/repo", "app.js"), ".js") {
		t.Error("an exclusion of .JS should exclude app.js")
	}
	if excluding.canAdd(filepath.Join("/repo", "APP.JS"), ".js") {
		t.Error("an exclusion of .JS should exclude APP.JS")
	}

	including := NewAnalyzer("/repo", nil, nil, map[string]bool{".Go": true}, extensions, nil, nil)
	if !including.canAdd(filepath.Join("/repo", "MAIN.GO"), ".go") {
		t.Error("an inclusion of .Go should include MAIN.GO")
	}
	if including.canAdd(filepath.Join("/repo", "app.js"), ".js") {
		t.Error("an inclusion of .Go alone should leave app.js out")
	}
}

// sonar.groovy.file.patterns is *Jenkinsfile. The cases are the ones measured against
// SonarQube 2026.5: the * does not cross a dot and the name keeps its case.
func TestGetFileExtension_JenkinsfileVariants(t *testing.T) {
	extensions := map[string]string{".groovy": "Groovy", "Jenkinsfile": "Groovy"}
	a := NewAnalyzer("/repo", nil, nil, nil, extensions, nil, nil)

	counted := []string{"Jenkinsfile", "myJenkinsfile", "my-Jenkinsfile", "my_Jenkinsfile"}
	notCounted := []string{
		"build.Jenkinsfile", "a.b.Jenkinsfile", "Jenkinsfile.prod", "Jenkinsfile-dev",
		"Jenkinsfile_dev", "jenkinsfile", "JENKINSFILE", "myjenkinsfile",
	}

	for _, name := range counted {
		if got := a.getFileExtension(filepath.Join("/repo", "ci", name)); got != "Jenkinsfile" {
			t.Errorf("getFileExtension(%q) = %q, want Jenkinsfile", name, got)
		}
	}
	for _, name := range notCounted {
		got := a.getFileExtension(filepath.Join("/repo", "ci", name))
		if _, ok := extensions[got]; ok {
			t.Errorf("getFileExtension(%q) = %q, which counts as Groovy; SonarQube does not count it", name, got)
		}
	}
}

// Files that hold none of the code their extension stands for are left out of the scan.
func TestMatchingFilesLeavesOutFilesWithoutCode(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "copybook.inc", "01 X PIC X.\n")
	writeFile(t, dir, "Motor.cls", "VERSION 1.0 CLASS\nBEGIN\nEND\n")
	want := writeFile(t, dir, "Account.cls", "public class Account {}\n")

	files, err := NewAnalyzer(dir, nil, nil, nil, map[string]string{".inc": "PHP", ".cls": "Apex"}, nil, nil).MatchingFiles()
	if err != nil {
		t.Fatalf("MatchingFiles: %v", err)
	}
	if len(files) != 1 || files[0].FilePath != want || files[0].Language != "Apex" {
		t.Errorf("got %+v, want only %s as Apex", files, want)
	}
}
