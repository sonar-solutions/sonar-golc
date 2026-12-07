//go:build engine
// +build engine

package main

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/SonarSource-Demos/sonar-golc/pkg/devops/getgithub"
	"github.com/sirupsen/logrus"
)

// captureLogger returns a logger whose lines ("LEVEL message") land in buf.
func captureLogger(buf *bytes.Buffer) *logrus.Logger {
	l := logrus.New()
	l.SetOutput(buf)
	l.SetFormatter(&logrus.TextFormatter{DisableTimestamp: true, DisableQuote: true})
	return l
}

func TestLogGithubListErrorSSO(t *testing.T) {
	const link = "https://github.com/orgs/acme/sso?authorization_request=ABC"
	var buf bytes.Buffer
	ssoErr := &getgithub.SSOAuthorizationError{Organization: "acme", AuthorizeURL: link}

	logGithubListError(captureLogger(&buf), "acme", fmt.Errorf("listing: %w", ssoErr))

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected the link line then the error line, got %d lines:\n%s", len(lines), buf.String())
	}
	if !strings.Contains(lines[0], "level=info") || !strings.Contains(lines[0], link) {
		t.Errorf("first line should be the info line with the link, got %q", lines[0])
	}
	// The web UI shows the last line as the failure reason, so the error goes last.
	if !strings.Contains(lines[1], "level=error") || !strings.Contains(lines[1], ssoErr.Error()) {
		t.Errorf("last line should be the SSO error, got %q", lines[1])
	}
	if strings.Contains(buf.String(), "Error Get Info Repositories") {
		t.Errorf("SSO refusal must not also log the generic listing error:\n%s", buf.String())
	}
}

func TestLogGithubListErrorSSOWithoutLink(t *testing.T) {
	var buf bytes.Buffer
	logGithubListError(captureLogger(&buf), "acme", &getgithub.SSOAuthorizationError{Organization: "acme"})

	out := strings.TrimSpace(buf.String())
	if strings.Count(out, "\n") != 0 || !strings.Contains(out, "level=error") {
		t.Errorf("expected only the error line when GitHub sends no link, got:\n%s", out)
	}
}

func TestLogGithubListErrorOther(t *testing.T) {
	var buf bytes.Buffer
	logGithubListError(captureLogger(&buf), "acme", errors.New("connection refused"))

	out := buf.String()
	if !strings.Contains(out, "Error Get Info Repositories in organization 'acme'") || !strings.Contains(out, "connection refused") {
		t.Errorf("expected the generic listing error, got:\n%s", out)
	}
}
