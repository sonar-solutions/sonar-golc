package scanner

import (
	"regexp"
	"strings"
)

// Columns of fixed-format COBOL, counted from zero. Columns 1-6 hold a sequence number or a
// change tag and columns 73-80 an identification, so neither is ever code. Column 7 is the
// indicator: "*" or "/" there makes the whole line a comment.
const (
	cobolIndicator = 6
	cobolEnd       = 72
	cobolTabWidth  = 8
)

var (
	// cobolFreeFormat recognises free-format source, where code may start in column 1: a
	// division header inside the sequence area, or the directive that switches format.
	cobolFreeFormat = regexp.MustCompile(`(?im)^ {0,5}(ID|IDENTIFICATION|ENVIRONMENT|DATA|PROCEDURE)\s+DIVISION\b` +
		`|^\s*>>\s*SOURCE\b.*\bFREE\b|^\s*\$\s*SET\b.*SOURCEFORMAT.*\bFREE\b`)

	cobolCopy    = regexp.MustCompile(`(?i)^COPY(\s|$)`)
	cobolCopyEnd = regexp.MustCompile(`\.(\s|$)`)

	// cobolListing matches the statements that only lay out the printed listing.
	cobolListing = regexp.MustCompile(`(?i)^((EJECT|SKIP[123])\s*\.?$|TITLE\s+['"])`)
)

// countCobol adds the lines of a COBOL source to result. SonarQube counts neither a COPY
// statement, over however many lines it runs, nor a listing statement such as EJECT. They
// are not comments either, so they are left out of every count.
func countCobol(source string, result *scanResult) {
	if source == "" {
		return
	}

	free := cobolFreeFormat.MatchString(source)
	inCopy := false

	for _, line := range strings.Split(strings.TrimSuffix(source, "\n"), "\n") {
		code, isComment := cobolCode(line, free)
		switch {
		case isComment:
			result.Comments++
		case code == "":
			result.BlankLines++
		case inCopy || cobolCopy.MatchString(code):
			inCopy = !cobolCopyEnd.MatchString(code)
		case !cobolListing.MatchString(code):
			result.CodeLines++
		}
	}
}

// cobolCode returns the part of a line that can hold code, trimmed, and whether the line is
// a comment.
func cobolCode(line string, free bool) (string, bool) {
	if free {
		code := strings.TrimSpace(line)

		return code, strings.HasPrefix(code, "*")
	}

	columns := expandTabs(line)
	if len(columns) <= cobolIndicator {
		return "", false
	}
	if indicator := columns[cobolIndicator]; indicator == '*' || indicator == '/' {
		return "", true
	}
	code := strings.TrimSpace(string(columns[cobolIndicator:min(len(columns), cobolEnd)]))

	return code, strings.HasPrefix(code, "*>")
}

// expandTabs returns the characters of a line with every tab replaced by the spaces up to
// the next tab stop, so that an index is a column.
func expandTabs(line string) []rune {
	columns := make([]rune, 0, len(line))
	for _, char := range line {
		if char != '\t' {
			columns = append(columns, char)
			continue
		}
		columns = append(columns, ' ')
		for len(columns)%cobolTabWidth != 0 {
			columns = append(columns, ' ')
		}
	}

	return columns
}
