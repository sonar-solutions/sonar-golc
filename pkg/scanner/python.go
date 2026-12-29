package scanner

import "strings"

// Python cannot be counted line by line. A triple-quoted string is a comment when it is a
// docstring and code everywhere else, and which of the two it is depends on where it stands
// in the program, not on how its line begins. So Python gets a small tokenizer of its own.
//
// The rule is SonarQube's: a line is code when a token touches it, except that every line of
// a docstring - the string that opens a module, class or function - is a comment, even when
// other code shares that line.

// pythonLine is what is known about one line of a Python file.
type pythonLine struct {
	code      bool
	comment   bool
	docstring bool
}

// pythonCounter walks a Python source once, marking its lines.
type pythonCounter struct {
	source string
	pos    int
	line   int
	lines  []pythonLine

	// depth is the number of brackets open. A newline inside brackets does not end a
	// statement, and a colon inside them does not end a header.
	depth int
	// atStart is true until the first token of a statement has been read.
	atStart bool
	// inFromImport is true within a "from x import ..." statement.
	inFromImport bool
	// inHeader is true between "class" or "def" and the colon that ends the header.
	inHeader bool
	// wantDocstring is true while the next statement is the first of a module, class or
	// function: the only place a docstring can be.
	wantDocstring bool
}

// countPython adds the lines of a Python source to result. opensModule says whether the
// source is a module of its own, which makes a string at its very top a docstring.
func countPython(source string, opensModule bool, result *scanResult) {
	source = strings.TrimPrefix(source, "\ufeff")
	texts := strings.Split(source, "\n")
	if texts[len(texts)-1] == "" {
		texts = texts[:len(texts)-1]
	}

	counter := &pythonCounter{
		source:        source,
		lines:         make([]pythonLine, len(texts)+1),
		atStart:       true,
		wantDocstring: opensModule,
	}
	for counter.pos < len(source) {
		counter.next()
	}

	for i, text := range texts {
		line := counter.lines[i]
		switch {
		case line.docstring:
			result.Comments++
		case line.code:
			result.CodeLines++
		case strings.TrimSpace(text) == "":
			result.BlankLines++
		case line.comment:
			result.Comments++
		}
		// Anything else is a line SonarQube puts in no category, such as a lone line
		// continuation, so it is left out of all three as NonCodeLines are.
	}
}

// next consumes one token, or one character that is not part of any.
func (c *pythonCounter) next() {
	char := c.source[c.pos]
	switch {
	case char == '\n':
		c.endLine()
	case char == ' ' || char == '\t' || char == '\r' || char == '\f':
		c.pos++
	case char == '\\' && c.continuesLine():
		c.skipContinuation()
	case char == '#':
		c.skipComment()
	case char == '"' || char == '\'':
		c.readStringStatement(c.pos)
	case isPythonWordChar(char):
		c.readWord()
	default:
		c.readSymbol(char)
	}
}

func (c *pythonCounter) endLine() {
	c.pos++
	c.line++
	if c.depth == 0 {
		c.atStart = true
		c.inHeader = false
		c.inFromImport = false
	}
}

// continuesLine reports whether the backslash at the current position ends its line.
func (c *pythonCounter) continuesLine() bool {
	rest := c.source[c.pos+1:]

	return strings.HasPrefix(rest, "\n") || strings.HasPrefix(rest, "\r\n")
}

// skipContinuation moves past a backslash and its newline without ending the statement.
func (c *pythonCounter) skipContinuation() {
	c.pos += strings.IndexByte(c.source[c.pos:], '\n') + 1
	c.line++
}

func (c *pythonCounter) skipComment() {
	c.lines[c.line].comment = true
	if end := strings.IndexByte(c.source[c.pos:], '\n'); end >= 0 {
		c.pos += end

		return
	}
	c.pos = len(c.source)
}

// readWord reads a name, keyword or number, or the string it turns out to be a prefix of.
func (c *pythonCounter) readWord() {
	start := c.pos
	for c.pos < len(c.source) && isPythonWordChar(c.source[c.pos]) {
		c.pos++
	}
	word := c.source[start:c.pos]

	if c.pos < len(c.source) && isPythonQuote(c.source[c.pos]) && isPythonStringPrefix(word) {
		c.readStringStatement(start)

		return
	}

	c.lines[c.line].code = true
	// "async def" is still a header: async leaves the statement at its start.
	if c.atStart && word == "async" {
		return
	}
	if c.atStart && (word == "def" || word == "class") {
		c.inHeader = true
	}
	if c.atStart && word == "from" {
		c.inFromImport = true
	}
	c.startStatement()
}

func (c *pythonCounter) readSymbol(char byte) {
	c.pos++
	// SonarQube drops the bracket that closes "from x import (...)" from its syntax tree,
	// so a line holding nothing else is not a line of code.
	if char != ')' || !c.inFromImport {
		c.lines[c.line].code = true
	}

	switch char {
	case '(', '[', '{':
		c.depth++
	case ')', ']', '}':
		c.depth = max(c.depth-1, 0)
	case ';':
		if c.depth == 0 {
			c.startStatement()
			c.atStart = true
			c.inFromImport = false

			return
		}
	case ':':
		if c.depth == 0 && c.inHeader {
			c.inHeader = false
			c.wantDocstring = true
			c.atStart = true

			return
		}
	}
	c.startStatement()
}

// startStatement records that the current statement has begun with something other than a
// docstring, so neither it nor a later one can be the docstring any more.
func (c *pythonCounter) startStatement() {
	c.atStart = false
	c.wantDocstring = false
}

// readStringStatement reads a string and, where a docstring may stand, decides whether it
// is one: the string, and any strings joined to it, must be the whole statement.
func (c *pythonCounter) readStringStatement(start int) {
	candidate := c.atStart && c.wantDocstring && c.depth == 0
	c.startStatement()

	docstring := c.readString(start)
	if !candidate {
		return
	}
	for c.skipToToken(); !c.endsStatement(); c.skipToToken() {
		start = c.pos
		if !c.atString() {
			return
		}
		docstring = append(docstring, c.readString(start)...)
	}
	for _, line := range docstring {
		c.lines[line].docstring = true
	}
}

// skipToToken moves past spaces and line continuations.
func (c *pythonCounter) skipToToken() {
	for c.pos < len(c.source) {
		switch char := c.source[c.pos]; {
		case char == ' ' || char == '\t' || char == '\r' || char == '\f':
			c.pos++
		case char == '\\' && c.continuesLine():
			c.skipContinuation()
		default:
			return
		}
	}
}

func (c *pythonCounter) endsStatement() bool {
	return c.pos >= len(c.source) || strings.IndexByte("\n;#", c.source[c.pos]) >= 0
}

// atString reports whether a string starts here, moving past its prefix if it has one.
func (c *pythonCounter) atString() bool {
	end := c.pos
	for end < len(c.source) && isPythonWordChar(c.source[end]) {
		end++
	}
	if end >= len(c.source) || !isPythonQuote(c.source[end]) {
		return false
	}
	if end > c.pos && !isPythonStringPrefix(c.source[c.pos:end]) {
		return false
	}
	c.pos = end

	return true
}

// readString reads the string whose opening quote is at the current position and whose
// prefix, if any, begins at start. It returns the lines that are a comment if the string
// proves to be a docstring: all of them, but only the first for an f-string, which
// SonarQube splits into several tokens and looks no further than the first.
func (c *pythonCounter) readString(start int) []int {
	formatted := strings.ContainsAny(c.source[start:c.pos], "fFtT")
	first := c.line
	c.skipString()

	lines := []int{first}
	for line := first + 1; line <= c.line && !formatted; line++ {
		lines = append(lines, line)
	}

	return lines
}

// skipString moves past the string whose opening quote is at the current position, marking
// every line it covers as code, blank ones included. A single-quoted string that is never
// closed ends with its line, so that a stray quote cannot swallow the rest of the file.
func (c *pythonCounter) skipString() {
	quote := c.source[c.pos : c.pos+1]
	if triple := strings.Repeat(quote, 3); strings.HasPrefix(c.source[c.pos:], triple) {
		quote = triple
	}
	c.lines[c.line].code = true
	c.pos += len(quote)

	for c.pos < len(c.source) {
		switch {
		case strings.HasPrefix(c.source[c.pos:], quote):
			c.pos += len(quote)

			return
		case c.source[c.pos] == '\\':
			c.pos++
			if strings.HasPrefix(c.source[c.pos:], "\r\n") {
				c.pos++
			}
			c.stepInString()
		case c.source[c.pos] == '\n' && len(quote) == 1:
			return
		default:
			c.stepInString()
		}
	}
}

// stepInString moves past one character of a string, following it onto the next line.
func (c *pythonCounter) stepInString() {
	if c.pos >= len(c.source) {
		return
	}
	if c.source[c.pos] == '\n' {
		c.line++
		c.lines[c.line].code = true
	}
	c.pos++
}

func isPythonQuote(char byte) bool {
	return char == '"' || char == '\''
}

// isPythonWordChar reports whether char belongs to a name or number. Every byte of a
// non-ASCII character does: Python allows them in names, and nothing else here cares.
func isPythonWordChar(char byte) bool {
	return char == '_' || char >= 0x80 ||
		(char >= '0' && char <= '9') || (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z')
}

// isPythonStringPrefix reports whether word, right before a quote, is part of the string.
func isPythonStringPrefix(word string) bool {
	return len(word) <= 2 && strings.Trim(word, "rRbBuUfFtT") == ""
}
