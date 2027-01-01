# Changelog

## [v0.4.1](https://github.com/yagihash/gh-actions-tree/compare/v0.4.0...v0.4.1) - 2027-01-01

### Dependencies
- chore(deps): update songmu/tagpr action to v1.22.1 by @renovate[bot] in https://github.com/yagihash/gh-actions-tree/pull/52
- chore(deps): update yagihash/actions action to v0.4.2 by @renovate[bot] in https://github.com/yagihash/gh-actions-tree/pull/55

## [v0.4.0](https://github.com/yagihash/gh-actions-tree/compare/v0.3.2...v0.4.0) - 2026-12-24

### Bug Fixes
- Read files as GitHub does, and handle untrusted input safely by @yagihash in https://github.com/yagihash/gh-actions-tree/pull/51
### Dependencies
- chore(deps): replace actions/attest-build-provenance action with actions/attest v4.2.2 by @renovate[bot] in https://github.com/yagihash/gh-actions-tree/pull/45
- chore(deps): pin go module directive to 1.27.5 by @renovate[bot] in https://github.com/yagihash/gh-actions-tree/pull/44
- chore(deps): update yagihash/actions action to v0.4.0 by @renovate[bot] in https://github.com/yagihash/gh-actions-tree/pull/46
### Other changes
- chore: stop managing this repository with cage by @yagihash in https://github.com/yagihash/gh-actions-tree/pull/41
- ci: follow the rename of jactionlint to arbitre by @yagihash in https://github.com/yagihash/gh-actions-tree/pull/43
- Remove cicd-sensor/cicd-sensor-action by @yagihash in https://github.com/yagihash/gh-actions-tree/pull/49
- chore(renovate): stop updating fixtures under testdata/ by @yagihash in https://github.com/yagihash/gh-actions-tree/pull/50

## [v0.3.2](https://github.com/yagihash/gh-actions-tree/compare/v0.3.1...v0.3.2) - 2026-12-15

### Bug Fixes
- fix: gate, target and progress-line follow-ups from #31-#35 by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/39

## [v0.3.1](https://github.com/yagihash/gh-actions-tree/compare/v0.3.0...v0.3.1) - 2026-12-15

### Bug Fixes
- fix: boundary checks in the CLI and walker by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/34
- fix: follow ./ reusable workflow calls in remote workflows by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/37
- fix: report YAML merge keys as a problem by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/38
### Other changes
- fix: small clean-ups from review follow-ups by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/35

## [v0.3.0](https://github.com/yagihash/gh-actions-tree/compare/v0.2.0...v0.3.0) - 2026-12-15

### Features
- feat: walk dependencies in parallel (8 in flight) by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/31
- feat: wait out secondary rate limits, test any response order by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/32
- feat: show a progress line on stderr while reading from GitHub by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/33
### Other changes
- test: exact request counts in the fake API by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/28
- refactor: one shared per-run fetch layer by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/30

## [v0.2.0](https://github.com/yagihash/gh-actions-tree/compare/v0.1.0...v0.2.0) - 2026-12-15

### Features
- feat: add colors and terminal detection for the tree by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/25
- feat: print the tree by default and add --unpinned by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/26
### Bug Fixes
- fix: look up sub-path actions in the lockfile by repository by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/27
### Other changes
- feat: sanitize the Document once at the boundary by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/22
- feat: add the tree renderer and --unpinned pruning by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/24

## [v0.1.0](https://github.com/yagihash/gh-actions-tree/commits/v0.1.0) - 2026-12-15

### Features
- feat: add the CLI foundation (flags, repository and commit resolution) by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/6
- feat: add the JSON output types and encoder by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/7
- feat: add the uses and docker reference parsers by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/9
- feat: embed licenses, add --licenses and the release build script by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/12
- feat: add the workflow and action.yml parsers by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/10
- feat: add the actions.lock parser and lookup by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/11
- feat: print workflows and their direct dependencies with --json by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/18
- feat: follow composite, docker and local actions by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/19
- feat: follow reusable workflows and remove pending.txt by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/20
### Bug Fixes
- fix: tighten boundary checks in the uses, dockerref, workflow and lockfile parsers by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/17
### Other changes
- ci: set up cage (ghmint policies, auto-merge, tagpr with a ghmint token) by @yagihash in https://github.com/yagihash/gh-actions-tree/pull/3
- test: add fake REST API and first golden cases by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/4
- test: add remaining golden cases by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/5
- test: make the fake API's test data checks strict and cover testdata/shared by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/8
- ci: add the release-build job and fix ci.yml filters by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/13
- ci: build, attest and publish releases in tagpr.yml by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/14
- feat: add the ref resolver by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/15
- feat: add the pin decision by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/16
- docs: add README by @yagihash-cage-developer[bot] in https://github.com/yagihash/gh-actions-tree/pull/21
