package ghmint

# tagpr's token (.github/workflows/tagpr.yml, policy: tagpr). It names no app, so ghmint's default App gives it: its pushes
# start CI on the release pull request, which a GITHUB_TOKEN push does not.
issuer := "https://token.actions.githubusercontent.com"

permissions := {"contents": "write", "pull_requests": "write", "issues": "read"}

allowed_events := {"push", "workflow_dispatch"}

# The subject names the owner and the repository with their immutable IDs (repo:owner@<id>/name@<id>:...), so that a
# recycled name cannot satisfy it.
allow if {
	input.sub == "repo:yagihash@1553908/gh-actions-tree@1496627958:ref:refs/heads/main"
	input.event_name in allowed_events
	input.job_workflow_ref == "yagihash/gh-actions-tree/.github/workflows/tagpr.yml@refs/heads/main"
}
