package assets

import "github.com/SonarSource-Demos/sonar-golc/pkg/goloc/language"

// Suffixes are listed in lower case once: the analyzer compares them regardless of case, as
// SonarQube does (see analyzer.ExtensionKey). Exact file names such as Dockerfile keep
// their case. Each list follows the sonar.<lang>.file.suffixes default of SonarQube
// 2026.5; a suffix SonarQube does not analyse by default is left out, because counting
// it would over-report.
//
// The names are SonarQube's own display names (GET /api/languages/list), so a report can be
// read beside SonarQube's language breakdown. An entry SonarQube groups under another
// language, but which needs comment syntax of its own, names that language in ReportAs.

// pythonMultiLineComments is shared by Python and IPython Notebooks, whose code cells are
// Python. It documents the docstring syntax; what is counted is decided by
// scanner.countPython, since only a parser can tell a docstring from any other string.
var pythonMultiLineComments = [][]string{{`"""`, `"""`}, {"'''", "'''"}}

var Languages = language.Languages{
	"ABAP": {
		LineComments:      []string{"*", "\""},
		MultiLineComments: [][]string{},
		Extensions:        []string{".abap", ".ab4", ".flow", ".asprog"},
	},
	"Apex": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".cls", ".trigger", ".apex"},
	},
	// SonarQube gives every .h file to C, even in a C++ project (sonar.c.file.suffixes).
	"C": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".c", ".h"},
	},
	"C++": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".cpp", ".cc", ".cxx", ".c++", ".hh", ".hpp", ".hxx", ".h++", ".ipp", ".ixx", ".mxx", ".cppm", ".ccm", ".cxxm", ".c++m"},
	},
	// SonarQube ships sonar.cobol.file.suffixes empty, so a stock instance counts no COBOL
	// until it is configured. Anyone with COBOL configures it, so these common suffixes stay.
	"COBOL": {
		LineComments:      []string{"*"},
		MultiLineComments: [][]string{},
		Extensions:        []string{".cbl", ".ccp", ".cob", ".cobol", ".cpy"},
		CobolSyntax:       true,
	},
	// SonarQube reports Bicep under azureresourcemanager (sonar.azureresourcemanager.file.suffixes
	// is .bicep), but it needs an entry of its own: GoLC's Azure Resource Manager one is
	// content-detected from JSON, which has no comment syntax, while Bicep has // and /* */.
	"Bicep": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".bicep"},
		ReportAs:          "Azure Resource Manager",
	},
	"C#": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".cs", ".razor"},
	},
	"CSS": {
		LineComments:      []string{},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".css"},
	},
	"Dart": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".dart"},
	},
	// sonar.dataweave.file.suffixes (dwl). SonarQube counts .dwl files whether or not the
	// project has a mule-artifact.json; the Mule XML configuration stays plain XML.
	"DataWeave": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".dwl"},
	},
	// sonar.delphi.file.suffixes (pas,dpr,dpk). Delphi has three comment forms: //, { }
	// and (* *). A compiler directive such as {$IFDEF DEBUG} is brace-delimited, and
	// SonarQube counts it as a comment line too, so no special case is needed for it.
	"Delphi": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"{", "}"}, {"(*", "*)"}},
		Extensions:        []string{".pas", ".dpr", ".dpk"},
	},
	// sonar.docker.file.patterns. Variants such as Dockerfile.prod or Dockerfile-dev have
	// no suffix of their own; analyzer.getFileExtension maps them onto these names.
	"Docker": {
		LineComments:      []string{"#"},
		MultiLineComments: [][]string{},
		Extensions:        []string{"Dockerfile", "dockerfile", ".dockerfile", "Containerfile", "containerfile", ".containerfile"},
	},
	// sonar.flex.file.suffixes (as). SonarQube has no separate ActionScript language: it
	// reports every .as file as Flex, and so does GoLC.
	"Flex": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".as"},
	},
	"Go": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".go"},
	},
	// Suffixes follow sonar.gosu.file.suffixes (gs,gsx,gsp).
	"Gosu": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".gs", ".gsx", ".gsp"},
	},
	// Suffixes follow sonar.groovy.file.suffixes (groovy,gvy,gy,gsh). SonarQube also
	// claims *Jenkinsfile via sonar.groovy.file.patterns; analyzer.getFileExtension maps
	// variants such as myJenkinsfile onto the bare name listed here.
	"Groovy": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".groovy", ".gvy", ".gy", ".gsh", "Jenkinsfile"},
	},
	"HTML": {
		LineComments:      []string{},
		MultiLineComments: [][]string{{"<!--", "-->"}},
		Extensions:        []string{".html", ".htm", ".xhtml", ".cshtml", ".vbhtml", ".aspx", ".ascx", ".rhtml", ".erb", ".shtml", ".shtm", ".cmp"},
	},
	// sonar.ipynb.file.suffixes (ipynb). Only the code cells of a Python notebook count;
	// see scanner.notebookCodeCells. The comment syntax is Python's, applied to those cells.
	"IPython Notebooks": {
		LineComments:      []string{"#"},
		MultiLineComments: pythonMultiLineComments,
		Extensions:        []string{".ipynb"},
		JupyterNotebook:   true,
		PythonSyntax:      true,
	},
	"JCL": {
		LineComments:      []string{"//*"},
		MultiLineComments: [][]string{},
		Extensions:        []string{".jcl"},
	},
	"Java": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".java", ".jav"},
	},
	"JavaScript": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".js", ".jsx", ".cjs", ".mjs"},
	},
	// .jsp/.jspf used to be counted as JavaScript, which both mislabelled them and
	// applied the wrong comment syntax: a JSP comment is <%-- --%> and its template
	// text uses <!-- -->, neither of which is "//". SonarQube reports these under its
	// own jsp language (sonar.jsp.file.suffixes), so they are separated here too.
	"JSP": {
		LineComments:      []string{},
		MultiLineComments: [][]string{{"<%--", "--%>"}, {"<!--", "-->"}},
		Extensions:        []string{".jsp", ".jspf", ".jspx"},
	},
	"JSON": {
		LineComments:      []string{},
		MultiLineComments: [][]string{},
		Extensions:        []string{".json"},
	},
	// SonarQube reports Less, Sass and Scss under its css language. They keep entries of
	// their own because all three support "//" line comments, which plain CSS does not:
	// sharing its entry would count every such comment as code.
	"Less": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".less"},
		ReportAs:          "CSS",
	},
	// sonar.kotlin.file.suffixes also lists .kts, but SonarQube reports no lines of code for
	// Kotlin scripts - build.gradle.kts or any other - so they are deliberately left out.
	"Kotlin": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".kt"},
	},
	"Objective-C": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		// sonar.objc.file.suffixes is .m alone; Objective-C++ .mm is not analysed by default.
		Extensions: []string{".m"},
	},
	// sonar.plsql.file.suffixes (sql,pks,pkb): SonarQube gives .sql to PL/SQL by default.
	"PL/SQL": {
		LineComments:      []string{"--"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".sql", ".pks", ".pkb"},
	},
	"PHP": {
		LineComments:      []string{"//", "#"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".php", ".php3", ".php4", ".php5", ".phtml", ".inc"},
		// Measured against SonarQube: a line holding only an open or close tag is not
		// counted, while a tag sharing a line with code is.
		NonCodeLines: []string{"<?php", "<?PHP", "<?", "?>"},
	},
	// sonar.postgres.file.suffixes (pgsql,psql). .sql stays with PL/SQL, which owns it
	// by default in SonarQube.
	"PostgreSQL": {
		LineComments:      []string{"--"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".pgsql", ".psql"},
	},
	"PL/I": {
		LineComments:      []string{},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".pli"},
	},
	// Suffixes follow sonar.powershell.file.suffixes (ps1,psm1,psd1).
	"PowerShell": {
		LineComments:      []string{"#"},
		MultiLineComments: [][]string{{"<#", "#>"}},
		Extensions:        []string{".ps1", ".psm1", ".psd1"},
	},
	"Python": {
		LineComments:      []string{"#"},
		MultiLineComments: pythonMultiLineComments,
		Extensions:        []string{".py"},
		PythonSyntax:      true,
	},
	"RPG": {
		LineComments:      []string{"*"},
		MultiLineComments: [][]string{},
		Extensions:        []string{".rpg", ".rpgle", ".sqlrpgle"},
	},
	// sonar.r.file.suffixes also lists Rmd and rmd, but SonarQube reports no lines of code
	// for R Markdown - not even its R chunks - so those are deliberately left out.
	"R": {
		LineComments:      []string{"#"},
		MultiLineComments: [][]string{},
		Extensions:        []string{".r"},
	},
	"Ruby": {
		LineComments:      []string{"#"},
		MultiLineComments: [][]string{{"=begin", "=end"}},
		Extensions:        []string{".rb"},
	},
	"Rust": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".rs"},
	},
	"Scala": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".scala"},
	},
	"Sass": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".sass"},
		ReportAs:          "CSS",
	},
	"Scss": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".scss"},
		ReportAs:          "CSS",
	},
	"Shell": {
		LineComments:      []string{"#"},
		MultiLineComments: [][]string{},
		Extensions:        []string{".sh", ".bash"},
	},
	"Swift": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".swift"},
	},
	"Terraform": {
		LineComments:      []string{"#", "//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".tf"},
	},
	"T-SQL": {
		LineComments:      []string{"--"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".tsql"},
	},
	// SonarQube reports Twig under its html language, but a Twig comment is {# #}, which
	// the HTML entry does not know, so it is scanned with an entry of its own. Template
	// files also contain markup, so both forms are recognised here.
	"Twig": {
		LineComments:      []string{},
		MultiLineComments: [][]string{{"{#", "#}"}, {"<!--", "-->"}},
		Extensions:        []string{".twig"},
		ReportAs:          "HTML",
	},
	"TypeScript": {
		LineComments:      []string{"//"},
		MultiLineComments: [][]string{{"/*", "*/"}},
		Extensions:        []string{".ts", ".tsx", ".cts", ".mts"},
	},
	// .cls is a VB6 class module too, but SonarQube gives it to Apex, so VB6 leaves it.
	// "Vb" is SonarQube's name for VB6.
	"Vb": {
		LineComments:      []string{"'"},
		MultiLineComments: [][]string{},
		Extensions:        []string{".bas", ".frm", ".ctl"},
	},
	"VB.NET": {
		LineComments:      []string{"'"},
		MultiLineComments: [][]string{},
		Extensions:        []string{".vb"},
	},
	// SonarQube reports Vue under its js language (sonar.javascript.file.suffixes).
	"Vue": {
		LineComments:      []string{},
		MultiLineComments: [][]string{{"<!--", "-->"}},
		Extensions:        []string{".vue"},
		ReportAs:          "JavaScript",
	},
	"XML": {
		LineComments:      []string{},
		MultiLineComments: [][]string{{"<!--", "-->"}},
		Extensions:        []string{".xml", ".xsd", ".xsl", ".config"},
	},
	"YAML": {
		LineComments:      []string{"#"},
		MultiLineComments: [][]string{},
		Extensions:        []string{".yaml", ".yml"},
	},

	// --------------------------------------------------------- content-detected (IaC)
	//
	// SonarQube ships plain YAML and JSON analysis OFF (sonar.yaml.activate and
	// sonar.json.activate both default to false) but every IaC analyzer ON. So a stock
	// SonarQube bills a Kubernetes manifest and ignores the plain YAML beside it.
	// Reporting all .yaml as one language cannot match that, whichever way it is
	// counted, so these dialects are recognised from file content instead and reported
	// separately. They intentionally declare no extensions - see analyzer.RefineLanguage.
	//
	// SonarQube's own breakdown puts these lines under yaml and json. They have no ReportAs
	// on purpose: YAML and JSON are excluded from the totals by name, so grouping the
	// dialects under them would drop lines SonarQube does count.
	//
	// Comment syntax is inherited from the host format: # for YAML, none for JSON.
	"Ansible": {
		LineComments:      []string{"#"},
		MultiLineComments: [][]string{},
		Extensions:        []string{},
		ContentDetected:   true,
	},
	"Azure Pipelines": {
		LineComments:      []string{"#"},
		MultiLineComments: [][]string{},
		Extensions:        []string{},
		ContentDetected:   true,
	},
	"CloudFormation": {
		LineComments:      []string{"#"},
		MultiLineComments: [][]string{},
		Extensions:        []string{},
		ContentDetected:   true,
	},
	"GitHub Actions": {
		LineComments:      []string{"#"},
		MultiLineComments: [][]string{},
		Extensions:        []string{},
		ContentDetected:   true,
	},
	"Kubernetes": {
		LineComments:      []string{"#"},
		MultiLineComments: [][]string{},
		Extensions:        []string{},
		ContentDetected:   true,
	},
	// Azure Resource Manager templates are JSON, which has no comment syntax.
	"Azure Resource Manager": {
		LineComments:      []string{},
		MultiLineComments: [][]string{},
		Extensions:        []string{},
		ContentDetected:   true,
	},
}
