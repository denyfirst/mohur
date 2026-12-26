#!/bin/sh
# Runs the two statements of docs/RELEASING.md that push a release tag, the
# dry run's and the release's, as they are written there. A pushed tag stays
# for ever, so each pushes only to this repository at GitHub, by every address
# a push goes to, and only a tag on the commit GitHub's main is on at that
# moment, whatever the main here holds. Anywhere else, and where GitHub does
# not answer, it says STOP and pushes nothing:
#
#   - from another product's folder, from one with a name like this one's, from
#     a host with a name like GitHub's, from a copy in a folder, and from a
#     folder with no address at all;
#   - where only the address a push goes to is another, or one of two is;
#   - a tag that was there already, on an older commit, and one never made;
#   - a tag on a commit that only the main here holds: made there by mistake,
#     on no branch of GitHub, and git pull does not say so;
#   - a tag made before somebody else's merge;
#   - a tag on a commit whose checks are not green, made by hand after the
#     statement before this one had said STOP. What answers for them here is a
#     stand-in: main-checks-test.mjs has the real one.
#
#   sh scripts/release-push-test.sh
#
# PowerShell gets each statement on its input, a line at a time, as its window
# does: Windows PowerShell on Windows, where a release is tagged, and pwsh, or
# what PWSH names, elsewhere. The addresses are GitHub's own. Folders of this
# test stand in for GitHub, behind an ssh of its own, and what goes by https
# meets a proxy that is not there, so nothing reaches a network. The statement
# is the same in every denyfirst product; the stand-in is Rootwell's.
set -eu
here=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "${tmp}"' EXIT
shell=${PWSH:-pwsh}
if command -v cygpath >/dev/null 2>&1; then
	tmp=$(cygpath -m "${tmp}")
	shell=powershell.exe
fi

# No setting of the person who runs this, their signing key least of all.
: >"${tmp}/gitconfig"
GIT_CONFIG_GLOBAL="${tmp}/gitconfig" GIT_CONFIG_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0
export GIT_CONFIG_GLOBAL GIT_CONFIG_NOSYSTEM GIT_TERMINAL_PROMPT
unset HTTPS_PROXY HTTP_PROXY ALL_PROXY https_proxy http_proxy all_proxy
git config --global user.name Maintainer
git config --global user.email maintainer@example.invalid
git config --global init.defaultBranch main
git config --global http.proxy http://127.0.0.1:9

# What git runs in place of ssh: the program GitHub would run there, on the
# folder of that name.
cat >"${tmp}/ssh.sh" <<'EOF'
[ "$1" = git@github.com ] || exit 1
program=${2%% *} path=${2#*\'}
path=${path%\'}
exec git "${program#git-}" "${HUB}/${path#/}"
EOF
HUB="${tmp}/hub" GIT_SSH_VARIANT=simple GIT_SSH_COMMAND="sh '${tmp}/ssh.sh'"
export HUB GIT_SSH_VARIANT GIT_SSH_COMMAND

# Each statement, whole, from its first line to its last.
tr -d '\r' <"${here}/docs/RELEASING.md" |
	awk -v out="${tmp}/push" '/^if \("\$\(git remote get-url/ { on = 1; n++ }
	on { print >(out n) }
	/^} else { git push/ { on = 0 }'
tag_of() { sed -n 's/^} else { git push origin \(v[0-9.]*\(-rc[0-9]*\)\{0,1\}\) }$/\1/p' "${tmp}/$1" 2>/dev/null || true; }
dry=$(tag_of push1)
release=$(tag_of push2)
# The two are the same but for the tag, so what is tried on one holds for both.
if [ -z "${release}" ] || [ "${dry}" != "${release}-rc1" ] || [ -e "${tmp}/push3" ] ||
	[ "$(sed "s/${dry}/${release}/g" "${tmp}/push1")" != "$(cat "${tmp}/push2")" ] ||
	[ "$(grep -c 'git push' "${here}/docs/RELEASING.md")" != 2 ]; then
	echo 'docs/RELEASING.md pushes a tag in another way than by two like statements' >&2
	exit 1
fi

for name in denyfirst/mohur denyfirst/mohur-site denyfirst/porch-action evildenyfirst/mohur someone/mohur; do
	git init -q --bare "${tmp}/hub/${name}.git"
done
hub="${tmp}/hub"
home="${hub}/denyfirst/mohur.git"
ours=git@github.com:denyfirst/mohur.git
work="${tmp}/work"
git init -q "${work}"
cd "${work}"
mkdir scripts
# What stands in for the look at the checks: it notes what it was asked, and
# gives the answer there is.
CHECKS="${tmp}/checks"
export CHECKS
cat >scripts/main-checks.sh <<'EOF'
echo "$*" >>"${CHECKS}.asked"
cat "${CHECKS}"
EOF
echo green >"${CHECKS}"
git add scripts
git commit -q -m 'the release'
git remote add origin "${ours}"
git push -q origin main

failed=0
try() { # $1 the statement, $2 its tag, $3 what, [$4 what it says when it stops]
	: >"${CHECKS}.asked"
	{ cat "${tmp}/$1" && echo; } | "${shell}" -NoProfile -NonInteractive -Command - >"${tmp}/out" 2>&1 || true
	there=$(for r in "${hub}"/*/*.git; do git -C "${r}" tag; done)
	good=no
	if [ -n "${4-}" ]; then
		if [ -z "${there}" ] && grep -qF -- "STOP: $4" "${tmp}/out"; then good=yes; fi
	elif [ "${there}" = "$2" ] && [ "$(git -C "${home}" tag)" = "$2" ] && ! grep -q STOP "${tmp}/out"; then
		good=yes
	fi
	# The checks are asked about for this tag, without waiting, and only once
	# all the rest is right.
	asked=
	case "${4-}" in '' | "${red} "*) asked="$2 now" ;; esac
	if [ "$(cat "${CHECKS}.asked")" != "${asked}" ]; then good="no: it asked about the checks of '$(cat "${CHECKS}.asked")'"; fi
	if [ "${good}" = yes ]; then
		echo "ok    $3"
	else
		echo "WRONG: $3 (${good})"
		sed 's/^/      /' "${tmp}/out"
		echo
		failed=1
	fi
	for r in "${hub}"/*/*.git; do git -C "${r}" tag -d "$2" >/dev/null 2>&1 || true; done
}
elsewhere="this is not mohur's repository"
another="is not on the commit GitHub's main is on"
red='a check on the commit of'

git tag -a -m dry "${dry}"
git tag -a -m release "${release}"
try push1 "${dry}" 'the dry run pushes its tag from this repository'
try push2 "${release}" 'the release pushes its tag from this repository'
printf 'CI: Build and test\tfailure\thttps://github.com/\n' >"${CHECKS}"
try push2 "${release}" 'no release tag is pushed while a check on its commit is red' "${red} ${release} is not green"
try push1 "${dry}" "nor the dry run's" "${red} ${dry} is not green"
printf 'green\nCI: Build and test\tfailure\thttps://github.com/\n' >"${CHECKS}"
try push2 "${release}" 'nor where green is not all it says' "${red} ${release} is not green"
: >"${CHECKS}"
try push2 "${release}" 'nor where there is no answer' "${red} ${release} is not green"
echo green >"${CHECKS}"

git remote set-url origin ssh://git@github.com/denyfirst/mohur
try push2 "${release}" 'and by the other way to write its address'
git remote set-url origin https://github.com/denyfirst/mohur.git
try push2 "${release}" 'an https address is its own, and stops where nobody answers' "${release} ${another}"

for other in git@github.com:denyfirst/mohur-site.git git@github.com:denyfirst/porch-action.git \
	git@github.com:evildenyfirst/mohur.git git@github.com:someone/mohur.git \
	https://github.com/someone/denyfirst/mohur https://github.com.example.net/denyfirst/mohur.git \
	https://githubxcom/denyfirst/mohur.git git@github.com:denyfirst/mohur-site \
	"${home}"; do
	git remote set-url origin "${other}"
	try push2 "${release}" "no release tag goes to ${other#"${tmp}/"}" "${elsewhere}"
done
try push1 "${dry}" "nor does the dry run's" "${elsewhere}"
git remote set-url origin "${ours}"
git remote set-url --push origin git@github.com:denyfirst/mohur-site.git
try push2 "${release}" 'nor to another address that only a push takes' "${elsewhere}"
git remote set-url --push origin "${ours}"
git remote set-url --add --push origin git@github.com:denyfirst/mohur-site.git
try push2 "${release}" 'nor to two addresses at once' "${elsewhere}"
git config --unset-all remote.origin.pushurl
git remote set-url --push origin git@github.com:denyfirst/mohur-site.git
git remote set-url --add --push origin "${ours}"
try push2 "${release}" 'whichever of them comes first' "${elsewhere}"
git remote remove origin
try push2 "${release}" 'nor from a folder with no address' "${elsewhere}"
git remote add origin "${ours}"

mv "${home}" "${tmp}/away.git"
try push2 "${release}" 'nor where the repository does not answer' "${release} ${another}"
mv "${tmp}/away.git" "${home}"

# GitHub's main moves on, and the main here does not know.
git commit -q --allow-empty -m 'somebody else merges'
git push -q origin main
git reset -q --hard HEAD~1
git update-ref refs/remotes/origin/main HEAD
try push2 "${release}" "a tag stays here when GitHub's main has moved on" "${release} ${another}"
try push1 "${dry}" "and so does the dry run's" "${dry} ${another}"

git merge -q --ff-only "$(git -C "${home}" rev-parse main)"
try push2 "${release}" 'and one that was there already, on an older commit' "${release} ${another}"
git tag -d "${release}" "${dry}" >/dev/null
try push2 "${release}" 'and nothing is pushed where the tag was not made' "${release} ${another}"

# Made on main by mistake, and never pushed: the main here holds it.
git commit -q --allow-empty -m 'meant for a branch'
git tag -a -m release "${release}"
git tag -a -m dry "${dry}"
try push2 "${release}" 'nor one on a commit only the main here holds' "${release} ${another}"
try push1 "${dry}" "nor the dry run's" "${dry} ${another}"

[ "${failed}" -eq 0 ] || {
	echo 'a release tag can be pushed where it must not be' >&2
	exit 1
}
echo "A release tag goes only to its own repository, on the commit GitHub's main is on."
