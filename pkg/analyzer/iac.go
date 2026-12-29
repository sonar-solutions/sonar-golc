package analyzer

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Infrastructure-as-code dialects of YAML and JSON cannot be told apart by extension -
// a Kubernetes manifest, an Ansible playbook and an arbitrary settings file are all
// ".yaml". SonarQube distinguishes them by content, and the distinction matters for the
// line count it produces: every IaC analyzer is on by default, while plain YAML and JSON
// analysis are off (sonar.yaml.activate and sonar.json.activate both default to false).
// Reporting every .yaml under one label therefore cannot match SonarQube whichever way
// it is counted, so the dialect is recognised here and reported as its own language.
//
// Detection reads only the head of a file and never fails the analysis: an unreadable or
// unrecognised file keeps the language its extension gave it.

// headBytes caps how much of a file is read. SonarQube decides on the same first 8 KB: a
// marker further down does not make a file one of the dialects.
const headBytes = 8 * 1024

var (
	// A Kubernetes manifest has both of these at the top level.
	reK8sAPIVersion = regexp.MustCompile(`(?m)^apiVersion:\s*\S`)
	reK8sKind       = regexp.MustCompile(`(?m)^kind:\s*\S`)

	// CloudFormation: the version key, which may be indented and quoted as in JSON. A template
	// without it is valid, but SonarQube does not recognise one by its AWS:: types.
	reCFNVersion = regexp.MustCompile(`(?m)^\s*["']?AWSTemplateFormatVersion["']?\s*:`)

	// An Ansible playbook is a list of plays keyed by hosts, or a task file.
	reAnsibleHosts = regexp.MustCompile(`(?m)^\s*-?\s*hosts:\s*\S`)
	reAnsibleTasks = regexp.MustCompile(`(?m)^\s*(tasks|roles|become|gather_facts):`)

	// Azure Pipelines: one of these keys at the top level is enough, which is how SonarQube
	// also recognises templates holding nothing but parameters and steps. "jobs" is not one
	// of them, because GitHub Actions has it too; the usual file and folder names are.
	reAzureKey  = regexp.MustCompile(`(?m)^(trigger|variables|pool|steps|stages|parameters|pr|resources):`)
	reAzurePath = regexp.MustCompile(`(^|/)(azure-pipelines?/.+|azure-pipelines?|azure-pipeline-[^/]*)\.ya?ml$`)

	// The keys of a GitHub action's metadata file. Three of them identify one.
	reActionKey = regexp.MustCompile(`^(name:|description:|runs:|\s+using:|\s+steps:)`)

	// ARM templates are JSON whose $schema names a deployment template.
	reARMSchema = regexp.MustCompile(`"\$schema"\s*:\s*"[^"]*deploymentTemplate`)
)

// actionKeys is how many keys of its metadata a GitHub action has to show.
const actionKeys = 3

// RefineLanguage returns the language to report for a file found under root. It only ever
// refines YAML and JSON; every other language is returned untouched without the file being
// opened.
func RefineLanguage(root, path, language string) string {
	switch language {
	case "YAML":
		return refineYAML(root, path)
	case "JSON":
		return refineJSON(path)
	default:
		return language
	}
}

// refineYAML tries the dialects in SonarQube's order, which matters because the keys of
// Azure Pipelines are common words: a Helm values file often has "resources:" too.
func refineYAML(root, path string) string {
	// GitHub Actions is defined by location rather than content: any workflow file under
	// .github/workflows is one, whatever keys it happens to use.
	if inGitHubWorkflows(path) {
		return "GitHub Actions"
	}

	head, ok := readHead(path)
	if !ok {
		return "YAML"
	}
	if isGitHubAction(path, head) {
		return "GitHub Actions"
	}

	relative := relativePath(root, path)
	// In a hidden folder SonarQube looks for GitHub Actions only, and it counts no
	// lines for a Kustomize file.
	if isHidden(relative) || isKustomization(path) {
		return "YAML"
	}

	switch {
	case inHelmChart(path, relative):
		return "Kubernetes"
	case reK8sAPIVersion.MatchString(head) && reK8sKind.MatchString(head):
		return "Kubernetes"
	case reCFNVersion.MatchString(head):
		return "CloudFormation"
	case reAzureKey.MatchString(head) || reAzurePath.MatchString(relative):
		return "Azure Pipelines"
	case reAnsibleHosts.MatchString(head) && reAnsibleTasks.MatchString(head):
		return "Ansible"
	default:
		return "YAML"
	}
}

func refineJSON(path string) string {
	head, ok := readHead(path)
	if !ok {
		return "JSON"
	}

	switch {
	case reARMSchema.MatchString(head):
		return "Azure Resource Manager"
	case reCFNVersion.MatchString(head):
		return "CloudFormation"
	default:
		return "JSON"
	}
}

// inGitHubWorkflows reports whether the path sits in a .github/workflows directory.
func inGitHubWorkflows(path string) bool {
	dir := filepath.ToSlash(filepath.Dir(path))

	return strings.HasSuffix(dir, "/.github/workflows") || dir == ".github/workflows" ||
		strings.Contains(dir, "/.github/workflows/")
}

// isGitHubAction reports whether a file is the metadata of a GitHub action, which can sit in
// any folder. The keys have to belong to the same YAML document.
func isGitHubAction(path, head string) bool {
	if name := filepath.Base(path); name != "action.yml" && name != "action.yaml" {
		return false
	}

	found := 0
	for _, line := range strings.Split(head, "\n") {
		if strings.TrimRight(line, "\r") == "---" {
			found = 0
		} else if reActionKey.MatchString(line) {
			found++
		}
		if found == actionKeys {
			return true
		}
	}

	return false
}

// relativePath returns the path of a file below the folder being scanned, with forward
// slashes. Where that folder itself sits must not affect how its files are recognised.
func relativePath(root, path string) string {
	relative, err := filepath.Rel(root, path)
	if err != nil {
		relative = path
	}

	return filepath.ToSlash(relative)
}

// isHidden reports whether a file or any folder it is in has a name starting with a dot.
// SonarQube does not treat .github as hidden.
func isHidden(relative string) bool {
	for _, name := range strings.Split(relative, "/") {
		if strings.HasPrefix(name, ".") && name != ".github" {
			return true
		}
	}

	return false
}

func isKustomization(path string) bool {
	name := strings.ToLower(filepath.Base(path))

	return name == "kustomization.yaml" || name == "kustomization.yml"
}

// inHelmChart reports whether a file is part of a Helm chart: the chart file, its values or
// a template, with a Chart.yaml in the file's folder or in one above it, up to root.
func inHelmChart(path, relative string) bool {
	switch filepath.Base(path) {
	case "Chart.yaml", "values.yaml", "values.yml":
	default:
		if !strings.Contains("/"+relative, "/templates/") {
			return false
		}
	}

	dir := filepath.Dir(path)
	for range strings.Split(relative, "/") {
		if _, err := os.Stat(filepath.Join(dir, "Chart.yaml")); err == nil {
			return true
		}
		dir = filepath.Dir(dir)
	}

	return false
}

// readHead returns the first headBytes of a file, without a byte order mark. The bool is
// false when the file cannot be read, so the caller can fall back to the extension-derived
// language rather than treat an I/O problem as a detection result.
func readHead(path string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()

	head, err := io.ReadAll(io.LimitReader(f, headBytes))
	if err != nil {
		return "", false
	}

	return strings.TrimPrefix(string(head), "\ufeff"), true
}
