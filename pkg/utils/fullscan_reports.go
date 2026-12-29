package utils

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// The reports' file names, with a %s for what they cover. They get detached from the
// dashboard and emailed, so the name has to say whether the user changed what counts.
const (
	GlobalReportFile  = "GlobalReport_%s.pdf"
	RepositoryCSVFile = "RepositorySummary_%s.csv"

	FullScan  = "full-scan"
	Selection = "selection"
)

// WriteFullScanReports writes the PDF and the CSV of the whole scan into its results folder.
// What the user leaves out later does not touch them: those reports are downloads of the
// results page.
func WriteFullScanReports(directory string) error {
	write := func(name string, report func(io.Writer, string, ReportSelection) error) error {
		// Built in memory first, so a failure leaves no half-written report behind.
		var content bytes.Buffer
		if err := report(&content, directory, ReportSelection{}); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(directory, fmt.Sprintf(name, FullScan)), content.Bytes(), 0644)
	}
	return errors.Join(
		write(GlobalReportFile, WriteGlobalReport),
		write(RepositoryCSVFile, WriteRepositoryCSV),
	)
}
