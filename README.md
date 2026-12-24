# gh-actions-tree

A [GitHub CLI](https://cli.github.com/) extension that shows the GitHub Actions dependencies of a repository: its workflows, their jobs, the actions, reusable workflows and Docker images they use, and what those use in turn (composite actions, Docker actions and reusable workflows are followed recursively). For each dependency it tells you how it is pinned.

Everything is read through the GitHub REST API, using the authentication of `gh`.

## Install

```sh
gh extension install yagihash/gh-actions-tree
```

## Usage

```sh
gh actions-tree [--unpinned] [--repo OWNER/NAME] [--ref REF]
gh actions-tree --json [--repo OWNER/NAME] [--ref REF]
gh actions-tree --version
gh actions-tree --licenses
```

- Without `--json`, the dependencies are printed as a tree on stdout (see below).
- `--unpinned` shows only the unpinned dependencies and the workflows, jobs and pinned dependencies that lead to them. If nothing is unpinned it prints the header and `no unpinned dependencies`, and exits 0. It cannot be combined with `--json` (usage error, status 2).
- `--json` prints the dependencies as JSON on stdout instead (see "JSON format").
- While it reads from GitHub, a progress line (a spinner, the requests sent and the seconds passed) is drawn on stderr, only when stderr is a terminal. It is erased before anything else is printed; when stderr is redirected, nothing is drawn.
- `--repo OWNER/NAME` reads that repository instead of the one of the current directory.
- `--ref REF` reads a branch, tag or full commit SHA instead of the default.
- `--version` prints the version.
- `--licenses` prints the licenses of the code in the binary (the project's LICENSE first, then one `==== <module>@<version> ====` section per module). It has no tree or JSON form. A development build, which embeds nothing, prints "not available in this build" to stderr and exits 1.

### Tree output

```
example/app @ main (2000000)
├── .github/workflows/ci.yml
│   ├── job build
│   │   ├── actions/checkout@<40-hex> # v4.1.0  [sha]
│   │   ├── ! actions/setup-go@v5  [tag]
│   │   └── ! example/composite@main  [branch]
│   │       └── actions/cache@<40-hex>  [sha]
│   └── job deploy
│       └── ./.github/workflows/call.yml  [local]
```

The header is `<repository> @ <ref> (<first 7 characters of the commit>)`. Each dependency line is `uses` as written, then its pin in brackets (`[lockfile: <locked_ref>]` for a lockfile pin). Unpinned dependencies start with `! `, so they stand out without color. Under a dependency come what it uses in turn, then, for a reusable workflow, its jobs.

Colors (the 8 basic ANSI colors) are used when stdout is a terminal. They are off when output is piped, when `NO_COLOR` is set, or when `TERM=dumb`; `CLICOLOR` and `CLICOLOR_FORCE` are honored as in `gh`. Unpinned lines are red, jobs cyan, pinned labels green. The tree is drawn with box-drawing characters, or with `|--`, `` `-- `` and `|` when the locale (`LC_ALL`, `LC_CTYPE`, `LANG`, first one set) is not UTF-8.

### Which commit is read

| Invocation | Commit read | `ref` in the output |
|---|---|---|
| no `--repo`, no `--ref` | local `HEAD` of the current directory's git repository | the local branch name, or the commit SHA if `HEAD` is detached |
| `--repo`, no `--ref` | the default branch of that repository | the default branch name |
| `--ref REF` | `REF` | `REF` as given |

The commit is resolved once and every file is then read at that commit, so a moving branch cannot mix two states. With the local `HEAD`, only `git rev-parse` and `git symbolic-ref` run locally; the commit must exist on GitHub (otherwise push it or pass `--ref`).

### Exit status

- `0`: the tree or the JSON was printed. Local actions that could not be checked are listed on stderr (see "Pin detection").
- `1`: a dependency could not be followed, the API failed, or the tree is too large. Nothing is printed on stdout.
- `2`: a usage error.

A dependency cannot be followed when, for example, its repository, its ref or its action file does not exist, GitHub does not serve its repository (it is blocked or empty), a file is not valid YAML or uses a YAML merge key (`<<`, which GitHub Actions does not support), files use each other in a cycle or are nested more than 10 deep, or `uses:` holds an expression. Every such problem is listed on stderr, on a line of its own. A `.github/workflows` directory with 1,000 entries or more is a problem too, because GitHub lists only the first 1,000.

The API fails when a request gets an answer that says nothing about the dependencies (a rate limit, a server error, a token without access to an organization) or no answer within 30 seconds.

A tree is too large when it has more than 1,000,000 jobs and dependencies, or more than 256 MB of text in them. A few small files can describe such a tree by using each other many times; the limit keeps the time and the memory of a run within bounds when the repository is not one you trust.

### In GitHub Actions

What the tool prints comes from the files it reads, and the runner acts on workflow commands in the log of a step. So neither form of a command that a file may hold gets there as one: no text from a file starts a line (`::command::`), and `##[`, which the runner looks for anywhere in a line, is printed as `## [` in the tree and in messages. In the JSON it is written `\u0023#[`, which every JSON parser reads back as `##[`. A program that writes the JSON again (`jq`, for example) undoes this, so do not print its output in a step without a check of your own. The command syntaxes of other CI systems are not handled.

### Pin detection

A dependency counts as pinned (`"pinned": true`) when its `pin` is one of:

| `pin` | Meaning |
|---|---|
| `sha` | `uses:` is a full 40-character commit SHA |
| `lockfile` | a tag or branch, but `.github/workflows/actions.lock` pins its commit |
| `digest` | a Docker image with a `sha256:` digest |
| `local` | `./path` or `$/path`: the code of the same repository |
| `tag` | a tag (not pinned) |
| `branch` | a branch (not pinned) |
| `none` | a Docker image with neither tag nor digest, or one that cannot be resolved (an expression); or a `./path` action that is not in the commit (not pinned) |

A step's `./path` is a directory of the workspace, and an earlier step can put an action there that is not in the commit: a checkout of another repository with `path:`, a submodule, a build. What it holds is not known, so it is shown as `none`, without children, and listed on stderr as not checked. A mistake in the path looks the same. A `$/path` action or a local reusable workflow that is not in the commit cannot be followed, and the exit status is 1.

`actions.lock` is the [workflow dependency lockfile](https://docs.github.com/en/actions/concepts/security/workflow-dependency-lockfiles) made by `gh actions-lock`. It is read from the repository being inspected; a dependency is `lockfile`-pinned only when the workflow lists it. A name that is both a tag and a branch is an error when a lockfile exists, because GitHub Actions refuses it.

## JSON format

```json
{
  "schema_version": 1,
  "repository": "example/app",
  "ref": "main",
  "commit": "2000000000000000000000000000000000000001",
  "workflows": [
    {
      "path": ".github/workflows/ci.yml",
      "jobs": [
        {
          "id": "build",
          "dependencies": [
            {
              "kind": "action",
              "source": "step",
              "uses": "actions/checkout@<sha> # v4.1.0",
              "name": "actions/checkout",
              "ref": "<sha>",
              "version_comment": "v4.1.0",
              "commit": "<sha>",
              "pinned": true,
              "pin": "sha",
              "children": []
            }
          ]
        }
      ]
    }
  ]
}
```

Top level: `schema_version` (always `1`), `repository`, `ref`, `commit` and `workflows` (each with `path` and `jobs`; each job has `id` and `dependencies`). A repository without workflows gives `"workflows": []`. Order is deterministic: workflows by path, then jobs and steps in file order. Within a job: `container`, then `services` (sorted by id), then steps.

A dependency has these fields, in this order:

| Field | Meaning |
|---|---|
| `kind` | `action`, `local_action`, `reusable_workflow`, `local_reusable_workflow` or `docker_image` |
| `source` | where it was written: `step`, `job` (a job-level `uses:`), `container`, `service` or `runs_image` |
| `uses` | the string exactly as written, including a trailing comment |
| `name` | for actions and reusable workflows, `owner/repo[/path]`, or the path as written for a local one; for images, the name without `docker://`, tag and digest |
| `ref` | for actions, the ref; for images, the tag (empty when there is none) |
| `version_comment` | only when set: the version from a trailing comment such as `# v4.1.0`, reported for `sha` and `digest` pins |
| `commit` | only when set: the commit the action was resolved to and read at |
| `locked_ref` | only when set: the ref `actions.lock` records for it |
| `digest` | only when set: the image digest |
| `pinned` | boolean, true for `sha`, `lockfile`, `digest` and `local` |
| `pin` | see the table above |
| `children` | what this dependency uses in turn (composite steps, the image of a Docker action); always an array |
| `jobs` | only for reusable workflows: the called workflow's jobs, in the same shape as `workflows[].jobs` |

A Docker action that is built from a `Dockerfile` (`runs.image` names one, or the directory has a `Dockerfile` and no `action.yml`) has no children: the images that the `Dockerfile` is built from are not read.

`./path` in a step inside a remote action or workflow refers to the caller's workspace and cannot be resolved: it is a `local_action` with no children. A job-level `uses: ./.github/workflows/x.yml` in a remote workflow is followed in that workflow's repository, at the same commit, as GitHub does.

## Verifying a release

Every release asset (the raw binaries, the `.tar.gz` archives and the checksums file) has a build provenance attestation, and the release itself is immutable and carries a release attestation.

```sh
# Build provenance: built by this repository's release workflow
gh attestation verify gh-actions-tree_<tag>_<os>-<arch>[.exe] \
  --repo yagihash/gh-actions-tree \
  --signer-workflow yagihash/gh-actions-tree/.github/workflows/tagpr.yml

# Release attestation: the release and the asset are what was published
gh release verify <tag> --repo yagihash/gh-actions-tree
gh release verify-asset <tag> gh-actions-tree_<tag>_<os>-<arch>[.exe] --repo yagihash/gh-actions-tree

# Checksums (on macOS: shasum -a 256 -c)
sha256sum -c gh-actions-tree_<tag>_checksums.txt
```

Each release has, for linux/386, amd64, arm64, arm, darwin/amd64, arm64 and windows/386, amd64, arm64, a raw binary (named with a `.exe` suffix on Windows, which `gh extension install` downloads) and a `.tar.gz` with the binary, `LICENSE` and `THIRD_PARTY_LICENSES`.

## License

See [LICENSE](LICENSE). The licenses of the bundled dependencies are in `THIRD_PARTY_LICENSES` in each archive and are printed by `gh actions-tree --licenses`.
