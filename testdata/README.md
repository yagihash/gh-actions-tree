# Test data

`internal/fakeapi` is an `http.RoundTripper` that serves the GitHub REST API from
this directory. It is injected into go-gh, so tests never reach the network, and it
records every request.

## Layout

```
testdata/
  shared/repos/...             fake repositories every case can use (actions/checkout, ...)
  cases/<case>/
    case.yml                   what to run and what to expect
    expected.json              the exact JSON output (expect: json)
    expected.tree.txt          the plain tree: the same args without --json
    expected.unpinned.txt      the plain tree with --unpinned
    expected.tree.color.txt    (a few cases) the tree with colors
    expected.tree.ascii.txt    (a few cases) the tree with ASCII characters
    repos/<owner>/<repo>/      fake repositories of this case (overlaid on shared/)
      repo.json                {"default_branch": "main"}
      refs.yml                 tags:, heads:, annotated:
      files/<40-hex commit>/   the repository's files at that commit
```

A repository that has a file `throttle_once` answers its first request with `429` and `Retry-After: 0` (a secondary rate limit that one retry clears); one with `throttle_always` answers every request so. `Transport.Delays(seed, max)` makes responses late by a random time, so tests can run a case with the responses in another order.

A repository that has a file `rate_limited` answers every request with `403 {"message":"API rate limit exceeded"}` and `X-RateLimit-Remaining: 0`.

A repository that has a file `refuses.json` (`{"status": 451, "message": "..."}`) answers every request with that status and message, as GitHub does for a repository it does not serve. A repository that has a file `empty` has no commit: its `repo.json` is served, `contents` is `404 {"message":"This repository is empty."}` and every other path is `409 {"message":"Git Repository is empty."}`.

Directory names under `repos/` are lowercase; the transport lower-cases the
`owner/repo` of a request, as GitHub does.

A case's `repos/` is a layer over `shared/repos/`. The first layer that has a file
wins (a case's `refs.yml` replaces the shared one as a whole); a directory listing is
the union of both. Every case reads the target `example/app` through
`--repo example/app`; its default branch `main` is commit
`2000000000000000000000000000000000000001`. Commits are patterned (`1000...01`), and
the directory name is the SHA.

### `case.yml`

| Key | Meaning |
|---|---|
| `args` | command line arguments, without the program name (required) |
| `repo` | value of `GH_REPO` for the run; it names the repository like `--repo` |
| `remote` | `OWNER/NAME` of the GitHub remote of the local repository (cases that read the local HEAD) |
| `head` | `commit` and `branch` to put in a temporary `git init` repository; no `branch` means detached |
| `expect` | `json` (output equals `expected.json`, exit 0), `error` (exit 1, nothing on stdout) or `usage` (a usage error, exit 2) |
| `stderr_contains` | strings stderr must contain (required for `expect: error` and `expect: usage`) |
| `requests` | the exact number of requests the run makes (required, `0` is valid); a case also fails if any request is repeated |

Unknown keys are errors.

The tree goldens are written by `go test ./internal/cli -update` and reviewed by hand.
`expect: json` cases are also run without `--json` (and with `--unpinned`) and compared
with them; `expect: error` cases must also fail with exit 1 and an empty stdout without
`--json`.

### `refs.yml`

```yaml
tags:      {v1: <commit>}
heads:     {main: <commit>, release/v1: <commit>}
annotated: {v2: {tag_sha: <sha>, commit: <commit>}}   # an annotated tag (also served as a tag)
```

## Served paths

| Request | Answer |
|---|---|
| `GET /repos/o/r` | `repo.json` |
| `GET /repos/o/r/commits/{ref}` | `{"sha": ...}` for a branch, an annotated or lightweight tag, or a commit that has files (a branch wins over a tag, as on GitHub) |
| `GET /repos/o/r/git/ref/tags/{name}`, `.../heads/{name}` | the ref object (`type: tag` for an annotated tag) |
| `GET /repos/o/r/git/tags/{tag_sha}` | the annotated tag object, pointing at a commit |
| `GET /repos/o/r/contents/{path}?ref={commit}` | the file (raw with `Accept: application/vnd.github.raw`, else JSON with base64 content) or a directory listing |

Anything else is `404 {"message":"Not Found"}`. `contents` is served only for a full
commit SHA that has a `files/<sha>` directory, so a tool that reads at a moving ref
fails its test.

## Expected JSON

`expected.json` follows the agreed output format: `schema_version`, `repository`, `ref`,
`commit`, `workflows[]` (`path`, `jobs[]` with `id` and `dependencies[]`). A dependency
has `kind`, `source`, `uses` (as written, including a trailing comment), `name`, `ref`,
`version_comment`/`commit`/`locked_ref`/`digest` (only when set), `pinned`, `pin`,
`children` and, for reusable workflows, `jobs`. Local nodes have `ref: ""` and no `commit`.

An ambiguous name (both a tag and a branch) is an error whenever the repository being
read has an `actions.lock`, even if the lockfile has an entry; without a lockfile it is
a tag. A control character cannot appear in a comment test case, because the YAML
parser rejects it before the comment is read; stripping is a unit test.
