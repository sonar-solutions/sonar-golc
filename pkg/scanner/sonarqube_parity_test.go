package scanner

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/SonarSource-Demos/sonar-golc/assets"
	"github.com/SonarSource-Demos/sonar-golc/pkg/analyzer"
)

// The files below were scanned by SonarQube Server 2026.5 Enterprise with default settings,
// and want is the ncloc it reported for each. The test runs GoLC's real language table,
// analyzer and scanner over the same files, so it checks both halves of the count: that a
// file is picked up under the right language, and that its lines are classified the same.

const (
	parityR = `# Header comment
# another comment

add <- function(a, b) {
  # inside comment
  a + b
}

x <- c(1, 2, 3)   # trailing comment
print(add(1, 2))
y <- "string with # not a comment"
`
	parityRMarkdown = "---\ntitle: \"Report\"\n---\n\nProse.\n\n```{r}\nmean(1:10)\n```\n"

	parityDataWeave = `%dw 2.0
output application/json
// line comment
/* block
   comment */
---
{
  name: payload.name, // trailing
  total: sum(payload.items map $.price)
}
`
	parityPostgreSQL = `-- comment line
/* block
   comment */
CREATE TABLE t (
  id serial PRIMARY KEY,
  name text
);

SELECT id, name FROM t WHERE id = 1; -- trailing
`
	parityBicep = `// Bicep comment
/* block
   comment */
param location string = resourceGroup().location

resource sa 'Microsoft.Storage/storageAccounts@2023-01-01' = {
  name: 'mystorage'
  location: location
  sku: {
    name: 'Standard_LRS'
  }
  kind: 'StorageV2'
}
`
	parityShell   = "#!/bin/bash\n# comment\necho hi\nls -la\n"
	parityJCL     = "//JOB1 JOB (ACCT),'NAME'\n//STEP1 EXEC PGM=IEFBR14\n//* comment\n"
	parityPLI     = " HELLO: PROC OPTIONS(MAIN);\n   PUT LIST('HI');\n END HELLO;\n"
	parityApex    = "public class Foo {\n  Integer x = 1;\n}\n"
	parityJenkins = "pipeline {\n  agent any\n}\n"
	parityDocker  = "# comment\nFROM alpine:3.20\n\nRUN apk add --no-cache curl\nCOPY . /app\nCMD [\"sh\"]\n"

	parityGradleKts = "plugins {\n  kotlin(\"jvm\")\n}\n"
	parityUTF16SQL  = "-- comment\n\n/* block\n   comment */\nCREATE TABLE t (\n  id INT\n);\n\nSELECT id FROM t; -- trailing\n"

	// Comments marked in column 7 behind a sequence number or a change tag, COPY statements
	// over one and two lines, listing statements, a line numbered but empty, and a tab.
	parityCobolNumbered = `000100 IDENTIFICATION DIVISION.
000200 PROGRAM-ID. A1.
000300* note
000400 DATA DIVISION.
000500 WORKING-STORAGE SECTION.
000600 COPY MYBOOK.
000700 01  X PIC X.
000800 PROCEDURE DIVISION.
000900     DISPLAY X.
001000/ page
001100     STOP RUN.
`
	parityCobolTagged = `       IDENTIFICATION DIVISION.
       PROGRAM-ID. A2.
SI 12 * changed
       DATA DIVISION.
       WORKING-STORAGE SECTION.
CH 1   01  X PIC 9.
001000                                                                  ID000001
001001
           COPY MYBOOK
             REPLACING ==A== BY ==B==.
           EJECT
           SKIP1
       PROCEDURE DIVISION.
      *> floating at 7
           *> floating at 12
           COMPUTE X = 2
             * 3.
` + "\tSTOP RUN.\n"

	parityVB6Class = "VERSION 1.0 CLASS\nBEGIN\n  MultiUse = -1\nEND\nAttribute VB_Name = \"Motor\"\nPublic Sub Run()\nEnd Sub\n"
	paritySteps    = "steps:\n- script: echo\n"
	parityJobs     = "jobs:\n- job: a\n"
	parityResource = "resources:\n  a: 1\n"

	parityMuleXML = `<?xml version="1.0" encoding="UTF-8"?>
<mule xmlns="http://www.mulesoft.org/schema/mule/core"
      xmlns:ee="http://www.mulesoft.org/schema/mule/ee/core">
  <flow name="main">
    <set-payload value="#[payload.name]"/>
    <ee:transform>
      <ee:message>
        <ee:set-payload><![CDATA[%dw 2.0
output application/json
---
payload]]></ee:set-payload>
      </ee:message>
    </ee:transform>
  </flow>
</mule>
`

	// Delphi and PowerShell were measured on SonarQube Cloud (2026-12-04, default
	// settings), not on the Server instance the fixtures above came from.
	parityDelphiUnit = `unit Unit1;

// line comment
{ brace comment }
(* paren-star comment *)
{ multi-line
  brace comment }
(* multi-line
   paren-star comment *)

interface

{$IFNDEF DEBUG}
uses SysUtils, Classes;
{$ENDIF}

type
  TFoo = class
    procedure Bar; // trailing comment
  end;

implementation

procedure TFoo.Bar;
var
  s: string;
begin
  s := 'has { brace'; { trailing }
  s := s + '(* not a comment *)';
  WriteLn(s);
end;

end.
`
	parityDelphiProgram = `program Project1;

{$APPTYPE CONSOLE}

uses
  Unit1 in 'Unit1.pas';

begin
  // run
  WriteLn('hi');
end.
`
	parityDelphiPackage = "package Package1;\n\n{$R *.res}\n\nrequires\n  rtl;\n\ncontains\n  Unit1 in 'Unit1.pas';\n\nend.\n"

	parityPowerShell = `#Requires -Version 5.1
# line comment
<# block
   comment #>
<# one-line block #>

param(
    [string]$Name = "World"  # trailing
)

function Get-Greeting {
    <#
    .SYNOPSIS
    Says hello.
    #>
    param([string]$n)
    $text = @"
Hello $n
# not a comment
"@
    return $text
}

Write-Output (Get-Greeting $Name)
`
)

// parityNotebook builds an nbformat 4 notebook with the given metadata and cells.
func parityNotebook(t *testing.T, metadata map[string]any, cells ...map[string]any) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"cells": cells, "metadata": metadata, "nbformat": 4, "nbformat_minor": 5,
	})
	if err != nil {
		t.Fatalf("building notebook: %v", err)
	}
	return string(data)
}

func codeCell(source any) map[string]any {
	return map[string]any{"cell_type": "code", "metadata": map[string]any{}, "outputs": []any{}, "source": source}
}

func markdownCell(source any) map[string]any {
	return map[string]any{"cell_type": "markdown", "metadata": map[string]any{}, "source": source}
}

func pythonMetadata(language string) map[string]any {
	return map[string]any{
		"kernelspec":    map[string]any{"name": language, "language": language, "display_name": language},
		"language_info": map[string]any{"name": language},
	}
}

// parityUTF16 encodes text as UTF-16 with its byte order mark.
func parityUTF16(order binary.ByteOrder, text string) string {
	data := []byte{}
	for _, unit := range utf16.Encode([]rune("\ufeff" + text)) {
		data = append(data, 0, 0)
		order.PutUint16(data[len(data)-2:], unit)
	}

	return string(data)
}

func TestCountsMatchSonarQubeNcloc(t *testing.T) {
	analysis := parityNotebook(t, pythonMetadata("python"),
		markdownCell([]string{"# Title\n", "\n", "Some prose.\n"}),
		codeCell([]string{"# comment\n", "import os\n", "\n", "x = 1\n", "print(x)"}),
		markdownCell([]string{"More prose"}),
		codeCell([]string{"def f(a):\n", "    return a * 2\n", "\n", "f(3)"}),
		codeCell([]string{"%matplotlib inline\n", "!pip install numpy"}),
	)
	twoLines := []string{"import os\n", "print(1)"}

	type parityFile struct {
		path     string
		content  string
		language string
		ncloc    int
	}
	files := []parityFile{
		{"r/script.R", parityR, "R", 6},
		{"r/lower.r", parityR, "R", 6},
		{"dw/transform.dwl", parityDataWeave, "DataWeave", 7},
		{"dw/modules/Utils.dwl", "%dw 2.0\nfun double(n: Number) = n * 2\n", "DataWeave", 2},
		{"src/main/mule/flow.xml", parityMuleXML, "XML", 15},
		{"sql/a.pgsql", parityPostgreSQL, "PostgreSQL", 5},
		{"sql/b.psql", parityPostgreSQL, "PostgreSQL", 5},
		{"bicep/main.bicep", parityBicep, "Bicep", 9},
		{"docker1/Dockerfile", parityDocker, "Docker", 4},
		{"docker2/Containerfile", parityDocker, "Docker", 4},
		{"docker3/containerfile", parityDocker, "Docker", 4},
		{"docker4/app.containerfile", parityDocker, "Docker", 4},
		{"docker5/Dockerfile.prod", parityDocker, "Docker", 4},
		{"docker6/Dockerfile-dev", parityDocker, "Docker", 4},
		{"docker7/Dockerfile_dev", parityDocker, "Docker", 4},
		{"docker8/dockerfile.dev", parityDocker, "Docker", 4},
		{"docker9/Containerfile.prod", parityDocker, "Docker", 4},
		{"docker10/Dockerfile.prod.bak", parityDocker, "Docker", 4},
		{"nb/analysis.ipynb", analysis, "IPython Notebooks", 8},
		{"nb/nometa.ipynb", parityNotebook(t, map[string]any{}, codeCell(twoLines)), "IPython Notebooks", 2},
		{"nb/string_source.ipynb", parityNotebook(t, map[string]any{},
			codeCell("import os\nprint(1)\n\n# c\nx=2")), "IPython Notebooks", 3},
		{"nb/r_kernel.ipynb", parityNotebook(t, pythonMetadata("R"),
			codeCell([]string{"x <- 1\n", "print(x)"})), "IPython Notebooks", 0},
		{"nb/julia.ipynb", parityNotebook(t, pythonMetadata("julia"), codeCell(twoLines)), "IPython Notebooks", 0},
		{"nb/broken.ipynb", `{"cells": [`, "IPython Notebooks", 0},
		// A string at the top of a cell is code; only a function's docstring is not.
		{"nb/docstrings.ipynb", parityNotebook(t, pythonMetadata("python"),
			codeCell([]string{"\"\"\"module\n", "doc\"\"\"\n", "x = 1"}),
			codeCell([]string{"\"\"\"second cell\n", "string\"\"\"\n", "y = 2"}),
			codeCell([]string{"def f():\n", "    \"\"\"doc\"\"\"\n", "    return \"\"\"a\n", "b\"\"\""}),
		), "IPython Notebooks", 9},
		// Measured on SonarQube Server 2026.6 Data Center, 2026-12-29.
		{"utf16/little.sql", parityUTF16(binary.LittleEndian, strings.ReplaceAll(parityUTF16SQL, "\n", "\r\n")), "PL/SQL", 4},
		{"utf16/big.sql", parityUTF16(binary.BigEndian, parityUTF16SQL), "PL/SQL", 4},
		{"utf16/little.py", parityUTF16(binary.LittleEndian, "\"\"\"doc\"\"\"\nx = 1\n"), "Python", 1},
		{"utf16/notebook.ipynb", parityUTF16(binary.LittleEndian, analysis), "IPython Notebooks", 8},
		{"nb/bom.ipynb", "\ufeff" + analysis, "IPython Notebooks", 8},
		{"kotlin/A.kt", "val x = 1\n", "Kotlin", 1},
		{"cobol/numbered.cbl", parityCobolNumbered, "COBOL", 8},
		{"cobol/tagged.cbl", parityCobolTagged, "COBOL", 9},
		{"azure-pipelines.yml", parityJobs, "Azure Pipelines", 2},
		{"az/template.yml", "parameters:\n- name: a\n  type: string\n" + paritySteps, "Azure Pipelines", 5},
		{"az/azure-pipelines/jobs.yml", parityJobs, "Azure Pipelines", 2},
		{"az/azure-pipeline-ci.yaml", parityJobs, "Azure Pipelines", 2},
		{"az/bom.yml", "\ufeffvariables:\n  a: 1\n", "Azure Pipelines", 2},
		{"az/line70.yml", strings.Repeat("# c\n", 70) + paritySteps, "Azure Pipelines", 2},
		{"nochart/values.yaml", parityResource, "Azure Pipelines", 2},
		{"chart/Chart.yaml", "apiVersion: v2\nname: c\nversion: 1.0.0\n", "Kubernetes", 3},
		{"chart/values.yaml", parityResource, "Kubernetes", 2},
		{"chart/templates/x.yaml", "variables:\n  a: 1\n", "Kubernetes", 2},
		{"k8s/both.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n" + parityResource, "Kubernetes", 6},
		{"act/composite/action.yml", "name: a\ndescription: b\nruns:\n  using: composite\n  steps:\n  - run: ls\n    shell: bash\n", "GitHub Actions", 7},
		{"act/js/action.yaml", "name: a\ndescription: b\nruns:\n  using: node20\n  main: i.js\n", "GitHub Actions", 5},
		{".github/actions/x/action.yml", "name: a\nruns:\n  using: composite\n  steps:\n  - run: ls\n", "GitHub Actions", 5},
		{".github/dependabot.yml", "version: 2\n" + parityResource, "Azure Pipelines", 3},
		{"php/short.php", "<?\n$a = 1;\n", "PHP", 1},
		{"php/upper.php", "<?PHP\n$a = 1;\n", "PHP", 1},
		{"php/utf16.php", parityUTF16(binary.LittleEndian, "<?php\n$a = 1;\n"), "PHP", 1},

		// SonarQube matches suffixes regardless of case.
		{"case/Upper.PY", "x = 1\nprint(x)\n", "Python", 2},
		{"case/Upper.GO", "package main\n\nfunc main() {}\n", "Go", 2},
		{"case/c.PGSQL", parityPostgreSQL, "PostgreSQL", 5},
		{"case/Upper.BICEP", parityBicep, "Bicep", 9},
		{"case/CASE.DWL", parityDataWeave, "DataWeave", 7},
		{"case/Upper.IPYNB", analysis, "IPython Notebooks", 8},
		{"case/UPPER.SH", parityShell, "Shell", 2},
		{"case/b.JCL", parityJCL, "JCL", 2},
		{"case1/app.Containerfile", parityDocker, "Docker", 4},
		{"case2/app.Dockerfile", parityDocker, "Docker", 4},

		// The suffixes SonarQube's defaults keep, beside the ones they drop below.
		{"shell/t.sh", parityShell, "Shell", 2},
		{"shell/t.bash", parityShell, "Shell", 2},
		{"jcl/a.jcl", parityJCL, "JCL", 2},
		{"pli/a.pli", parityPLI, "PL/I", 3},
		{"apex/Foo.apex", parityApex, "Apex", 3},
		{"apex/Bar.cls", parityApex, "Apex", 3},
		// sonar.groovy.file.patterns (*Jenkinsfile) and sonar.flex.file.suffixes (as).
		{"ci1/Jenkinsfile", parityJenkins, "Groovy", 3},
		{"ci2/myJenkinsfile", parityJenkins, "Groovy", 3},
		{"ci3/my-Jenkinsfile", parityJenkins, "Groovy", 3},
		{"ci4/my_Jenkinsfile", parityJenkins, "Groovy", 3},
		{"as/Main.as", "// comment\npackage {\n  public class Main {}\n}\n", "Flex", 3},
		{"vb6/Mod.bas", "Attribute VB_Name = \"Mod\"\nSub Main()\n  MsgBox \"hi\"\nEnd Sub\n", "Vb", 4},

		// Compiler directives such as {$IFNDEF DEBUG} are comment lines to SonarQube.
		{"delphi/Unit1.pas", parityDelphiUnit, "Delphi", 17},
		{"delphi/Project1.dpr", parityDelphiProgram, "Delphi", 6},
		{"delphi/Package1.dpk", parityDelphiPackage, "Delphi", 6},
		{"case/Upper.PAS", parityDelphiUnit, "Delphi", 17},
		{"case/Upper.DPR", parityDelphiProgram, "Delphi", 6},
		{"case/Upper.DPK", parityDelphiPackage, "Delphi", 6},
		// SonarQube does not count "# not a comment" inside the here-string as code, and
		// neither does GoLC, which takes it for a comment.
		{"ps/script.ps1", parityPowerShell, "PowerShell", 11},
		{"ps/Module.psm1", "# module\nfunction Add-One { param($x) $x + 1 }\nExport-ModuleMember -Function Add-One\n", "PowerShell", 2},
		{"ps/Module.psd1", "@{\n    # manifest\n    ModuleVersion = '1.0.0'\n    RootModule = 'Module.psm1'\n}\n", "PowerShell", 4},
		{"case/Upper.PS1", parityPowerShell, "PowerShell", 11},
	}
	// SonarQube counts no lines for these, so GoLC must not pick them up at all. Plain YAML
	// is the exception: GoLC lists it, but keeps it out of the total.
	ignored := []parityFile{
		{path: "php/notag.inc", content: "just text\nmore\n"},
		{path: "php/html.php", content: "<html>\n</html>\n"},
		{path: "php/xml.php", content: "<?xml version=\"1.0\"?>\n<a/>\n"},
		{path: "vb6/Motor.cls", content: parityVB6Class},
		{path: "az/jobs.yml", content: parityJobs},
		{path: "az/azure-pipelines-ci.yml", content: parityJobs},
		{path: "az/late.yml", content: "# " + strings.Repeat("x", 9000) + "\n" + paritySteps},
		{path: "az/.hidden.yml", content: paritySteps},
		{path: ".azure-pipelines/build.yml", content: paritySteps},
		{path: "kust/kustomization.yaml", content: parityResource},
		{path: "act/other/action.yml", content: "name: a\nvalue: 1\n"},
		{path: "act/two/action.yml", content: "name: a\nruns: b\n"},
		{path: "r/report.Rmd", content: parityRMarkdown},
		{path: "r/lower.rmd", content: parityRMarkdown},
		{path: "docker11/MyDockerfile", content: parityDocker},
		{path: "docker12/api.Dockerfile.j2", content: parityDocker},
		{path: "docker13/DOCKERFILE", content: parityDocker},
		{path: "case/upper.RMD", content: parityRMarkdown},
		// Not in SonarQube's default suffixes.
		{path: "kotlin/build.gradle.kts", content: parityGradleKts},
		{path: "kotlin/settings.gradle.kts", content: parityGradleKts},
		{path: "kotlin/conventions.gradle.kts", content: parityGradleKts},
		{path: "kotlin/script.kts", content: "println(\"hi\")\nval x = 1\n"},
		{path: "shell/t.zsh", content: parityShell},
		{path: "shell/t.ksh", content: parityShell},
		{path: "shell/t.fish", content: parityShell},
		{path: "jcl/c.job", content: parityJCL},
		{path: "jcl/d.jjob", content: parityJCL},
		{path: "pli/b.pl1", content: parityPLI},
		{path: "ci5/build.Jenkinsfile", content: parityJenkins},
		{path: "ci6/Jenkinsfile.prod", content: parityJenkins},
		{path: "ci7/Jenkinsfile-dev", content: parityJenkins},
		{path: "ci8/jenkinsfile", content: parityJenkins},
		{path: "ci9/myjenkinsfile", content: parityJenkins},
	}

	dir := t.TempDir()
	for _, f := range append(append([]parityFile{}, files...), ignored...) {
		path := filepath.Join(dir, filepath.FromSlash(f.path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("setup: %v", err)
		}
		if err := os.WriteFile(path, []byte(f.content), 0o644); err != nil {
			t.Fatalf("setup: %v", err)
		}
	}

	extensions := map[string]string{}
	for lang, info := range assets.Languages {
		for _, extension := range info.Extensions {
			extensions[extension] = lang
		}
	}
	matched, err := analyzer.NewAnalyzer(dir, nil, nil, nil, extensions, nil, nil).MatchingFiles()
	if err != nil {
		t.Fatalf("MatchingFiles: %v", err)
	}
	results, err := NewScanner(assets.Languages).Scan(matched)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	got := map[string]scanResult{}
	for _, r := range results {
		rel, _ := filepath.Rel(dir, r.Metadata.FilePath)
		got[filepath.ToSlash(rel)] = r
	}

	for _, f := range files {
		r, ok := got[f.path]
		if !ok {
			t.Errorf("%s was not counted; SonarQube reports %d lines of code", f.path, f.ncloc)
			continue
		}
		if r.Metadata.Language != f.language {
			t.Errorf("%s reported as %q, want %q", f.path, r.Metadata.Language, f.language)
		}
		if r.CodeLines != f.ncloc {
			t.Errorf("%s has %d lines of code, SonarQube reports %d", f.path, r.CodeLines, f.ncloc)
		}
	}
	for _, f := range ignored {
		if r, ok := got[f.path]; ok && r.Metadata.Language != "YAML" {
			t.Errorf("%s was counted as %s; SonarQube counts no lines for it", f.path, r.Metadata.Language)
		}
	}
}
