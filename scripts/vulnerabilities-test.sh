#!/bin/sh
# Shows that vulnerabilities.sh reads what it says it reads, makes every look
# also after one that found something, and never passes for clean when a look
# did not work. go, npm, govulncheck, gh and git are stand-ins that write down
# how they were called, so nothing reaches a network. It also holds the lines
# of security-watch.yml that make the look a nightly one.
#
#   sh scripts/vulnerabilities-test.sh
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "${tmp}"' EXIT
mkdir "${tmp}/bin"

# Each stand-in writes down its name, its Go and what it was asked, and ends
# with what the case says, 0 by default.
stand_in() {
	cat >"${tmp}/bin/$1" <<-'END'
		#!/bin/sh
		me=$(basename "$0")
		[ "${me}" = gh ] || [ -z "${GH_TOKEN:-}" ] || echo "${me} has the token" >>"${ASKED}"
		echo "${me} [${GOTOOLCHAIN:-none}] $(basename "$(pwd)") $*" >>"${ASKED}"
	END
	cat >>"${tmp}/bin/$1"
	chmod +x "${tmp}/bin/$1"
}
stand_in go <<'END'
[ "$*" = 'env GOVERSION' ] && { echo "${GO_IS:-${GOTOOLCHAIN}}"; exit 0; }
exit "${GO:-0}"
END
stand_in govulncheck <<'END'
exit "${VULN:-0}"
END
stand_in npm <<'END'
case "$(basename "$(pwd)")" in client) exit "${APP:-0}" ;; *) exit "${PACK:-0}" ;; esac
END
stand_in gh <<'END'
[ "${GH:-0}" -eq 0 ] || exit "${GH}"
printf '%s' "${NEWEST-v1.2.3}"
END
# git makes the folder, and a checkout fills it with a release of another Go.
stand_in git <<'END'
case "$1" in
fetch) exit "${FETCH:-0}" ;;
checkout) mkdir client packaging packaging/windows; echo 'go 1.99.7' >go.mod ;;
rev-parse) echo 0123456789abcdef0123456789abcdef01234567 ;;
esac
END

# $1 is what it must end with, $2 the case, $3 a line that must be in what it
# asked or said, or with a ! in front one that must not; then its arguments.
# The cases run at the same time, each in a folder of its own.
cases=0
expect() {
	cases=$((cases + 1))
	one "${tmp}/${cases}" "$@" &
}
one() (
	dir=$1
	want=$2
	name=$3
	line=$4
	shift 4
	mkdir "${dir}" "${dir}/temp"
	: >"${dir}/asked"
	got=0
	(cd "${root}" && PATH="${tmp}/bin:${PATH}" ASKED="${dir}/asked" TMPDIR="${dir}/temp" GITHUB_REPOSITORY=denyfirst/mohur \
		sh scripts/vulnerabilities.sh "$@") >"${dir}/said" 2>&1 || got=$?
	cat "${dir}/asked" >>"${dir}/said"
	wrong=
	[ "${got}" -eq "${want}" ] || wrong="ended with ${got}, not ${want}"
	case "${line}" in
	!*) ! grep -qF -e "${line#!}" "${dir}/said" || wrong="${wrong} has: ${line#!}" ;;
	*) grep -qF -e "${line}" "${dir}/said" || wrong="${wrong} lacks: ${line}" ;;
	esac
	[ -z "$(ls -A "${dir}/temp")" ] || wrong="${wrong} left a folder behind"
	if [ -z "${wrong}" ]; then
		echo "ok    ${name}"
	else
		echo "WRONG ${name}: ${wrong}"
		sed 's/^/      /' "${dir}/said"
	fi >"${dir}/answer"
)
# The same with something set for the stand-ins.
given() {
	set_to=$1
	shift
	export "${set_to?}"
	expect "$@"
	unset "${set_to%%=*}"
}

go=$(sed -n 's/^go //p' "${root}/go.mod")
here=$(basename "${root}")

expect 0 "main is read as it stands here" "govulncheck [go${go}] ${here} ./cmd/... ./internal/... ./web/..." main
expect 0 "main's modules are checked" "go [go${go}] ${here} mod verify" main
expect 0 "anything known in the app counts on main" "npm [go${go}] client audit --package-lock-only --audit-level=low" main
expect 0 "so does what packs the app" "npm [go${go}] windows audit --package-lock-only --audit-level=low" main
expect 0 "main asks for no release" "!gh [" main

given NEWEST=v1.2.3 0 "the newest release is asked for, without drafts and candidates" \
	"release list --repo denyfirst/mohur --exclude-drafts --exclude-pre-releases --limit 1 --json tagName" release
expect 0 "its tag is fetched, and no branch of that name" \
	"fetch -q --depth 1 https://github.com/denyfirst/mohur.git +refs/tags/v1.2.3:refs/tags/v1.2.3" release
expect 0 "the tag is what is read" "checkout -q --detach refs/tags/v1.2.3" release
expect 0 "the server is read with the release's own Go" "govulncheck [go1.99.7] tmp." release
expect 0 "in a release, high and critical count in the app" "client audit --package-lock-only --audit-level=high" release
expect 0 "a release that is named" "+refs/tags/v0.1.0:refs/tags/v0.1.0" release v0.1.0
expect 0 "and no other is asked for" "!gh [" release v0.1.0
expect 0 "a candidate that is named" "+refs/tags/v0.3.0-rc1:refs/tags/v0.3.0-rc1" release v0.3.0-rc1
given GH_TOKEN=x 0 "what reads a release has no token" "!govulncheck has the token" release
given GH_TOKEN=x 0 "nor has what reads main" "!npm has the token" main
given NEWEST= 0 "no release yet" "No release is published yet" release
given NEWEST= 0 "and then nothing is read" "!govulncheck [" release

given GH=1 1 "GitHub does not answer" "did not say which release is the newest" release
given FETCH=128 1 "the tag does not come" "v1.2.3 could not be fetched" release
for bad in main v1.2 v1.2.3.4 V1.2.3 v1.2.3-beta v1.2.3-rc '-v1.2.3'; do
	expect 1 "the name '${bad}'" "is neither vX.Y.Z nor vX.Y.Z-rcN" release "${bad}"
done
for bad in 'v1.2.3 ' 'v1.2.3:x' 'v1.2.3$(id)' "v1.2.3
v1.2.4" '../v1.2.3'; do
	expect 1 "the name '${bad}'" "holds only letters, digits, dots and hyphens" release "${bad}"
	expect 1 "nothing is fetched for it" "!git [" release "${bad}"
done
given NEWEST='v1.2.3;id' 1 "a wrong name from GitHub" "holds only letters, digits, dots and hyphens" release

given GO=1 1 "the modules are not what go.sum says" "Module checksums: found something, or did not work (1)" main
given GO=1 1 "the server is read all the same" "govulncheck [" main
given VULN=3 1 "a known vulnerability in the server" "The server: found something, or did not work (3)" main
given VULN=1 1 "govulncheck stops" "The server: found something, or did not work (1)" main
given VULN=3 1 "the app is read all the same" "client audit" main
given APP=1 1 "a known vulnerability in the app" "The app: found something, or did not work (1)" main
given APP=1 1 "what packs it is read all the same" "windows audit" main
given PACK=1 1 "a known vulnerability in what packs the app" "What packs the app for Windows: found something, or did not work (1)" main
given VULN=3 1 "a known vulnerability in the release" "The server: found something, or did not work (3)" release
given APP=1 1 "one in the release's app" "The app: found something, or did not work (1)" release
given GO_IS=go1.2.3 1 "another Go than go.mod's" "the Go that go.mod names" main

expect 1 "nothing is asked for" "usage:"
expect 1 "something else is asked for" "usage:" branch
expect 1 "main with a tag" "main takes no tag" main v1.2.3

wait
right=0
n=0
while [ "${n}" -lt "${cases}" ]; do
	n=$((n + 1))
	cat "${tmp}/${n}/answer"
	! grep -q '^ok ' "${tmp}/${n}/answer" || right=$((right + 1))
done

# The workflow, line by line: $1 says what a line does, $2 is the whole line.
watch=${root}/.github/workflows/security-watch.yml
holds() {
	cases=$((cases + 1))
	if tr -d '\r' <"${watch}" | sed 's/^ *//' | grep -qxF -e "$2"; then
		echo "ok    $1"
		right=$((right + 1))
	else
		echo "WRONG $1: security-watch.yml lacks: $2"
	fi
}
holds "it runs every night" '- cron: "37 3 * * *"'
holds "and when a maintainer asks" 'workflow_dispatch:'
holds "it reads main and the newest release" 'where: [main, release]'
holds "what one finds does not stop the other" 'fail-fast: false'
holds "main is read" 'sh scripts/vulnerabilities.sh main'
# Any other release's answer would stand as the newest one's (main-checks.sh).
holds "the newest release is read, and no other" 'sh scripts/vulnerabilities.sh release'
holds "it has no rights but those it names" 'permissions: {}'
cases=$((cases + 1))
if grep -qE ': *write|continue-on-error|\|\| *true' "${watch}"; then
	echo "WRONG it can write, or a failure of it can pass"
else
	echo "ok    it can write nothing, and no failure of it passes"
	right=$((right + 1))
fi
# The scanner and Node are the ones CI uses: a version moved in one file only
# would let the two answer differently. pins-test.mjs holds Node's hash the same.
for pin in 'govulncheck@v[0-9.]*' 'node-v[0-9.]*-linux-x64.tar.xz'; do
	cases=$((cases + 1))
	mine=$(grep -o "${pin}" "${watch}" | sort -u)
	if [ -n "${mine}" ] && [ "${mine}" = "$(grep -o "${pin}" "${root}/.github/workflows/ci.yml" | sort -u)" ]; then
		echo "ok    the same ${mine} as in CI"
		right=$((right + 1))
	else
		echo "WRONG ${pin} is not what CI uses: ${mine:-nothing}"
	fi
done

[ "${right}" -eq "${cases}" ] || { echo "${right} of ${cases} cases are right" >&2; exit 1; }
echo "All ${cases} cases are right."
