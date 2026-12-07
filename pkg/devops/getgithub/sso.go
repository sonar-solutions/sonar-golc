package getgithub

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/go-github/v82/github"
)

// SSOAuthorizationError reports that GitHub refused a request because the access
// token is not authorized for the organization's SAML single sign-on.
//
// GitHub states this explicitly: the response is a 403 whose X-GitHub-SSO header
// starts with "required". Nothing else produces this error, so a mistyped
// organization or repository name (a plain 404) is never reported as an SSO problem.
type SSOAuthorizationError struct {
	Organization string
	// AuthorizeURL is the link GitHub returns for authorizing this token. GitHub
	// makes it expire after one hour. It is empty when GitHub sends no link.
	AuthorizeURL string
}

func (e *SSOAuthorizationError) Error() string {
	return fmt.Sprintf("Your GitHub token is not authorized for single sign-on (SAML) in organization '%s'. "+
		"On GitHub, go to Settings > Developer settings > Personal access tokens > Tokens (classic), "+
		"click Configure SSO next to this token and authorize it, then run GoLC again.", e.Organization)
}

// asSSOAuthorizationError returns an *SSOAuthorizationError when err is GitHub's
// SSO refusal, and false for every other error.
func asSSOAuthorizationError(err error, organization string) (*SSOAuthorizationError, bool) {
	var ghErr *github.ErrorResponse
	if !errors.As(err, &ghErr) || ghErr.Response == nil || ghErr.Response.StatusCode != http.StatusForbidden {
		return nil, false
	}
	// Header shape: "required; url=https://github.com/orgs/<org>/sso?authorization_request=..."
	parts := strings.Split(ghErr.Response.Header.Get("X-GitHub-SSO"), ";")
	if strings.TrimSpace(parts[0]) != "required" {
		return nil, false
	}
	ssoErr := &SSOAuthorizationError{Organization: organization}
	for _, p := range parts[1:] {
		if u, ok := strings.CutPrefix(strings.TrimSpace(p), "url="); ok {
			ssoErr.AuthorizeURL = u
		}
	}
	return ssoErr, true
}
