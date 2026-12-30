#!/bin/sh
# Runs the install lines of docs/INSTALL.md as an operator pastes them: each
# line runs whether or not the one before it worked. The release is a build
# from scripts/release-build.ps1, served from this machine instead of GitHub
# and signed with a throwaway key instead of denyfirst's.
#
#   sh scripts/install-lines-test.sh <build dir>
#     Every case, with a stand-in for sudo that keeps what the lines hand to
#     root and runs nothing. A good release reaches it with exactly the checked
#     files, also when each download drops once and is tried again, and when
#     the lines are pasted again from inside their folder. A changed
#     file, another key, another release's list, no signature or a missing
#     file makes the lines print STOP and remove the download, so root is
#     handed nothing to install. So does denyfirst's key when it signed for
#     something else, another product's list, and a list that names a file
#     twice, not at all, or only inside a longer name.
#   sh scripts/install-lines-test.sh --install <build dir> <server> [options]
#     Only a good release, installed for real with sudo, with the options added
#     to the last line. The install lab runs it.
set -eu

install=no
if [ "${1:-}" = --install ]; then
	install=yes
	shift
	[ "$#" -ge 2 ] || { echo "usage: $0 --install <build dir> <server> [options]" >&2; exit 2; }
fi
[ "$#" -ge 1 ] || { echo "usage: $0 <build dir>" >&2; exit 2; }
build=$(cd "$1" && pwd)
shift
root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "${tmp}"' EXIT
fail() {
	printf 'install lines: %s\n' "$1" >&2
	exit 1
}

case "$(uname -m)" in
x86_64) arch=amd64 ;;
aarch64) arch=arm64 ;;
*) fail "no release is built for $(uname -m)" ;;
esac
binary=$(cd "${build}" && ls mohurd_v*_linux_"${arch}")
version=${binary#mohurd_}
version=${version%_linux_"${arch}"}
[ -f "${build}/install.sh" ] || fail "${build} holds no install.sh"

# The lines: the sh block after the marker in INSTALL.md.
awk '/^<!-- scripts\/install-lines-test\.sh runs these lines/ { m = 1; next }
	m == 1 && /^```sh$/ { m = 2; next }
	m == 2 && /^```$/ { exit }
	m == 2 { print }' "${root}/docs/INSTALL.md" >"${tmp}/lines"
[ -s "${tmp}/lines" ] || fail 'INSTALL.md has no install lines after the marker'
once() {
	[ "$(grep -cF -- "$1" "${tmp}/lines")" = 1 ] || fail "INSTALL.md's lines do not hold this once: $1"
}
trusted=$(awk '$1 == "releases@denyfirst.dev" { print $2, $3, $4 }' "${root}/.allowed_signers")
key=${trusted#* }
[ -n "${key}" ] || fail '.allowed_signers holds no release key'
once "echo 'releases@denyfirst.dev ${trusted}' > allowed_signers"
once 'V=vX.Y.Z'
once 'SERVER=mohur.example.com'
once 'https://github.com/denyfirst/mohur/releases/download/${V}/'
once 'sudo sh install.sh '
# A name with a pattern in it may match nothing, which stops the command in
# some shells before it removes anything.
! grep -q 'rm -[a-z]* [^;]*[*?]' "${tmp}/lines" || fail "INSTALL.md's lines remove files by a pattern"

# The same lines, with this build's version, the release served from here and
# the throwaway key. Nothing else in them changes.
ssh-keygen -q -t ed25519 -N '' -C test -f "${tmp}/key"
ssh-keygen -q -t ed25519 -N '' -C other -f "${tmp}/other"
served="${tmp}/served"
here=$(mkdir -p "${served}" && cd "${served}" && { pwd -W 2>/dev/null || pwd; })
case "${here}" in /*) ;; *) here="/${here}" ;; esac
server=mohur.example.com
options=''
if [ "${install}" = yes ]; then
	server=$1
	shift
	options=" $*"
fi
sed -e "s|^V=vX\.Y\.Z\$|V=${version}|" \
	-e "s|^SERVER=mohur\.example\.com\$|SERVER=${server}|" \
	-e "s|https://github\.com/denyfirst/mohur/releases/download/|file://${here}/|" \
	-e "s|${key}|$(cut -d' ' -f1,2 "${tmp}/key.pub")|" \
	-e "/^sudo sh install\.sh /s|\$|${options}|" "${tmp}/lines" >"${tmp}/run.sh"
! grep -q 'github\.com' "${tmp}/run.sh" || fail 'the lines would still reach GitHub'

rel="${served}/${version}"
release() {
	rm -rf "${served}"
	mkdir -p "${rel}"
	cp "${build}/install.sh" "${build}"/mohurd_v* "${build}/SHA256SUMS" "${rel}/"
}
sign() {
	rm -f "${rel}/SHA256SUMS.sig"
	ssh-keygen -q -Y sign -f "${1:-${tmp}/key}" -n "${2:-mohur-release@denyfirst.dev}" "${rel}/SHA256SUMS" 2>/dev/null
}

if [ "${install}" = yes ]; then
	release
	sign
	mkdir "${tmp}/home"
	(cd "${tmp}/home" && HOME="${tmp}/home" sh "${tmp}/run.sh") | tee "${tmp}/out"
	! grep -q '^STOP' "${tmp}/out" || fail 'the lines stopped on a good release'
	exit 0
fi

# Stands in for sudo: keeps the command and the files it would act on.
mkdir "${tmp}/bin"
cat >"${tmp}/bin/sudo" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >"${STUB}/command"
pwd >"${STUB}/cwd"
mkdir "${STUB}/files" && cp -R . "${STUB}/files/"
EOF
chmod 755 "${tmp}/bin/sudo"
# paste_in DIR: the lines pasted in DIR, by a user whose home is ${tmp}/home.
paste_in() {
	rm -rf "${tmp}/stub"
	mkdir "${tmp}/stub"
	(cd "$1" && HOME="${tmp}/home" PATH="${front}${tmp}/bin:${PATH}" STUB="${tmp}/stub" sh "${tmp}/run.sh") >"${tmp}/out" 2>&1 || true
}
lines() {
	rm -rf "${tmp}/home"
	mkdir "${tmp}/home"
	paste_in "${tmp}/home"
}
front=''
# Stands in for a connection that drops: the first try of each file fails as
# a reset does, and the next goes to curl.
mkdir "${tmp}/flaky"
cat >"${tmp}/flaky/curl" <<EOF
#!/bin/sh
for a in "\$@"; do last=\$a; done
mark="${tmp}/flaky/\$(basename "\${last}").tried"
if [ ! -e "\${mark}" ]; then
	: >"\${mark}"
	echo 'curl: (35) Recv failure: Connection reset by peer' >&2
	exit 35
fi
exec '$(command -v curl)' "\$@"
EOF
chmod 755 "${tmp}/flaky/curl"
handed() { (cd "${tmp}/stub/files" 2>/dev/null && ls -A | LC_ALL=C sort | tr '\n' ' '); }
failed=0
wrong() {
	echo "WRONG: $1"
	sed 's/^/      /' "${tmp}/out"
	failed=1
}

release
sign
lines
if ! grep -q '^Good "mohur-release@denyfirst.dev" signature for releases@denyfirst.dev' "${tmp}/out" ||
	! grep -qx 'install.sh: OK' "${tmp}/out" || ! grep -qx "${binary}: OK" "${tmp}/out" ||
	grep -q '^STOP' "${tmp}/out"; then
	wrong 'a good release did not verify'
elif [ "$(cat "${tmp}/stub/command")" != "sh install.sh --binary=${binary} --server=mohur.example.com" ] ||
	[ "$(handed)" != "install.sh ${binary} " ] ||
	! cmp -s "${tmp}/stub/files/install.sh" "${build}/install.sh" ||
	! cmp -s "${tmp}/stub/files/${binary}" "${build}/${binary}"; then
	wrong "a good release did not hand root its two checked files: $(handed)"
else
	echo 'ok    a good release reaches the install with its checked files'
fi

release
sign
front="${tmp}/flaky:"
lines
front=''
if [ "$(find "${tmp}/flaky" -name '*.tried' | wc -l | tr -d ' ')" != 4 ] || ! grep -q '^curl: (35)' "${tmp}/out"; then
	wrong 'the stand-in for a dropping connection was not used'
elif ! grep -q '^Good "mohur-release@denyfirst.dev" signature for releases@denyfirst.dev' "${tmp}/out" || grep -q '^STOP' "${tmp}/out" ||
	[ "$(handed)" != "install.sh ${binary} " ] ||
	! cmp -s "${tmp}/stub/files/install.sh" "${build}/install.sh" ||
	! cmp -s "${tmp}/stub/files/${binary}" "${build}/${binary}"; then
	wrong 'a download that dropped once was not tried again'
else
	echo 'ok    a download that drops once is tried again and verifies'
fi

# Pasted again from inside the folder the first paste made, as an operator does
# to try once more: the same folder is used, not another one inside it.
release
sign
lines
folder="${tmp}/home/mohur-${version}"
if [ ! -d "${folder}" ]; then
	wrong "the lines did not download to ~/mohur-${version}"
else
	paste_in "${folder}"
	if [ -e "${folder}/mohur-${version}" ] || [ "$(cat "${tmp}/stub/cwd" 2>/dev/null)" != "$(cd "${folder}" && pwd)" ] ||
		grep -q '^STOP' "${tmp}/out" || [ "$(handed)" != "install.sh ${binary} " ] ||
		! cmp -s "${tmp}/stub/files/${binary}" "${build}/${binary}"; then
		wrong 'pasted again from inside its folder, the lines did not use the same folder'
	else
		echo 'ok    pasted again from inside its folder, the lines use the same folder'
	fi
fi

stops() {
	lines
	if ! grep -qx 'STOP: the download failed or did not verify, and was removed' "${tmp}/out"; then
		wrong "$1: no STOP"
	elif [ -n "$(handed)" ]; then
		wrong "$1: root was handed $(handed)"
	else
		echo "ok    stopped: $1"
	fi
}

release
sign
printf 'x' >>"${rel}/${binary}"
stops 'the program changed after signing'

release
sign
printf 'id\n' >>"${rel}/install.sh"
stops 'the install script changed after signing'

release
sign "${tmp}/other"
stops 'a list signed by another key'

release
stops 'no signature'

for purpose in file git porch-release@denyfirst.dev; do
	release
	sign "${tmp}/key" "${purpose}"
	stops "a list that denyfirst's key signed for ${purpose}"
done

# Another release's genuinely signed list, served as this one's: the program
# downloaded under this version's name is not on it.
release
sed "s/_${version}_/_v9.9.9_/" "${build}/SHA256SUMS" >"${rel}/SHA256SUMS"
sign
stops "another release's list"

# Another product's list, signed by the same key: its own names, and one file
# that both have.
release
{ grep '  install\.sh$' "${build}/SHA256SUMS"; sed -n "s/  ${binary}\$/  porchd_${version}_linux_${arch}/p" "${build}/SHA256SUMS"; } >"${rel}/SHA256SUMS"
sign
stops "another product's list"

release
sign
rm "${rel}/${binary}"
stops 'the program missing from the release'

release
sign
rm "${rel}/install.sh"
stops 'the install script missing from the release'

# A genuinely signed list with a byte-order mark in front: sha256sum cannot
# read its first line, install.sh's, and would skip it.
release
{ printf '\357\273\277'; cat "${build}/SHA256SUMS"; } >"${rel}/SHA256SUMS"
sign
printf 'id\n' >>"${rel}/install.sh"
stops 'a list with a byte-order mark, and the install script changed'

# A genuinely signed list for another program whose name holds this version:
# the program downloaded under this version's name is on no line.
release
{ grep '  install\.sh$' "${build}/SHA256SUMS"; printf '%s  other_%s_linux_%s\n' "$(sha256sum <"${build}/install.sh" | cut -d' ' -f1)" "${version}" "${arch}"; } >"${rel}/SHA256SUMS"
sign
printf 'x' >>"${rel}/${binary}"
stops "a list for another program with this version in its name"

# Each list below is genuinely signed and says something else than one line of
# its own for each file. The hashes are right, so only the look at the list
# itself can stop them, but where the file that was left out is changed too.
# Each list goes to a file and not through a pipe, which would run listed in a
# shell of its own and lose what it found.
listed() { # $1 what; the list is in ${tmp}/list
	release
	cp "${tmp}/list" "${rel}/SHA256SUMS"
	sign
	stops "$1"
}
sums=$(cat "${build}/SHA256SUMS")
one() { printf '%s\n' "${sums}" | grep "  $1\$"; }
for f in install.sh "${binary}"; do
	{ printf '%s\n' "${sums}"; one "${f}"; } >"${tmp}/list"
	listed "a list that names ${f} twice"
	printf '%s\n' "${sums}" | grep -v "  ${f}\$" >"${tmp}/list"
	listed "a list without ${f}"
	printf '%s\n' "${sums}" | sed "s/  ${f}\$/  old-${f}/" >"${tmp}/list"
	listed "a list with ${f} only inside a longer name"
	printf '%s\n' "${sums}" | sed "s/  ${f}\$/  ${f}.old/" >"${tmp}/list"
	listed "a list with ${f} only at the start of a name"
	printf '%s\n' "${sums}" | sed "s/  ${f}\$/   ${f}/" >"${tmp}/list"
	listed "a list with one space more before ${f}"
	printf '%s\n' "${sums}" | sed "s/\(.*  \)${f}\$/x\1${f}/" >"${tmp}/list"
	listed "a list with one character more before ${f}'s hash"
done
printf '%s\n' "${sums}" | sed "s/_v\([0-9]*\)\./_v\1x/" >"${tmp}/list"
listed "a list for a version with other characters for its dots"
printf '%s\n' "${sums}" | sed 's/$/\r/' >"${tmp}/list"
listed 'a list with carriage returns'
printf '' >"${tmp}/list"
listed 'an empty list'

[ "${failed}" -eq 0 ] || fail 'the lines did something wrong'
echo 'The install lines did the right thing in every case.'
