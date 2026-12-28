package utils

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// LineCounts is what a set of files adds up to.
type LineCounts struct {
	Files      int `json:"Files"`
	Lines      int `json:"Lines"`
	BlankLines int `json:"BlankLines"`
	Comments   int `json:"Comments"`
	CodeLines  int `json:"CodeLines"`
}

func (c *LineCounts) add(o LineCounts) {
	c.Files += o.Files
	c.Lines += o.Lines
	c.BlankLines += o.BlankLines
	c.Comments += o.Comments
	c.CodeLines += o.CodeLines
}

// RepoFile is one file of a repository's by-file result.
type RepoFile struct {
	// File is the path from the repository's root, with forward slashes.
	File       string `json:"File"`
	Language   string `json:"Language"`
	Lines      int    `json:"Lines"`
	BlankLines int    `json:"BlankLines"`
	Comments   int    `json:"Comments"`
	CodeLines  int    `json:"CodeLines"`
}

func (f RepoFile) counts() LineCounts {
	return LineCounts{Files: 1, Lines: f.Lines, BlankLines: f.BlankLines, Comments: f.Comments, CodeLines: f.CodeLines}
}

// FolderCut is what one repository leaves out by folder: the folders, and what the files
// inside them add up to, by language.
//
// The sums are saved with the folders because the by-file results they come from can hold
// hundreds of thousands of files, and every total on the results page needs them. A
// result file never changes once written, and a new scan clears the selection, so they
// cannot go stale.
type FolderCut struct {
	// Folders are paths from the repository's root, sorted, none inside another.
	Folders   []string              `json:"Folders"`
	Languages map[string]LineCounts `json:"Languages"`
}

// Total adds up everything the folders hold, whatever the language.
func (c FolderCut) Total() LineCounts {
	var total LineCounts
	for _, counts := range c.Languages {
		total.add(counts)
	}
	return total
}

// CodeLines is how many code lines a language has inside the folders left out.
func (c FolderCut) CodeLines(language string) int {
	return c.Languages[language].CodeLines
}

// CountedCodeLines is how many code lines the folders take away from the total: those of
// the languages that would otherwise count.
func (c FolderCut) CountedCodeLines(excluded LanguageExclusion) int {
	total := 0
	for lang, counts := range c.Languages {
		if !excluded.Excludes(lang) {
			total += counts.CodeLines
		}
	}
	return total
}

// Holds reports whether a file or folder is left out: it is one of the folders or inside
// one.
func (c FolderCut) Holds(p string) bool {
	for _, folder := range c.Folders {
		if insideFolder(p, folder) {
			return true
		}
	}
	return false
}

func insideFolder(p, folder string) bool {
	return p == folder || strings.HasPrefix(p, folder+"/")
}

// ErrUnknownFolder is returned for a folder no counted file is in.
var ErrUnknownFolder = errors.New("folder not found")

// NewFolderCut works out what leaving the given folders out of a repository removes. A
// folder inside another of the list is dropped, since the outer one already covers it.
func NewFolderCut(files []RepoFile, folders []string) (FolderCut, error) {
	cut := FolderCut{Folders: outermostFolders(folders), Languages: map[string]LineCounts{}}
	found := make(map[string]bool, len(cut.Folders))
	for _, file := range files {
		for _, folder := range cut.Folders {
			if !strings.HasPrefix(file.File, folder+"/") {
				continue
			}
			if file.Language == "" {
				return FolderCut{}, errors.New("this scan did not record each file's language, so folders cannot be left out - run the scan again")
			}
			found[folder] = true
			counts := cut.Languages[file.Language]
			counts.add(file.counts())
			cut.Languages[file.Language] = counts
			break
		}
	}
	for _, folder := range cut.Folders {
		if !found[folder] {
			return FolderCut{}, fmt.Errorf("%w: %s", ErrUnknownFolder, folder)
		}
	}
	return cut, nil
}

// outermostFolders cleans and sorts folder paths, dropping empty ones, repeats and any
// folder inside another of the list.
func outermostFolders(folders []string) []string {
	cleaned := make([]string, 0, len(folders))
	for _, folder := range folders {
		if name := strings.Trim(path.Clean("/"+folder), "/"); name != "" {
			cleaned = append(cleaned, name)
		}
	}
	// Shortest first, so a folder is always looked at after any folder that holds it.
	sort.Slice(cleaned, func(i, j int) bool { return len(cleaned[i]) < len(cleaned[j]) })
	kept := FolderCut{Folders: []string{}}
	for _, folder := range cleaned {
		if !kept.Holds(folder) {
			kept.Folders = append(kept.Folders, folder)
		}
	}
	sort.Strings(kept.Folders)
	return kept.Folders
}

// Folders returns what the scoped repository leaves out by folder - see ForRepo.
func (e LanguageExclusion) Folders() FolderCut {
	return e.folders
}

// FolderCuts returns every repository's folder selection. The map is a copy.
func (e LanguageExclusion) FolderCuts() map[string]FolderCut {
	out := make(map[string]FolderCut, len(e.perRepoFolders))
	for key, cut := range e.perRepoFolders {
		out[key] = cut
	}
	return out
}

// WithFolderCuts returns the selection with the repositories' folder selections replaced.
// Repositories leaving no folder out are dropped.
func (e LanguageExclusion) WithFolderCuts(byRepo map[string]FolderCut) LanguageExclusion {
	e.perRepoFolders = make(map[string]FolderCut, len(byRepo))
	for key, cut := range byRepo {
		if len(cut.Folders) > 0 {
			e.perRepoFolders[key] = cut
		}
	}
	e.folders = FolderCut{}
	return e
}

// HasFolderCuts reports whether any repository leaves folders out.
func (e LanguageExclusion) HasFolderCuts() bool {
	return len(e.perRepoFolders) > 0
}

// folderNote is the sentence saying how many folders are left out, or "".
func (e LanguageExclusion) folderNote() string {
	folders := 0
	for _, cut := range e.perRepoFolders {
		folders += len(cut.Folders)
	}
	switch {
	case folders == 0:
		return ""
	case folders == 1:
		return " 1 folder is left out of 1 repository."
	case len(e.perRepoFolders) == 1:
		return fmt.Sprintf(" %d folders are left out of 1 repository.", folders)
	default:
		return fmt.Sprintf(" %d folders are left out of %d repositories.", folders, len(e.perRepoFolders))
	}
}

// repoFoldersReport is the on-disk envelope persisted to
// Results/config/excluded_repo_folders.json.
type repoFoldersReport struct {
	Repositories map[string]FolderCut `json:"Repositories"`
}

// RepoFoldersPath returns the canonical location of the folder selections for a given
// base Results directory.
func RepoFoldersPath(baseResultsDir string) string {
	return filepath.Join(baseResultsDir, "config", "excluded_repo_folders.json")
}

// SaveFolderCuts writes every repository's folder selection.
func SaveFolderCuts(baseResultsDir string, e LanguageExclusion) error {
	p := RepoFoldersPath(baseResultsDir)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(repoFoldersReport{Repositories: e.FolderCuts()}, "", "    ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0644)
}

// loadFolderCuts reads the folder selections; a missing or unreadable file means no
// repository leaves a folder out.
func loadFolderCuts(baseResultsDir string) map[string]FolderCut {
	data, err := os.ReadFile(RepoFoldersPath(baseResultsDir))
	if err != nil {
		return nil
	}
	var rep repoFoldersReport
	if err := json.Unmarshal(data, &rep); err != nil {
		return nil
	}
	return rep.Repositories
}
