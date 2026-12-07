package utils

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGetLogoPath_Missing(t *testing.T) {
	orig, _ := os.Getwd()
	tmp, err := os.MkdirTemp("", "logo_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.Chdir(orig)
		_ = os.RemoveAll(tmp)
	}()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}

	if got := GetLogoPath(); got != "" {
		t.Errorf("expected empty string when logo is absent, got %q", got)
	}
}

func TestGetLogoPath_PresentInCWD(t *testing.T) {
	orig, _ := os.Getwd()
	tmp, err := os.MkdirTemp("", "logo_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.Chdir(orig)
		_ = os.RemoveAll(tmp)
	}()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(tmp, "imgs"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "imgs", "Logob.png"), []byte("fake"), 0644); err != nil {
		t.Fatal(err)
	}

	got := GetLogoPath()
	if got == "" {
		t.Error("expected a non-empty path when logo exists in CWD")
	}
}

// The global report's dark header must get the reversed logo and the white
// per-repository pages the standard one, so the two lookups must not resolve to
// the same file.
func TestGetReversedLogoPath_DistinctFromStandardLogo(t *testing.T) {
	orig, _ := os.Getwd()
	tmp, err := os.MkdirTemp("", "logo_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.Chdir(orig)
		_ = os.RemoveAll(tmp)
	}()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}

	if got := GetReversedLogoPath(); got != "" {
		t.Errorf("expected empty string when the reversed logo is absent, got %q", got)
	}

	if err := os.MkdirAll(filepath.Join(tmp, "imgs"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Logob.png", "Logob-reversed.png"} {
		if err := os.WriteFile(filepath.Join(tmp, "imgs", name), []byte("fake"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	standard, reversed := GetLogoPath(), GetReversedLogoPath()
	if filepath.Base(reversed) != "Logob-reversed.png" {
		t.Errorf("GetReversedLogoPath() = %q, want a path to Logob-reversed.png", reversed)
	}
	if standard == reversed {
		t.Errorf("standard and reversed logo resolved to the same path %q", standard)
	}
}

// The shipped logos must be present in the repository's imgs/ folder, which the
// release and container builds copy next to the binaries.
func TestShippedLogosExist(t *testing.T) {
	for _, rel := range []string{logoRel, reversedLogoRel} {
		if _, err := os.Stat(filepath.Join("..", "..", rel)); err != nil {
			t.Errorf("%s is missing: %v", rel, err)
		}
	}
}
