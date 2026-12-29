package utils

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// FolderNode is one folder of a repository, with everything inside it added up. Code
// lines are those of the languages that count, so a folder's share and the repository's
// total describe the same lines. JSON names are short because a page can carry tens of
// thousands of these.
type FolderNode struct {
	Name      string `json:"n"`
	CodeLines int    `json:"c"`
	Files     int    `json:"f"`
	// Languages are the largest counted languages, those with at least a tenth of the
	// folder's code lines, two at most.
	Languages []string `json:"l,omitempty"`
	// Left marks a folder that is left out itself; the ones inside it follow from it.
	Left bool `json:"x,omitempty"`
	// LeftCode and LeftFiles are what the folders left out further down hold. The
	// figures above include them.
	LeftCode  int           `json:"xc,omitempty"`
	LeftFiles int           `json:"xf,omitempty"`
	Folders   []*FolderNode `json:"d,omitempty"`

	byLanguage map[string]int
	children   map[string]*FolderNode
}

func newFolderNode(name string) *FolderNode {
	return &FolderNode{Name: name, byLanguage: map[string]int{}, children: map[string]*FolderNode{}}
}

// maxFolderLanguages and minLanguageShare bound FolderNode.Languages.
const (
	maxFolderLanguages = 2
	minLanguageShare   = 0.1
)

// BuildFolderTree arranges a repository's files into folders, largest first. excluded is
// expected to be scoped to the repository with ForRepo: its languages decide which lines
// count, and its folders are marked as left out.
func BuildFolderTree(repository string, files []RepoFile, excluded LanguageExclusion) *FolderNode {
	root := newFolderNode(repository)
	for _, file := range files {
		code := 0
		if !excluded.Excludes(file.Language) {
			code = file.CodeLines
		}
		node := root
		node.count(file.Language, code)
		parts := strings.Split(file.File, "/")
		for _, part := range parts[:len(parts)-1] {
			child, ok := node.children[part]
			if !ok {
				child = newFolderNode(part)
				node.children[part] = child
			}
			node = child
			node.count(file.Language, code)
		}
	}
	root.finish()
	for _, folder := range excluded.Folders().Folders {
		root.leaveOut(strings.Split(folder, "/"))
	}
	return root
}

func (n *FolderNode) count(language string, code int) {
	n.Files++
	n.CodeLines += code
	n.byLanguage[language] += code
}

// finish turns the working maps into the ordered lists the page shows.
func (n *FolderNode) finish() {
	shares := make([]LanguageShare, 0, len(n.byLanguage))
	for lang, code := range n.byLanguage {
		if code > 0 && float64(code) >= minLanguageShare*float64(n.CodeLines) {
			shares = append(shares, LanguageShare{Language: lang, CodeLines: code})
		}
	}
	for _, share := range rankShares(shares, maxFolderLanguages) {
		n.Languages = append(n.Languages, share.Language)
	}
	n.byLanguage = nil

	n.Folders = make([]*FolderNode, 0, len(n.children))
	for _, child := range n.children {
		child.finish()
		n.Folders = append(n.Folders, child)
	}
	n.children = nil
	sort.Slice(n.Folders, func(i, j int) bool {
		a, b := n.Folders[i], n.Folders[j]
		if a.CodeLines != b.CodeLines {
			return a.CodeLines > b.CodeLines
		}
		return a.Name < b.Name
	})
}

// leaveOut marks the folder at the given path and adds what it holds to every folder
// above it, returning that folder.
func (n *FolderNode) leaveOut(parts []string) *FolderNode {
	for _, child := range n.Folders {
		if child.Name != parts[0] {
			continue
		}
		left := child
		if len(parts) > 1 {
			left = child.leaveOut(parts[1:])
		} else {
			child.Left = true
		}
		if left != nil {
			n.LeftCode += left.CodeLines
			n.LeftFiles += left.Files
		}
		return left
	}
	return nil
}

// FindRepository returns the platform and inventory entry of an analyzed repository from
// its key.
func FindRepository(baseResultsDir, key string) (PlatformSpec, ProjectBranch, error) {
	spec, inventory, err := DetectPlatform(baseResultsDir)
	if err != nil {
		return PlatformSpec{}, ProjectBranch{}, err
	}
	var analysis AnalysisResult
	if err := json.Unmarshal(inventory, &analysis); err != nil {
		return PlatformSpec{}, ProjectBranch{}, err
	}
	for _, branch := range spec.PreferredBranches(analysis.ProjectBranches) {
		if spec.DeselectionKey(branch) == key {
			return spec, branch, nil
		}
	}
	return PlatformSpec{}, ProjectBranch{}, fmt.Errorf("no analyzed repository has the key %q", key)
}

// ReadRepoFiles reads the files of one repository's by-file result.
func ReadRepoFiles(byFilePath string) ([]RepoFile, error) {
	data, err := os.ReadFile(byFilePath)
	if err != nil {
		return nil, err
	}
	var report struct {
		Results []RepoFile `json:"Results"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		return nil, err
	}
	return report.Results, nil
}
