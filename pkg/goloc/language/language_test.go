package language

import "testing"

func TestReportedName(t *testing.T) {
	languages := Languages{
		"CSS":  {},
		"Scss": {ReportAs: "CSS"},
	}

	for name, want := range map[string]string{
		"CSS":     "CSS",
		"Scss":    "CSS",
		"Unknown": "Unknown",
	} {
		if got := languages.ReportedName(name); got != want {
			t.Errorf("ReportedName(%q) = %q, want %q", name, got, want)
		}
	}
}
