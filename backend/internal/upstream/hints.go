package upstream

import (
	"regexp"
	"strings"

	"github.com/Exorails/exorails/backend/internal/model"
)

var (
	credWords    = regexp.MustCompile(`(?i)\b(api[ _-]?keys?|access tokens?|sign[ -]?in|log[ -]?in|account required|requires? an? account|authenticat\w*|authoriz\w*|oauth|credentials?|connect your|api tokens?|bearer token)\b`)
	authToolName = regexp.MustCompile(`(?i)(auth|login|sign[_-]?in|connect|token|credential|api[_-]?key|session)`)
)

// CredentialHint looks at a tool list for signs that calls need a
// credential the server did not ask for at tools/list time (aggregator
// gateways, per-user OAuth started by a tool, keys passed as arguments).
// It returns a short customer-facing note, or "".
func CredentialHint(tools []model.ToolSnapshot) string {
	var names []string
	hits := 0
	for _, t := range tools {
		if !credWords.MatchString(t.Name + " " + t.Description) {
			continue
		}
		hits++
		if authToolName.MatchString(t.Name) && len(names) < 3 {
			names = append(names, t.Name)
		}
	}
	switch {
	case hits == 0:
		return ""
	case len(names) > 0:
		return "listed without a credential; the server handles sign-in through its own tools (" + strings.Join(names, ", ") + ")"
	default:
		return "listed without a credential; some tools say they need an account or a key at call time"
	}
}
