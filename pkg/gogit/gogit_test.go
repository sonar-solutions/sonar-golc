package gogit

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
)

// makeLocalRepo creates a throwaway local git repository with one commit on
// branch "master", so clones can be exercised fully offline.
func makeLocalRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "master")
	if err := os.WriteFile(filepath.Join(dir, "main.go"),
		[]byte("package main\n\nfunc main() {}\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	run("add", ".")
	run("commit", "-m", "init")
	return dir
}

// TestGetreposLocalClone clones a local repo into a configured work dir and
// verifies the clone lands there.
func TestGetreposLocalClone(t *testing.T) {
	repo := makeLocalRepo(t)
	work := t.TempDir()

	dst, err := Getrepos(repo, "master", "", work, 30*time.Second)
	if err != nil {
		t.Fatalf("Getrepos: %v", err)
	}
	if filepath.Dir(dst) != work {
		t.Errorf("clone landed in %q, want under %q", dst, work)
	}
	if _, err := os.Stat(filepath.Join(dst, "main.go")); err != nil {
		t.Errorf("expected cloned main.go, stat err=%v", err)
	}
}

// TestGetreposBadWorkDir verifies an unusable work dir is reported as an error
// (clear failure rather than a panic deep in the clone).
func TestGetreposBadWorkDir(t *testing.T) {
	// A file used as the work-dir parent makes MkdirAll fail.
	f := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(f, []byte("x"), 0644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if _, err := Getrepos("https://example.invalid/x.git", "master", "", filepath.Join(f, "sub"), 30*time.Second); err == nil {
		t.Error("expected error for unusable work dir, got nil")
	}
}

// TestGetreposCloneTimeout verifies that a clone which cannot complete in time
// returns a timeout error (rather than hanging) and leaves no temp clone behind.
// It points at a non-routable address so the connection stalls until the deadline.
func TestGetreposCloneTimeout(t *testing.T) {
	work := t.TempDir()

	// 198.51.100.0/24 (TEST-NET-2) is reserved and non-routable, so the TCP
	// connect blocks until our context deadline fires.
	_, err := Getrepos("https://198.51.100.1/some/repo.git", "master", "", work, 1*time.Second)
	if err == nil {
		t.Fatal("expected a timeout/clone error, got nil")
	}
	if !strings.Contains(err.Error(), "timed out") && !strings.Contains(err.Error(), "clone failed") {
		t.Errorf("expected a timeout or clone-failed error, got: %v", err)
	}

	// The partial/failed clone must not be left behind in the work dir.
	entries, rerr := os.ReadDir(work)
	if rerr != nil {
		t.Fatalf("read work dir: %v", rerr)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "gcloc-extract-") {
			t.Errorf("failed clone left temp dir behind: %s", e.Name())
		}
	}
}

// authRecordingServer answers every git request with 401 and records the
// Authorization header and URL credentials of the first one, so a test can check
// how Getrepos authenticated without needing a real git server.
func authRecordingServer(t *testing.T) (srv *httptest.Server, authHeader, urlUser *string) {
	t.Helper()
	var header, user string
	var once sync.Once
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() {
			header = r.Header.Get("Authorization")
			if u, _, ok := r.BasicAuth(); ok {
				user = u
			}
		})
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	return srv, &header, &user
}

// TestGetreposSendsBearerToken verifies that a bearer token reaches the server as
// an Authorization header, which is how Bitbucket Data Center accepts project and
// repository access tokens.
func TestGetreposSendsBearerToken(t *testing.T) {
	srv, header, user := authRecordingServer(t)

	_, err := Getrepos(srv.URL+"/scm/PRJ/repo.git", "main", "BBDC-abc/def+ghi", t.TempDir(), 10*time.Second)
	if err == nil {
		t.Fatal("expected the 401 to fail the clone")
	}
	if *header != "Bearer BBDC-abc/def+ghi" {
		t.Errorf("Authorization header = %q, want the bearer token", *header)
	}
	if *user != "" {
		t.Errorf("clone sent Basic credentials for user %q, want none", *user)
	}
}

// TestGetreposWithoutTokenKeepsURLCredentials verifies that an empty bearer token
// leaves authentication to the credentials embedded in the URL, as every platform
// other than Bitbucket Data Center relies on.
func TestGetreposWithoutTokenKeepsURLCredentials(t *testing.T) {
	srv, header, user := authRecordingServer(t)
	withCreds := strings.Replace(srv.URL, "http://", "http://someone:secret@", 1)

	if _, err := Getrepos(withCreds+"/org/repo.git", "main", "", t.TempDir(), 10*time.Second); err == nil {
		t.Fatal("expected the 401 to fail the clone")
	}
	if strings.HasPrefix(*header, "Bearer ") {
		t.Errorf("Authorization header = %q, want no bearer token", *header)
	}
	if *user != "someone" {
		t.Errorf("Basic user = %q, want the URL's user", *user)
	}
}

func TestBearerAuth(t *testing.T) {
	if got := bearerAuth(""); got != nil {
		t.Errorf("bearerAuth(\"\") = %v, want nil", got)
	}
	got, ok := bearerAuth("tok").(*githttp.TokenAuth)
	if !ok || got.Token != "tok" {
		t.Errorf("bearerAuth(\"tok\") = %#v, want a TokenAuth carrying the token", got)
	}
}
