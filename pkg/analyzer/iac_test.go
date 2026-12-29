package analyzer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestRefineLanguageDetectsIaCDialects(t *testing.T) {
	dir := t.TempDir()

	cases := []struct {
		name     string
		file     string
		content  string
		language string
		want     string
	}{
		{
			name:     "kubernetes manifest needs both apiVersion and kind",
			file:     "k8s/deploy.yaml",
			content:  "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n",
			language: "YAML", want: "Kubernetes",
		},
		{
			name:     "apiVersion alone is not Kubernetes",
			file:     "misc/part.yaml",
			content:  "apiVersion: v1\nsomething: else\n",
			language: "YAML", want: "YAML",
		},
		{
			name:     "cloudformation by template version",
			file:     "infra/stack.yaml",
			content:  "AWSTemplateFormatVersion: '2010-09-09'\nResources:\n  Bucket:\n    Type: AWS::S3::Bucket\n",
			language: "YAML", want: "CloudFormation",
		},
		{
			name:     "an AWS resource type alone is not cloudformation",
			file:     "infra/res.yaml",
			content:  "Resources:\n  Queue:\n    Type: AWS::SQS::Queue\n",
			language: "YAML", want: "YAML",
		},
		{
			name:     "ansible playbook",
			file:     "playbooks/site.yaml",
			content:  "- hosts: web\n  become: true\n  tasks:\n    - name: install\n",
			language: "YAML", want: "Ansible",
		},
		{
			name:     "azure pipeline",
			file:     "ci/pipeline.yaml",
			content:  "trigger:\n  - main\nstages:\n  - stage: build\n",
			language: "YAML", want: "Azure Pipelines",
		},
		{
			name:     "an azure template with only steps",
			file:     "ci/template.yml",
			content:  "steps:\n- script: echo\n",
			language: "YAML", want: "Azure Pipelines",
		},
		{
			name:     "jobs alone could be any dialect",
			file:     "ci/jobs.yml",
			content:  "jobs:\n- job: a\n",
			language: "YAML", want: "YAML",
		},
		{
			name:     "azure pipeline by file name",
			file:     "ci/azure-pipelines.yml",
			content:  "jobs:\n- job: a\n",
			language: "YAML", want: "Azure Pipelines",
		},
		{
			name:     "azure pipeline by folder",
			file:     "azure-pipelines/build/jobs.yaml",
			content:  "jobs:\n- job: a\n",
			language: "YAML", want: "Azure Pipelines",
		},
		{
			name:     "kustomize is not an azure pipeline",
			file:     "kust/Kustomization.yaml",
			content:  "resources:\n  a: 1\n",
			language: "YAML", want: "YAML",
		},
		{
			name:     "a chart file",
			file:     "chart/Chart.yaml",
			content:  "apiVersion: v2\nname: c\n",
			language: "YAML", want: "Kubernetes",
		},
		{
			name:     "the values of a chart",
			file:     "chart/values.yaml",
			content:  "resources:\n  a: 1\n",
			language: "YAML", want: "Kubernetes",
		},
		{
			name:     "a template of the chart above it",
			file:     "chart/templates/web/x.yaml",
			content:  "steps:\n- script: echo\n",
			language: "YAML", want: "Kubernetes",
		},
		{
			name:     "a templates folder outside a chart",
			file:     "ci/templates/x.yaml",
			content:  "steps:\n- script: echo\n",
			language: "YAML", want: "Azure Pipelines",
		},
		{
			name:     "a hidden file",
			file:     "ci/.build.yml",
			content:  "steps:\n- script: echo\n",
			language: "YAML", want: "YAML",
		},
		{
			name:     "a hidden folder",
			file:     ".pipelines/build.yml",
			content:  "steps:\n- script: echo\n",
			language: "YAML", want: "YAML",
		},
		{
			name:     ".github is not hidden",
			file:     ".github/dependabot.yml",
			content:  "resources:\n  a: 1\n",
			language: "YAML", want: "Azure Pipelines",
		},
		{
			name:     "a github action in a hidden folder",
			file:     ".shared/lint/action.yml",
			content:  "name: a\nruns:\n  using: composite\n  steps: []\n",
			language: "YAML", want: "GitHub Actions",
		},
		{
			name:     "two keys do not make a github action",
			file:     "lint/action.yaml",
			content:  "name: a\nruns: b\n",
			language: "YAML", want: "YAML",
		},
		{
			name:     "the keys of a github action are not split over documents",
			file:     "split/action.yml",
			content:  "name: a\ndescription: b\n---\nruns: c\n",
			language: "YAML", want: "YAML",
		},
		{
			name:     "github actions is detected by location, not content",
			file:     ".github/workflows/ci.yml",
			content:  "name: ci\non: [push]\njobs:\n  build:\n    runs-on: ubuntu-latest\n",
			language: "YAML", want: "GitHub Actions",
		},
		{
			name:     "plain yaml stays yaml",
			file:     "config/app.yaml",
			content:  "server: localhost\nport: 8080\n",
			language: "YAML", want: "YAML",
		},
		{
			name:     "arm template",
			file:     "arm/azuredeploy.json",
			content:  "{\n  \"$schema\": \"https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#\"\n}\n",
			language: "JSON", want: "Azure Resource Manager",
		},
		{
			name:     "cloudformation JSON by template version",
			file:     "infra/stack.json",
			content:  "{\n  \"AWSTemplateFormatVersion\": \"2010-09-09\",\n  \"Resources\": {}\n}\n",
			language: "JSON", want: "CloudFormation",
		},
		{
			name:     "an AWS resource type alone is not cloudformation JSON",
			file:     "infra/res.json",
			content:  "{\n  \"Resources\": {\n    \"Bucket\": { \"Type\": \"AWS::S3::Bucket\" }\n  }\n}\n",
			language: "JSON", want: "JSON",
		},
		{
			name:     "plain json stays json",
			file:     "data/values.json",
			content:  "{\n  \"a\": 1\n}\n",
			language: "JSON", want: "JSON",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := writeFile(t, dir, c.file, c.content)
			if got := RefineLanguage(dir, path, c.language); got != c.want {
				t.Errorf("RefineLanguage(%s) = %q, want %q", c.file, got, c.want)
			}
		})
	}
}

// Refinement must not touch anything else, and must not need the file to exist: opening
// a file for every source line in a repository would be pure cost.
func TestRefineLanguageLeavesOtherLanguagesAlone(t *testing.T) {
	for _, lang := range []string{"Golang", "Java", "Python", "PHP", "Terraform", ""} {
		if got := RefineLanguage("/no/such", "/no/such/file.ext", lang); got != lang {
			t.Errorf("RefineLanguage(%q) = %q, want it unchanged", lang, got)
		}
	}
}

// An unreadable YAML file keeps its extension-derived language rather than being dropped
// or misreported.
func TestRefineLanguageFallsBackWhenUnreadable(t *testing.T) {
	dir := t.TempDir()
	if got := RefineLanguage(dir, filepath.Join(dir, "missing.yaml"), "YAML"); got != "YAML" {
		t.Errorf("got %q, want YAML", got)
	}
	if got := RefineLanguage(dir, filepath.Join(dir, "missing.json"), "JSON"); got != "JSON" {
		t.Errorf("got %q, want JSON", got)
	}
}

// readHead caps the bytes it reads, not just the lines. A single-line file has no newline
// to stop at, so without a byte budget the whole thing would be pulled into memory - and
// a minified JSON is exactly that shape. Proven behaviourally: a marker pushed past the
// cap must not be found.
func TestRefineLanguageStopsReadingAtTheByteCap(t *testing.T) {
	dir := t.TempDir()

	marker := `"$schema": "https://schema.management.azure.com/deploymentTemplate.json#"`

	within := writeFile(t, dir, "near.json", "{"+marker+"}")
	if got := RefineLanguage(dir, within, "JSON"); got != "Azure Resource Manager" {
		t.Errorf("a marker inside the cap should be found, got %q", got)
	}

	// One line, no newline anywhere, with the marker beyond headBytes.
	padded := writeFile(t, dir, "far.json",
		"{"+strings.Repeat(" ", headBytes+1024)+marker+"}")
	if got := RefineLanguage(dir, padded, "JSON"); got != "JSON" {
		t.Errorf("a marker past the byte cap should not be read, got %q", got)
	}

	if info, err := os.Stat(padded); err == nil && info.Size() <= headBytes {
		t.Fatalf("test file is only %d bytes; it must exceed the %d-byte cap to be meaningful",
			info.Size(), headBytes)
	}
}

// A scan of ~/.work/repo must recognise the same files as a scan of ~/repo: only the part of
// a path below the scanned folder says whether a file is hidden.
func TestRefineLanguageIgnoresWhereTheScannedFolderIs(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".work", "azure-pipelines", "repo")

	steps := writeFile(t, root, "build.yml", "steps:\n- script: echo\n")
	if got := RefineLanguage(root, steps, "YAML"); got != "Azure Pipelines" {
		t.Errorf("a pipeline below a hidden folder is %q, want Azure Pipelines", got)
	}
	plain := writeFile(t, root, "settings.yml", "a: 1\n")
	if got := RefineLanguage(root, plain, "YAML"); got != "YAML" {
		t.Errorf("a plain file below an azure-pipelines folder is %q, want YAML", got)
	}
}
