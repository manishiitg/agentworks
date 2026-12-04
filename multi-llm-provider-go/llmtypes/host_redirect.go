package llmtypes

import "errors"

// HostRedirect answers a coding agent's question or approval with the host's own instruction instead of the
// person's choice: the host sent it elsewhere (a worker chat's parent) and Text says what the agent does now.
// Adapters that can give the model text use Text; the others decline or cancel as for no answer.
type HostRedirect struct{ Text string }

func (r HostRedirect) Error() string { return r.Text }

// HostRedirectText is err's host instruction, when err is a HostRedirect.
func HostRedirectText(err error) (string, bool) {
	var redirect HostRedirect
	if errors.As(err, &redirect) && redirect.Text != "" {
		return redirect.Text, true
	}
	return "", false
}
