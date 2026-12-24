package apierr

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/cli/go-gh/v2/pkg/api"
)

func httpErr(status int, msg string) error {
	return fmt.Errorf("wrapped: %w", &api.HTTPError{StatusCode: status, Message: msg})
}

func TestMissing(t *testing.T) {
	for status, want := range map[int]bool{404: true, 422: true, 403: false, 409: false, 451: false, 500: false} {
		if got := Missing(httpErr(status, "x")); got != want {
			t.Errorf("Missing(%d) = %v", status, got)
		}
	}
	if Missing(errors.New("dial tcp: timeout")) || Missing(nil) {
		t.Error("an error without a status is not a missing thing")
	}
}

func TestUnavailable(t *testing.T) {
	tests := []struct {
		status int
		msg    string
		want   string
		ok     bool
	}{
		{451, "Repository unavailable due to DMCA takedown.", "HTTP 451: Repository unavailable due to DMCA takedown.", true},
		{451, "", "HTTP 451", true},
		{403, "Repository access blocked", "HTTP 403: Repository access blocked", true},
		{409, "Git Repository is empty.", "HTTP 409: Git Repository is empty.", true},
		{409, "two\nlines\x1b[31m", "HTTP 409: two lines[31m", true},
		// Every other 403 is about the token or a rate limit, not about the repository.
		{403, "API rate limit exceeded for user ID 1.", "", false},
		{403, "Resource protected by organization SAML enforcement.", "", false},
		{403, "You have exceeded a secondary rate limit.", "", false},
		{403, "", "", false},
		{404, "Not Found", "", false},
		{500, "Server Error", "", false},
	}
	for _, tc := range tests {
		got, ok := Unavailable(httpErr(tc.status, tc.msg))
		if got != tc.want || ok != tc.ok {
			t.Errorf("Unavailable(%d %q) = %q, %v; want %q, %v", tc.status, tc.msg, got, ok, tc.want, tc.ok)
		}
	}
	if _, ok := Unavailable(errors.New("dial tcp: timeout")); ok {
		t.Error("an error without a status says nothing about the repository")
	}
}

func TestWrapIsOneLineAndKeepsTheCause(t *testing.T) {
	u, _ := url.Parse("https://api.github.com/repos/o/r")
	cause := &api.HTTPError{StatusCode: http.StatusBadGateway, Message: "first\n::error::second", RequestURL: u}
	err := Wrap(cause)
	var he *api.HTTPError
	if !errors.As(err, &he) || he != cause {
		t.Fatalf("the cause is lost: %v", err)
	}
	want := Prefix + ": HTTP 502: first (https://api.github.com/repos/o/r) ::error::second"
	if err.Error() != want {
		t.Errorf("got  %q\nwant %q", err.Error(), want)
	}
}
