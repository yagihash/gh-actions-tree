// Package apierr tells the answers of the GitHub API that are about one repository or one
// path (they are problems of a dependency) from the failures of the API itself.
package apierr

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/yagihash/gh-actions-tree/internal/output"
)

// Prefix begins the message of a failure of the API itself.
const Prefix = "GitHub API error (not a problem of the dependencies)"

// Wrap marks err as a failure of the API itself, and makes its message one safe line: it
// holds text that GitHub sent.
func Wrap(err error) error {
	return output.LineError(fmt.Errorf("%s: %w", Prefix, err))
}

// Missing reports whether GitHub answered that what was asked for is not there: 404, or
// 422 for a name that it cannot be.
func Missing(err error) bool {
	var he *api.HTTPError
	return errors.As(err, &he) && (he.StatusCode == http.StatusNotFound || he.StatusCode == http.StatusUnprocessableEntity)
}

// blocked is the message of the 403 that GitHub gives for a repository it has disabled.
const blocked = "Repository access blocked"

// Unavailable reports whether GitHub answered that it does not serve the repository at
// all, and gives its words for it: the repository is blocked (451, or 403 with the message
// of a disabled repository) or it is empty (409). Nobody can read such a repository, so a
// dependency on it cannot be followed; another token or a later try would not help.
func Unavailable(err error) (string, bool) {
	var he *api.HTTPError
	if !errors.As(err, &he) {
		return "", false
	}
	switch {
	case he.StatusCode == http.StatusUnavailableForLegalReasons, he.StatusCode == http.StatusConflict,
		he.StatusCode == http.StatusForbidden && he.Message == blocked:
	default:
		return "", false
	}
	if he.Message == "" {
		return fmt.Sprintf("HTTP %d", he.StatusCode), true
	}
	return fmt.Sprintf("HTTP %d: %s", he.StatusCode, output.Line(he.Message)), true
}
