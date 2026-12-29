package analyzer

import "testing"

func TestHoldsNoCodeFindsPHPTags(t *testing.T) {
	cases := []struct {
		name, content string
		noCode        bool
	}{
		{"a full tag", "<?php\n", false},
		{"a tag after HTML", "<p>\n<?= $a ?>\n", false},
		{"a short tag that ends the file", "<p><?", false},
		{"PHP after an XML declaration", "<?xml version=\"1.0\"?>\n<?php\n", false},
		{"a word that only starts like xml", "<?xmas", false},
		{"an XML declaration", "<?XML version=\"1.0\"?>\n", true},
		{"an XML declaration in UTF-16 LE", "<\x00?\x00x\x00m\x00l\x00 \x00", true},
		{"an XML declaration in UTF-16 BE", "\x00<\x00?\x00x\x00m\x00l\x00 ", true},
		{"a full tag in UTF-16 BE", "\x00<\x00?\x00p\x00h\x00p", false},
		{"no tag", "a < b ? c : d\n", true},
		{"an empty file", "", true},
	}
	dir := t.TempDir()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := holdsNoCode(writeFile(t, dir, "file.inc", c.content), "PHP"); got != c.noCode {
				t.Errorf("holdsNoCode = %v, want %v", got, c.noCode)
			}
		})
	}
}

// A file that cannot be read has to reach the scanner, which reports it. A folder opens
// without an error and fails on the first read, like a disk or network fault.
func TestHoldsNoCodeKeepsUnreadableFiles(t *testing.T) {
	for _, language := range []string{"PHP", "Apex"} {
		if holdsNoCode(t.TempDir(), language) {
			t.Errorf("an unreadable %s file was dropped without a warning", language)
		}
	}
}
