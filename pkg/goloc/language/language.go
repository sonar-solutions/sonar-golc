package language

type LanguageInfo struct {
	LineComments      []string
	MultiLineComments [][]string
	Extensions        []string

	// NonCodeLines are markup delimiters that carry no code when they sit on a line by
	// themselves, such as PHP's "<?php" and "?>". SonarQube does not count such a line
	// towards ncloc, so neither does GoLC. Matching is on the whole trimmed line: a
	// delimiter sharing a line with code (`<?php $a = 1;`) is still a line of code.
	NonCodeLines []string

	// ContentDetected marks a language that is never resolved from a file extension but
	// from the content of a file another language already claims - the IaC dialects of
	// YAML and JSON, which SonarQube analyses by default while plain YAML and JSON are
	// opt-in. Such a language has no Extensions.
	ContentDetected bool

	// JupyterNotebook marks a language whose files are notebooks: JSON documents in which
	// only the source of the code cells is counted, never the JSON itself.
	JupyterNotebook bool

	// PythonSyntax marks a language counted by the Python tokenizer rather than line by
	// line, because a docstring is a comment while any other triple-quoted string is code.
	PythonSyntax bool

	// CobolSyntax marks a language counted by column, because what a COBOL line means
	// depends on where in the line it stands.
	CobolSyntax bool

	// ReportAs is the language whose name the reports show, when SonarQube groups this one
	// under another: Scss is reported as CSS. The entry still supplies the comment syntax
	// its files are scanned with. Empty means the language is reported under its own name.
	ReportAs string
}

type Languages map[string]LanguageInfo

// ReportedName returns the name under which a language's lines appear in the reports.
func (l Languages) ReportedName(name string) string {
	if reportAs := l[name].ReportAs; reportAs != "" {
		return reportAs
	}

	return name
}
