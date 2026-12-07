package getgithub

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// GitHub's real SSO refusal, as observed on github.com for a classic PAT that is
// not authorized for an organization enforcing SAML SSO.
const (
	ssoAuthorizeURL = "https://github.com/enterprises/acme/sso?authorization_request=ABC123"
	ssoHeader       = "required; url=" + ssoAuthorizeURL
	ssoBody         = `{"message":"Resource protected by organization SAML enforcement. You must grant your Personal Access token access to this organization."}`
)

func writeSSORefusal(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-GitHub-SSO", ssoHeader)
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(ssoBody))
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

// newSSOTestServer serves one route on the enterprise client's /api/v3 prefix
// and fails the test on any other call.
func newSSOTestServer(t *testing.T, path string, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/"+path, handler)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected GitHub API call: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func ssoTestConfig(server *httptest.Server, repos string) map[string]interface{} {
	return map[string]interface{}{
		"Url":           server.URL + "/",
		"AccessToken":   testToken,
		"Organization":  testOrgName,
		"Org":           true,
		"Repos":         repos,
		"Branch":        "",
		"Period":        float64(-1),
		"Stats":         false,
		"DefaultBranch": false,
		"Baseapi":       "",
		"Apiver":        testAPIVersion,
	}
}

func requireSSOError(t *testing.T, err error) *SSOAuthorizationError {
	t.Helper()
	var ssoErr *SSOAuthorizationError
	if !errors.As(err, &ssoErr) {
		t.Fatalf("expected *SSOAuthorizationError, got %T: %v", err, err)
	}
	if ssoErr.Organization != testOrgName {
		t.Errorf("Organization = %q, want %q", ssoErr.Organization, testOrgName)
	}
	return ssoErr
}

func TestAsSSOAuthorizationError(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
		wantSSO bool
		wantURL string
	}{
		{"403 with SSO required and link", func(w http.ResponseWriter, r *http.Request) {
			writeSSORefusal(w)
		}, true, ssoAuthorizeURL},
		{"403 with SSO required, no link", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-GitHub-SSO", "required")
			writeJSON(w, http.StatusForbidden, ssoBody)
		}, true, ""},
		{"403 without SSO header", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusForbidden, `{"message":"Must have admin rights to Repository."}`)
		}, false, ""},
		{"403 with partial-results header", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-GitHub-SSO", "partial-results; organizations=21955855")
			writeJSON(w, http.StatusForbidden, `{"message":"Forbidden"}`)
		}, false, ""},
		{"404 for a mistyped name", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusNotFound, `{"message":"Not Found"}`)
		}, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newSSOTestServer(t, "orgs/"+testOrgName, tt.handler)
			ctx, client := initializeGithubClient(ssoTestConfig(server, ""))
			_, _, err := client.Organizations.Get(ctx, testOrgName)
			if err == nil {
				t.Fatal("expected an error from the fake server, got nil")
			}

			ssoErr, ok := asSSOAuthorizationError(err, testOrgName)
			if ok != tt.wantSSO {
				t.Fatalf("asSSOAuthorizationError ok = %v, want %v (err: %v)", ok, tt.wantSSO, err)
			}
			if ok && ssoErr.AuthorizeURL != tt.wantURL {
				t.Errorf("AuthorizeURL = %q, want %q", ssoErr.AuthorizeURL, tt.wantURL)
			}
		})
	}

	t.Run("non-GitHub error", func(t *testing.T) {
		if _, ok := asSSOAuthorizationError(errors.New("dial tcp: connection refused"), testOrgName); ok {
			t.Error("a network error must not be reported as an SSO refusal")
		}
	})
}

func TestSSOAuthorizationErrorMessage(t *testing.T) {
	msg := (&SSOAuthorizationError{Organization: testOrgName, AuthorizeURL: ssoAuthorizeURL}).Error()
	for _, want := range []string{"single sign-on", "'" + testOrgName + "'", "Configure SSO", "run GoLC again"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q does not mention %q", msg, want)
		}
	}
	if strings.Contains(msg, "\n") {
		t.Errorf("message must stay on one log line so the web UI can show it, got %q", msg)
	}
}

func TestFetchAllRepositoriesSSORefusal(t *testing.T) {
	server := newSSOTestServer(t, "orgs/"+testOrgName+"/repos", func(w http.ResponseWriter, r *http.Request) {
		writeSSORefusal(w)
	})
	ctx, client := initializeGithubClient(ssoTestConfig(server, ""))

	repos, err := fetchAllRepositories(ctx, client, testOrgName, nil)
	if repos != nil {
		t.Errorf("expected no repositories, got %d", len(repos))
	}
	if got := requireSSOError(t, err); got.AuthorizeURL != ssoAuthorizeURL {
		t.Errorf("AuthorizeURL = %q, want %q", got.AuthorizeURL, ssoAuthorizeURL)
	}
}

func TestFetchSpecificRepositoriesStopsAtSSORefusal(t *testing.T) {
	calls := 0
	server := newSSOTestServer(t, "repos/"+testOrgName+"/", func(w http.ResponseWriter, r *http.Request) {
		calls++
		writeSSORefusal(w)
	})
	ctx, client := initializeGithubClient(ssoTestConfig(server, ""))

	repos, err := fetchSpecificRepositories(ctx, client, ssoTestConfig(server, "r1,r2,r3"))
	if repos != nil {
		t.Errorf("expected no repositories, got %d", len(repos))
	}
	requireSSOError(t, err)
	if calls != 1 {
		t.Errorf("expected to stop after the first refusal, got %d calls", calls)
	}
}

// Before this fix GetRepoGithubList dropped the listing error and returned nil,
// so the user only saw a generic "No Analysis performed".
func TestGetRepoGithubListReturnsSSORefusal(t *testing.T) {
	server := newSSOTestServer(t, "orgs/"+testOrgName+"/repos", func(w http.ResponseWriter, r *http.Request) {
		writeSSORefusal(w)
	})

	branches, err := GetRepoGithubList(ssoTestConfig(server, ""), "0", false)
	if len(branches) != 0 {
		t.Errorf("expected no branches, got %d", len(branches))
	}
	requireSSOError(t, err)
}
