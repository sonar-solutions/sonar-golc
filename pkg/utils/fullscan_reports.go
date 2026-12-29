package utils

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// The reports' file names, with a %s for what ReportFileName fills in: whose code was
// counted, when, and whether the user changed what counts. The files get detached from the
// dashboard and emailed, so the name has to say it.
const (
	GlobalReportFile  = "GoLC_%s.pdf"
	RepositoryCSVFile = "GoLC_%s_repositories.csv"

	FullScan  = "full-scan"
	Selection = "selection"
)

// maxOwnerLength keeps a long list of GitLab groups from making a name no disk accepts: the
// limit is usually 255 bytes, and a letter takes up to four.
const maxOwnerLength = 50

// ReportFileName names a report of the scan in directory. pattern is GlobalReportFile or
// RepositoryCSVFile, and scope is FullScan or Selection. The date is the scan's and not the
// download's, so the same figures always carry the same one.
func ReportFileName(pattern, directory, scope string) string {
	// Without the scan's totals the name still says what the file is and what it covers.
	info, err := readGlobalInfoFromFile(filepath.Join(directory, "GlobalReport.json"))
	if err != nil {
		return fmt.Sprintf(pattern, scope)
	}
	var parts []string
	for _, part := range []string{reportOwner(info), fileNamePart(info.ScanDate), scope} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return fmt.Sprintf(pattern, strings.Join(parts, "_"))
}

// reportOwner is the organization as a file name can hold it, or the platform when the scan
// was not limited to one.
func reportOwner(info Globalinfo) string {
	for _, name := range []string{info.Organization, PlatformLabel(info.DevOpsPlatform), "Local folders"} {
		if owner := fileNamePart(name); owner != "" {
			return owner
		}
	}
	return ""
}

// fileNamePart replaces everything but letters, digits, dots, hyphens and underscores with a
// hyphen: a GitLab group is a path, and several are separated by commas.
func fileNamePart(name string) string {
	words := strings.FieldsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsDigit(r) && !strings.ContainsRune("._-", r)
	})
	part := []rune(strings.Join(words, "-"))
	return strings.Trim(string(part[:min(len(part), maxOwnerLength)]), "._-")
}

// PlatformLabel names a DevOps platform the way its users know it. Empty for local folders.
func PlatformLabel(devOps string) string {
	switch devOps {
	case "github":
		return "GitHub"
	case "gitlab":
		return "GitLab"
	case "bitbucket":
		return "Bitbucket Cloud"
	case "bitbucket_dc":
		return "Bitbucket Data Center"
	case "azure":
		return "Azure DevOps"
	default:
		return ""
	}
}

// WriteFullScanReports writes the PDF and the CSV of the whole scan into its results folder.
// What the user leaves out later does not touch them: those reports are downloads of the
// results page.
func WriteFullScanReports(directory string) error {
	write := func(pattern string, report func(io.Writer, string, ReportSelection) error) error {
		// Built in memory first, so a failure leaves no half-written report behind.
		var content bytes.Buffer
		if err := report(&content, directory, ReportSelection{}); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(directory, ReportFileName(pattern, directory, FullScan)), content.Bytes(), 0644)
	}
	return errors.Join(
		write(GlobalReportFile, WriteGlobalReport),
		write(RepositoryCSVFile, WriteRepositoryCSV),
	)
}
