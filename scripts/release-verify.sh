#!/bin/sh
# Checks a downloaded Mohur release against a build of its tag:
#   1. denyfirst's release key signed SHA256SUMS;
#   2. the release holds exactly the files on that list, with those hashes;
#   3. BUILD names the tag, commit, Go and build script of that build, and the
#      signed list is, byte for byte, BUILD's line and the list the build wrote.
#
#   sh scripts/release-verify.sh <release dir> <build dir> [allowed signers]
#
# The build dir is what scripts/release-build.ps1 wrote for the tag. The
# allowed signers default to this checkout's .allowed_signers. The Reproduce
# workflow runs it for every published release, and anyone can run it too.
set -eu

[ "$#" -ge 2 ] && [ "$#" -le 3 ] || { echo "usage: $0 <release dir> <build dir> [allowed signers]" >&2; exit 2; }
release=$1
build=$2
signers=${3:-$(dirname "$0")/../.allowed_signers}

refuse() {
	echo "REFUSED: $*" >&2
	exit 1
}

[ -f "${release}/SHA256SUMS" ] || refuse "the release has no SHA256SUMS."
[ -f "${release}/SHA256SUMS.sig" ] || refuse "the release has no SHA256SUMS.sig."
[ -f "${build}/SHA256SUMS" ] && [ -s "${build}/BUILD" ] || refuse "${build} holds no build."
[ -f "${release}/BUILD" ] || refuse "the release does not say how it was built: it has no BUILD."

# 1. The signature, with the identity and purpose denyfirst signs releases for.
if ! said=$(ssh-keygen -Y verify -f "${signers}" -I releases@denyfirst.dev -n mohur-release@denyfirst.dev \
	-s "${release}/SHA256SUMS.sig" <"${release}/SHA256SUMS" 2>&1); then
	echo "${said}" >&2
	refuse "SHA256SUMS is not signed by denyfirst's release key."
fi
echo "${said}"

# 2. Exactly the listed files, each with its hash. A file on the release but
# not on the list would reach people unchecked.
listed=$(awk '{ print $2 }' "${release}/SHA256SUMS" | LC_ALL=C sort)
present=$(cd "${release}" && ls -A | { grep -vx -e SHA256SUMS -e SHA256SUMS.sig || true; } | LC_ALL=C sort)
if [ "${listed}" != "${present}" ]; then
	printf 'On the list:\n%s\nIn the release:\n%s\n' "${listed}" "${present}" >&2
	refuse "the release's files are not the ones on its list."
fi
(cd "${release}" && sha256sum --check --strict --quiet SHA256SUMS) ||
	refuse "a file in the release does not have its listed hash."

# 3. Built as the tag is built here, from the same commit by the same script,
# and then three lines about the runner, which nothing here can check.
ours=$(wc -l <"${build}/BUILD")
if ! head -n "${ours}" "${release}/BUILD" | cmp -s - "${build}/BUILD"; then
	LC_ALL=C tr -cd '\n -~' <"${release}/BUILD" | diff -u - "${build}/BUILD" >&2 || true
	refuse "BUILD is not of this tag as it is built here."
fi
tail -n "+$((ours + 1))" "${release}/BUILD" | LC_ALL=C awk '
	NR == 1 && /^goroot \/[A-Za-z0-9\/@._-]+$/ { good++ }
	NR == 2 && /^runner Linux [A-Z0-9]+$/ { good++ }
	NR == 3 && /^workflow [0-9]+$/ { good++ }
	END { exit !(NR == 3 && good == 3) }' || refuse "BUILD holds something other than what the workflow writes."
cat "${release}/BUILD"

# The same bytes as the build of the tag: its list, after BUILD's own line.
if ! { printf '%s  BUILD\n' "$(sha256sum <"${release}/BUILD" | cut -d' ' -f1)" && cat "${build}/SHA256SUMS"; } | cmp -s - "${release}/SHA256SUMS"; then
	diff -u "${release}/SHA256SUMS" "${build}/SHA256SUMS" >&2 || true
	refuse "the release is not what its tag builds."
fi
echo "OK: the release is signed, complete, and the same bytes its tag builds."
