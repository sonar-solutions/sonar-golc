package scanner

import "testing"

// Every want below is what SonarQube Server 2026.6 Data Center reported (ncloc and
// comment_lines) for the same source on 2026-12-29, unless the case says otherwise.
func TestCountPythonMatchesSonarQube(t *testing.T) {
	tests := []struct {
		name     string
		source   string
		code     int
		comments int
	}{
		{"docstrings of a module, classes and functions are comments, other strings are code", `#!/usr/bin/env python
"""
Module docstring
on several lines
"""
import os


class A:
    """One line."""

    def f(self):
        '''
        Function docstring.

        With a blank line.
        '''
        return 1

    def g(self):
        r"""Raw docstring
        continues."""
        text = """
        assigned string

        # not a comment
        """
        """A bare string that is not a docstring."""
        return text


X = {"a": """x
y""", 'b': 'it''s # fine'}
`, 14, 13},
		{"a docstring sharing a line with its header takes the whole line", "def f(): \"\"\"same line doc\"\"\"\n\ndef g():\n    # comment first\n    \"\"\"doc after comment\"\"\"\n    pass\n\nasync def h():\n    b\"\"\"bytes\"\"\"\n    f\"\"\"f-string {1}\n    no doc\"\"\"\n\nx = 1; \"\"\"not doc\"\"\"\n\"\"\"also\nnot doc\"\"\"\nq = \"\"\"a\"\"\" + \"\"\"\nb\n\"\"\"\nlong = \"one \\\n  two\"\n\"\" \"concat\"\n", 14, 4},
		{"joined strings, one-line classes and headers over several lines", "\"\"\"first\"\"\" \"second\"\nclass B: pass\nclass C(\n    object,\n):\n    \"plain quotes docstring\"\n    x = [\n        \"\"\"el\"\"\",\n\n        1,\n    ]\n", 8, 2},
		{"only the first line of an f-string docstring is a comment", "def f():\n    f\"\"\"formatted {1}\n    doc\"\"\"\n    return 1\n", 3, 1},
		{"a string in brackets is not a docstring", "def f():\n    (\"\"\"paren\n    doc\"\"\")\n    return 1\n", 4, 0},
		{"a string that is part of an expression is not a docstring", "def f():\n    \"\"\"doc\"\"\".strip()\n    return 1\n\nclass A(object): x = 1; \"\"\"no\"\"\"\n", 4, 0},
		{"brackets and colons in a header do not end it", "def f(a: int = {\"k\": 1}[\"k\"]) -> \"str\":\n    \"\"\"doc\n\n    more\"\"\"\n    if a:\n        \"\"\"bare\n        string\"\"\"\n    return 1\n", 5, 3},
		{"the bracket closing a from-import is not code on its own", "from a import (\n    b,\n)\nfrom c import (\n    d\n)\nfrom e import (f,\n    g)\n\nx = (\n    1,\n)\n", 9, 0},
		{"code or a comment after that bracket still counts", "from a import (\n    b,\n)  # why\nfrom c import (\n    d,\n); y = 1\n", 5, 1},
		{"a lone line continuation is in no category", "x = 1 + \\\n    2\n\\\ny = 3\n", 3, 0},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var got scanResult
			countPython(test.source, true, &got)
			if got.CodeLines != test.code || got.Comments != test.comments {
				t.Errorf("got %d code and %d comment lines, want %d and %d",
					got.CodeLines, got.Comments, test.code, test.comments)
			}
		})
	}
}

// Source that SonarQube cannot parse has no reference count. It must still be counted
// without running past the end or letting one stray quote swallow the rest of the file.
func TestCountPythonSurvivesBrokenSource(t *testing.T) {
	tests := []struct {
		name   string
		source string
		code   int
	}{
		{"empty", "", 0},
		{"only an unclosed quote after code", "x = '", 1},
		{"trailing backslash", "x = 1\\", 1},
		{"backslash at the end of an open string", "x = '\\", 1},
		{"unclosed single quote", "x = 'oops\n# comment\ny = 1\n", 2},
		{"unclosed triple quote", "x = \"\"\"oops\n\ny = 1", 3},
		{"unbalanced brackets", ")]}\nx = (\n", 2},
		{"windows line endings", "def f():\r\n    \"\"\"doc\r\n    more\"\"\"\r\n\r\n    return 'a\\\r\nb'\r\n", 3},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var got scanResult
			countPython(test.source, true, &got)
			if got.CodeLines != test.code {
				t.Errorf("got %d code lines, want %d", got.CodeLines, test.code)
			}
		})
	}
}
