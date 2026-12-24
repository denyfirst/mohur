#!/bin/sh
# Looks for known vulnerabilities in what this repository builds:
#   sh scripts/vulnerabilities.sh main              this checkout
#   sh scripts/vulnerabilities.sh release [tag]     the newest release, or that one
#
# security-watch.yml runs both every night. A release keeps the modules, the
# Go and the Electron it was built with: an update on main fixes nothing on a
# server that runs the release, so the release is read too.
#
# It needs go, npm and govulncheck, and gh to find the newest release. It ends
# with 0 when nothing is known, and with 1 when something is or when a look
# did not work: a look that stops half way must not pass for a clean one.
set -eu

refuse() {
	echo "::error::$*" >&2
	exit 1
}

where=${1:-}
tag=${2:-}
case "${where}" in
main) [ -z "${tag}" ] || refuse "main takes no tag." ;;
release)
	if [ -z "${tag}" ]; then
		tag=$(gh release list --repo "${GITHUB_REPOSITORY}" --exclude-drafts --exclude-pre-releases \
			--limit 1 --json tagName --jq '.[0].tagName // ""') || refuse "GitHub did not say which release is the newest."
		if [ -z "${tag}" ]; then
			echo "No release is published yet: there is nothing to read."
			exit 0
		fi
	fi
	# Its characters first: grep reads a name with a line break in it line by
	# line, and one good line would be enough.
	case "${tag}" in
	*[!A-Za-z0-9.-]*) refuse "a release tag holds only letters, digits, dots and hyphens." ;;
	esac
	printf '%s\n' "${tag}" | grep -Eqx 'v[0-9]+\.[0-9]+\.[0-9]+(-rc[0-9]+)?' ||
		refuse "'${tag}' is neither vX.Y.Z nor vX.Y.Z-rcN."
	source=$(mktemp -d)
	trap 'rm -rf "${source}"' EXIT
	git init -q "${source}"
	cd "${source}"
	git fetch -q --depth 1 "https://github.com/${GITHUB_REPOSITORY}.git" "+refs/tags/${tag}:refs/tags/${tag}" ||
		refuse "${tag} could not be fetched."
	git checkout -q --detach "refs/tags/${tag}"
	;;
*) refuse "usage: $0 main | release [tag]" ;;
esac
# Nothing below needs the token that asked for the release.
unset GH_TOKEN
echo "Reading ${tag:-main} at commit $(git rev-parse HEAD)."

# The Go the files are built with, never the runner's: its standard library is
# read too.
GOTOOLCHAIN="go$(sed -n 's/^go //p' go.mod)"
export GOTOOLCHAIN
[ "$(go env GOVERSION)" = "${GOTOOLCHAIN}" ] || refuse "this is not ${GOTOOLCHAIN}, the Go that go.mod names."

# Every look is made, also after one that found something.
failed=0
look() {
	said=$1
	shift
	echo "::group::${said}"
	status=0
	"$@" || status=$?
	echo "::endgroup::"
	[ "${status}" -eq 0 ] || {
		echo "::error::${said}: found something, or did not work (${status}). Read its lines above." >&2
		failed=1
	}
}
audit() { (cd "$1" && npm audit --package-lock-only "--audit-level=$2"); }

look "Module checksums" go mod verify
look "The server" govulncheck ./cmd/... ./internal/... ./web/...
if [ "${where}" = main ]; then
	# Whatever is known is repaired here, however small.
	look "The app" audit client low
	look "What packs the app for Windows" audit packaging/windows low
else
	# Only a new release repairs a release: what is worth one is high or
	# critical, as in CI. The rest is printed.
	look "The app" audit client high
fi
exit "${failed}"
