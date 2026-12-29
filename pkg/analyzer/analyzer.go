package analyzer

import (
	"io/fs"
	"path/filepath"
	"strings"
)

type Analyzer struct {
	SupportedExtensions   map[string]string
	path                  string
	excludePaths          []string
	excludeExtensions     map[string]bool
	includeExtensions     map[string]bool
	excludeFolderKeywords []string
	excludeFilePatterns   []string
}

type FileMetadata struct {
	FilePath  string
	Extension string
	Language  string
}

func NewAnalyzer(
	path string,
	excludePaths []string,
	excludeExtensions map[string]bool,
	includeExtensions map[string]bool,
	extensions map[string]string,
	excludeFolderKeywords []string,
	excludeFilePatterns []string,
) *Analyzer {
	return &Analyzer{
		SupportedExtensions:   NormalizeExtensions(extensions),
		path:                  path,
		excludePaths:          excludePaths,
		excludeExtensions:     NormalizeExtensions(excludeExtensions),
		includeExtensions:     NormalizeExtensions(includeExtensions),
		excludeFolderKeywords: excludeFolderKeywords,
		excludeFilePatterns:   excludeFilePatterns,
	}
}

func (a *Analyzer) MatchingFiles() ([]FileMetadata, error) {
	var files []FileMetadata

	err := filepath.Walk(a.path, func(path string, info fs.FileInfo, err error) error {
		if err != nil {
			return err
		}

		if info.IsDir() {
			return nil
		}

		fileExtension := a.getFileExtension(path)
		language := a.SupportedExtensions[fileExtension]
		if a.canAdd(path, fileExtension) && !holdsNoCode(path, language) {
			fm := FileMetadata{
				FilePath:  path,
				Extension: fileExtension,
				// YAML and JSON are refined to their IaC dialect where the content says
				// so, because SonarQube counts those by default and plain YAML/JSON not
				// at all. Any other language is returned unchanged, unopened.
				Language: RefineLanguage(a.path, path, language),
			}
			files = append(files, fm)
		}

		return nil
	})

	return files, err
}

// ExtensionKey returns the form in which an extension is looked up. SonarQube matches file
// suffixes regardless of case - Foo.PY, c.PGSQL and b.JCL are all analysed - so a suffix
// is compared in lower case. An exact file name such as Dockerfile or Jenkinsfile is kept
// as it is: SonarQube matches those with their case, and does not count DOCKERFILE.
func ExtensionKey(extension string) string {
	if strings.HasPrefix(extension, ".") {
		return strings.ToLower(extension)
	}

	return extension
}

// NormalizeExtensions rewrites the keys of an extension map with ExtensionKey, so a
// lookup by a file's extension finds them whatever their case.
func NormalizeExtensions[V any](extensions map[string]V) map[string]V {
	if extensions == nil {
		return nil
	}

	normalized := make(map[string]V, len(extensions))
	for extension, value := range extensions {
		normalized[ExtensionKey(extension)] = value
	}

	return normalized
}

// dockerfileNames are the exact file names SonarQube's Docker analysis recognises. The
// match is case-sensitive: DOCKERFILE is not one of them.
var dockerfileNames = []string{"Dockerfile", "dockerfile", "Containerfile", "containerfile"}

func (a *Analyzer) getFileExtension(path string) string {
	base := filepath.Base(path)
	extension := ExtensionKey(filepath.Ext(path))

	// A variant such as Dockerfile.prod has an extension of its own (".prod"), so it is
	// treated as the Docker file it is - unless that extension already belongs to another
	// language, which then keeps it.
	if _, known := a.SupportedExtensions[extension]; !known {
		if name, ok := dockerfileVariant(base); ok {
			return name
		}
	}

	if extension == "" {
		if jenkinsfileVariant(base) {
			return jenkinsfileName
		}
		extension = base
	}

	return extension
}

// jenkinsfileName is the name sonar.groovy.file.patterns (*Jenkinsfile) is built on.
const jenkinsfileName = "Jenkinsfile"

// jenkinsfileVariant reports whether an extensionless base name ends in Jenkinsfile.
// Measured against SonarQube: myJenkinsfile, my-Jenkinsfile and my_Jenkinsfile count as
// Groovy, while build.Jenkinsfile, Jenkinsfile.prod, jenkinsfile and JENKINSFILE do not -
// the * in the pattern does not cross a dot, and the name keeps its case.
func jenkinsfileVariant(base string) bool {
	return strings.HasSuffix(base, jenkinsfileName)
}

// dockerfileVariant reports whether base is a Docker file name followed by nothing or by
// a ".", "-" or "_" and anything, returning the name it starts with. Measured against
// SonarQube: Dockerfile.prod, Dockerfile-dev, Dockerfile_dev and Containerfile.ci all
// count towards ncloc, while MyDockerfile and DOCKERFILE do not.
func dockerfileVariant(base string) (string, bool) {
	for _, name := range dockerfileNames {
		rest, found := strings.CutPrefix(base, name)
		if found && (rest == "" || strings.ContainsRune(".-_", rune(rest[0]))) {
			return name, true
		}
	}

	return "", false
}

func (a *Analyzer) canAdd(path string, extension string) bool {
	// Exact prefix-based path exclusion (legacy behaviour, still supported)
	for _, pathToExclude := range a.excludePaths {
		if strings.HasPrefix(path, pathToExclude) {
			return false
		}
	}

	// Folder keyword exclusion: delimiter-aware word match on every folder segment at any depth
	if len(a.excludeFolderKeywords) > 0 {
		rel := strings.TrimPrefix(path, a.path+string(filepath.Separator))
		dir := filepath.Dir(rel)
		if dir != "." {
			for _, segment := range strings.Split(dir, string(filepath.Separator)) {
				for _, kw := range a.excludeFolderKeywords {
					if folderSegmentContainsKeyword(segment, kw) {
						return false
					}
				}
			}
		}
	}

	// File name pattern exclusion: standard * wildcard matched against the base name only
	if len(a.excludeFilePatterns) > 0 {
		base := filepath.Base(path)
		for _, pattern := range a.excludeFilePatterns {
			if matched, _ := filepath.Match(pattern, base); matched {
				return false
			}
		}
	}

	// Resolve the extension rules first. They are pure string work, whereas the minified
	// check below opens and samples the file, so a .js the caller has already excluded by
	// extension should never be read at all.
	if len(a.includeExtensions) > 0 {
		if _, ok := a.includeExtensions[a.getFileExtension(path)]; !ok {
			return false
		}
	} else if _, ok := a.excludeExtensions[a.getFileExtension(path)]; ok {
		return false
	} else if _, ok := a.SupportedExtensions[extension]; !ok {
		return false
	}

	// Minified JavaScript and CSS never reach SonarQube's ncloc, so counting them would
	// over-estimate - a single committed bundle can be tens of thousands of lines. The
	// test is SonarJS's own, name and average line length both; see minified.go.
	return !looksMinified(path)
}

// folderSegmentContainsKeyword returns true if kw is a whole word within segment.
// Words are delimited by -, _ and . so "test" matches "integration-test" and
// "test_helpers" but not "protest" or "latest".
func folderSegmentContainsKeyword(segment, kw string) bool {
	kw = strings.ToLower(kw)
	segment = strings.ToLower(segment)
	if segment == kw {
		return true
	}
	for _, token := range strings.FieldsFunc(segment, func(r rune) bool {
		return r == '-' || r == '_' || r == '.'
	}) {
		if token == kw {
			return true
		}
	}
	return false
}
