package analyzer

import (
	"bufio"
	"os"
	"regexp"
	"strings"
)

// rePHPTag matches "<?php", "<?=" and "<?", but not the "<?xml" of an XML declaration. The
// optional NUL bytes are those of UTF-16 text.
var rePHPTag = regexp.MustCompile(`(?i)<\x00?\?\x00?([^x\x00]|x([^m]|m([^l]|\z)|\z)|\z)`)

// vb6ClassHeader opens every class module saved by Visual Basic 6.
const vb6ClassHeader = "VERSION 1.0 CLASS"

// holdsNoCode reports whether a file has the extension of a language but none of its code,
// in which case SonarQube counts no lines for it. An unreadable file is left to the scanner,
// which reports it.
func holdsNoCode(path, language string) bool {
	switch language {
	case "PHP":
		// .inc is also used by COBOL, C++ and others, and a .php file can be plain HTML.
		found, err := hasPHPTag(path)

		return err == nil && !found
	case "Apex":
		// VB6 classes share .cls with Apex. SonarQube gives the suffix to Apex, whose
		// analyzer cannot read them.
		head, ok := readHead(path)

		return ok && strings.HasPrefix(strings.ToUpper(head), vb6ClassHeader)
	default:
		return false
	}
}

// hasPHPTag reports whether a file opens PHP anywhere.
func hasPHPTag(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()

	return rePHPTag.MatchReader(bufio.NewReader(f)), nil
}
