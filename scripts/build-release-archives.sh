#!/usr/bin/env bash
# Build the release files into dist/ (used by the release jobs of tagpr.yml and by the release-build job of ci.yml on pull requests).
#
# Usage: scripts/build-release-archives.sh <version without v, for example 1.2.3>
#
# Per target (the 9 platforms of gh itself) it writes, with <tag> = v<version>:
#   gh-actions-tree_<tag>_<os>-<arch>[.exe]   the raw binary (`gh extension install` downloads the asset whose name ends in <os>-<arch>)
#   gh-actions-tree_<tag>_<os>-<arch>.tar.gz  the binary, LICENSE and THIRD_PARTY_LICENSES (its name does not end in <os>-<arch>, so gh ignores it)
# and one gh-actions-tree_<tag>_checksums.txt (sha256 of all of them).
#
# Nothing uses cgo: the binaries are static and are cross-built from one machine. Each target's LICENSE and THIRD_PARTY_LICENSES are also
# copied into internal/licenses/data/ before its build, so `gh actions-tree --licenses` prints what is in that target's archive.
#   - modules: the files named LICENSE*, LICENCE*, COPYING*, NOTICE* and PATENTS*
#   - the Go standard library: LICENSE and PATENTS of $(go env GOROOT)
# It fails when a module has no license file (nothing is shipped silently without one).
set -euo pipefail

ver="${1:?usage: build-release-archives.sh <version without v>}"
tag="v${ver}"
prog=gh-actions-tree
data=internal/licenses/data

goroot="$(go env GOROOT)"
# The official Go distribution has $GOROOT/LICENSE. Homebrew's Go puts it one level above GOROOT (libexec).
go_license=""
for d in "${goroot}" "${goroot}/.."; do
  if [ -f "${d}/LICENSE" ]; then go_license="${d}/LICENSE"; break; fi
done
if [ -z "${go_license}" ]; then
  echo "no LICENSE of Go found under ${goroot}" >&2
  exit 1
fi

# Stop the build when a linked dependency has a copyleft or an unknown license (the set that is linked differs per target).
# go-licenses categories (https://github.com/google/licenseclassifier):
#   restricted: GPL, LGPL, AGPL ...   reciprocal: MPL, EPL, CDDL ...   forbidden: no license, or a restricted use (CC-BY-NC ...)
#   unknown:    cannot be classified; check it by hand and, if it is fine, add the package to --ignore (the exception stays in this file's diff)
# The tool is installed for the host; it checks what builds for the target's GOOS/GOARCH.
# renovate: datasource=go depName=github.com/google/go-licenses/v2
go_licenses_version=v2.0.1
tools="$(mktemp -d "${TMPDIR:-/tmp}/gh-actions-tree-tools.XXXXXX")"
clean_data() { rm -rf "${data}/LICENSE" "${data}/THIRD_PARTY_LICENSES"; }
trap 'rm -rf "${tools}"; clean_data' EXIT
GOBIN="${tools}" go install "github.com/google/go-licenses/v2@${go_licenses_version}"

rm -rf build dist
mkdir -p dist

# os/arch[/GOARM], with the suffix that gh looks for.
targets="linux/386 linux/amd64 linux/arm64 linux/arm/6 darwin/amd64 darwin/arm64 windows/386 windows/amd64 windows/arm64"
host_goos="$(go env GOOS)"
host_goarch="$(go env GOARCH)"
smoke_done=0

for target in ${targets}; do
  IFS=/ read -r goos goarch goarm <<< "${target}"
  export GOOS="${goos}" GOARCH="${goarch}" CGO_ENABLED=0
  if [ -n "${goarm:-}" ]; then export GOARM="${goarm}"; else unset GOARM; fi
  ext=""
  if [ "${goos}" = "windows" ]; then ext=".exe"; fi
  suffix="${goos}-${goarch}"
  name="${prog}_${tag}_${suffix}"
  work="build/${name}"

  "${tools}/go-licenses" check ./cmd/gh-actions-tree --disallowed_types=forbidden,restricted,reciprocal,unknown

  mkdir -p "${work}/THIRD_PARTY_LICENSES/go"
  cp LICENSE "${work}/LICENSE"
  cp "${go_license}" "${work}/THIRD_PARTY_LICENSES/go/LICENSE"
  if [ -f "${goroot}/PATENTS" ]; then cp "${goroot}/PATENTS" "${work}/THIRD_PARTY_LICENSES/go/PATENTS"; fi
  go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}@{{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/gh-actions-tree | sort -u |
    while read -r mod dir; do
      dest="${work}/THIRD_PARTY_LICENSES/${mod}"
      mkdir -p "${dest}"
      found=0
      for f in "${dir}"/*; do
        case "$(basename "$f")" in
          LICENSE* | LICENCE* | COPYING* | NOTICE* | PATENTS*)
            cp "$f" "${dest}/"
            found=1
            ;;
        esac
      done
      if [ "${found}" -eq 0 ]; then
        echo "no license file in ${mod}" >&2
        exit 1
      fi
    done

  # The same files go into the binary.
  clean_data
  cp "${work}/LICENSE" "${data}/LICENSE"
  cp -R "${work}/THIRD_PARTY_LICENSES" "${data}/THIRD_PARTY_LICENSES"

  go build -trimpath -ldflags "-s -X main.version=${tag}" -o "${work}/${prog}${ext}" ./cmd/gh-actions-tree
  cp "${work}/${prog}${ext}" "dist/${name}${ext}"
  tar -C build -czf "dist/${name}.tar.gz" "${name}"

  # Run the host's binary once: the embedded licenses must be there, and the version must be the tag.
  if [ "${goos}" = "${host_goos}" ] && [ "${goarch}" = "${host_goarch}" ] && [ "${smoke_done}" -eq 0 ]; then
    if [ "$("${work}/${prog}${ext}" --version)" != "${tag}" ]; then
      echo "the binary of ${suffix} does not report ${tag}" >&2
      exit 1
    fi
    out="$("${work}/${prog}${ext}" --licenses)"
    if ! grep -q '^==== ' <<< "${out}"; then
      echo "the binary of ${suffix} has no embedded third-party licenses" >&2
      exit 1
    fi
    smoke_done=1
  fi
done

if [ "${smoke_done}" -eq 0 ]; then
  echo "the host (${host_goos}/${host_goarch}) is not one of the targets: the built binaries were not run" >&2
  exit 1
fi

sha256() { if command -v sha256sum > /dev/null; then sha256sum "$@"; else shasum -a 256 "$@"; fi; }
# Not written inside dist/ while the glob is read: the file would list itself.
(cd dist && sha256 ./* | sed 's# \./# #' > "../build/checksums.txt")
mv build/checksums.txt "dist/${prog}_${tag}_checksums.txt"
# 9 raw binaries, 9 archives and the checksums file.
n="$(find dist -type f | wc -l | tr -d ' ')"
if [ "${n}" -ne 19 ]; then
  echo "expected 19 files in dist/, found ${n}" >&2
  exit 1
fi
cat "dist/${prog}_${tag}_checksums.txt"
