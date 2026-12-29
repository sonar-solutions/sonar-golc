package utils

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReportFileName(t *testing.T) {
	const date = "2026-12-29"
	for name, tc := range map[string]struct {
		info Globalinfo
		want string
	}{
		"organization":           {Globalinfo{Organization: "SonarSource", DevOpsPlatform: "github", ScanDate: date}, "GoLC_SonarSource_2026-12-29_full-scan.pdf"},
		"subgroup":               {Globalinfo{Organization: "acme/platform", DevOpsPlatform: "gitlab", ScanDate: date}, "GoLC_acme-platform_2026-12-29_full-scan.pdf"},
		"several groups":         {Globalinfo{Organization: "acme, other", DevOpsPlatform: "gitlab", ScanDate: date}, "GoLC_acme-other_2026-12-29_full-scan.pdf"},
		"all groups":             {Globalinfo{DevOpsPlatform: "gitlab", ScanDate: date}, "GoLC_GitLab_2026-12-29_full-scan.pdf"},
		"platform of many words": {Globalinfo{DevOpsPlatform: "bitbucket_dc", ScanDate: date}, "GoLC_Bitbucket-Data-Center_2026-12-29_full-scan.pdf"},
		"local folders":          {Globalinfo{DevOpsPlatform: "file", ScanDate: date}, "GoLC_Local-folders_2026-12-29_full-scan.pdf"},
		"path and quotes":        {Globalinfo{Organization: `../"a\b"`, ScanDate: date}, "GoLC_a-b_2026-12-29_full-scan.pdf"},
		"accents":                {Globalinfo{Organization: "Société Générale", ScanDate: date}, "GoLC_Société-Générale_2026-12-29_full-scan.pdf"},
		"date with a path":       {Globalinfo{Organization: "acme", ScanDate: "../2026/12"}, "GoLC_acme_2026-12_full-scan.pdf"},
		"no date":                {Globalinfo{Organization: "acme"}, "GoLC_acme_full-scan.pdf"},
		"very long": {Globalinfo{Organization: strings.Repeat("group,", 100), ScanDate: date},
			"GoLC_" + strings.Repeat("group-", 8) + "gr_2026-12-29_full-scan.pdf"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			data, err := json.Marshal(tc.info)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "GlobalReport.json"), data, 0644); err != nil {
				t.Fatal(err)
			}
			if got := ReportFileName(GlobalReportFile, dir, FullScan); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}

	// The longest name there can be still fits the usual limit of 255 bytes.
	dir := t.TempDir()
	data, _ := json.Marshal(Globalinfo{Organization: strings.Repeat("𠀀", 100), ScanDate: date})
	if err := os.WriteFile(filepath.Join(dir, "GlobalReport.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
	if got := ReportFileName(RepositoryCSVFile, dir, FullScan); len(got) > 255 {
		t.Errorf("%d bytes: %q", len(got), got)
	}

	if got := ReportFileName(RepositoryCSVFile, t.TempDir(), Selection); got != "GoLC_selection_repositories.csv" {
		t.Errorf("without the scan's totals: got %q", got)
	}
}
