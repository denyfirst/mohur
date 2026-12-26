#!/bin/sh
# Says how the checks that run on main by themselves stand: CI and CodeQL after
# the last merge, and every workflow with a schedule. Nobody waits for any of
# them: on 2026-12-26 CI on main was red, and only somebody who looked saw it.
# The code is Porch's.
#
#   sh scripts/main-checks.sh                  how main stands now
#   sh scripts/main-checks.sh <commit> [now]   on that commit alone, before a
#                                              release; now: without waiting
#
# It prints "green" and nothing else, or a line for each check that is not:
# its name, how it ended and where to read it, with tabs between them. The same
# goes to the error output for a person. A check it could not ask about is an
# error, and never green.
#
# What counts is the newest answer of each job, not of each run: a job that was
# skipped has said nothing. A job that said nothing in nine days, which is a
# week and a late start, has stopped running, and that is not green either.
#
# Runs still going are waited for, up to forty minutes. For a release, so is a
# workflow that has not run on that commit at all: it has to be started.
#
# CodeQL is switched on in the repository's settings and has no file here, so
# it is asked for by name. Switched off, it is not green.
set -eu
cd "$(dirname "$0")/.."
repo=${GITHUB_REPOSITORY:-denyfirst/mohur}
pause=${MAIN_CHECKS_PAUSE:-30} tries=${MAIN_CHECKS_TRIES:-80}

# What does not hold a release up: a job, by its workflow's name and its own,
# and workflows, by their files. When the newest release has a known
# vulnerability, the next one is the cure. A version that is behind is no fault
# of the release either.
cured='Security watch: Known vulnerabilities (release)'
outside='pinned-versions.yml'

commit=
if [ $# -gt 0 ]; then commit=$(git rev-parse --verify --quiet "$1^{commit}"); fi
case "$#${2-}" in
0 | 1*) ;;
2now) tries=1 ;;
*)
	echo "usage: $0 [<commit> [now]]" >&2
	exit 2
	;;
esac
since=
if [ -z "${commit}" ]; then since=$(date -u -d '9 days ago' +%Y-%m-%d); fi
tmp=$(mktemp -d)
trap 'rm -rf "${tmp}"' EXIT

# Asked again when no answer comes, and only then.
ask() {
	n=1
	until gh api "$@" >"${tmp}/answer"; do
		if [ "${n}" -ge 3 ]; then
			echo 'GitHub gave no answer, so nothing is known.' >&2
			return 1
		fi
		n=$((n + 1))
		sleep "${pause}"
	done
	cat "${tmp}/answer"
}

# A commit that main is not on will have no runs, so nothing is waited for.
if [ -n "${commit}" ]; then
	on=$(ask "repos/${repo}/commits/main" --jq .sha)
	if [ "${on}" != "${commit}" ]; then
		printf 'main\tis on another commit\thttps://github.com/%s/commits/main\n' "${repo}"
		echo "NOT GREEN: GitHub's main is on ${on}, and this is ${commit}." >&2
		exit 0
	fi
fi

codeql=dynamic/github-code-scanning/codeql
codeql_id=$(ask "repos/${repo}/actions/workflows?per_page=100" \
	--jq ".workflows[] | select(.path == \"${codeql}\" and .state == \"active\") | .id")

files=
if [ -n "${codeql_id}" ]; then files=codeql; fi
for path in .github/workflows/*.yml; do
	file=${path##*/}
	case " ${outside} " in *" ${file} "*) if [ -n "${commit}" ]; then continue; fi ;; esac
	if [ "${file}" = ci.yml ] || grep -q '^  schedule:' "${path}"; then files="${files} ${file}"; fi
done
name_of() { if [ "$1" = codeql ]; then echo CodeQL; else sed -n 's/^name: //p' ".github/workflows/$1" | tr -d '\r'; fi; }
page_of() {
	if [ "$1" = codeql ]; then set -- "${codeql#dynamic/}"; fi
	echo "https://github.com/${repo}/actions/workflows/$1"
}

# The runs of each workflow, newest first, and what is still to come.
read_runs() {
	: >"${tmp}/wait"
	for file in ${files}; do
		asked=${file}
		case "${file}" in
		ci.yml) events='.event == "push"' ;;
		codeql) events='.event == "dynamic"' asked=${codeql_id} ;;
		*) events='(.event == "schedule" or .event == "workflow_dispatch")' ;;
		esac
		query="per_page=100&branch=main"
		if [ -n "${commit}" ]; then
			query="${query}&head_sha=${commit}"
		elif [ "${file}" != ci.yml ]; then
			query="${query}&created=%3E%3D${since}"
		fi
		ask "repos/${repo}/actions/workflows/${asked}/runs?${query}" \
			--jq ".workflow_runs[] | select(${events}) | [.id, .status, (.conclusion // \"none\"), .html_url] | @tsv" >"${tmp}/runs-${file}"
		if grep -qv "^[0-9]*	completed	" "${tmp}/runs-${file}"; then
			printf '%s\tstill running\t%s\n' "$(name_of "${file}")" "$(page_of "${file}")" >>"${tmp}/wait"
		elif [ -n "${commit}" ] && [ ! -s "${tmp}/runs-${file}" ]; then
			start=", so start it: gh workflow run ${file}"
			# These two start by themselves after a merge.
			case "${file}" in ci.yml | codeql) start= ;; esac
			printf '%s\thas not run on this commit%s\t%s\n' "$(name_of "${file}")" "${start}" "$(page_of "${file}")" >>"${tmp}/wait"
		fi
	done
}

: >"${tmp}/said"
i=1
read_runs
while [ -s "${tmp}/wait" ] && [ "${i}" -lt "${tries}" ]; do
	if ! cmp -s "${tmp}/wait" "${tmp}/said"; then
		cp "${tmp}/wait" "${tmp}/said"
		cut -f1,2 <"${tmp}/wait" | sed 's/	/: /; s/^/waiting for /' >&2
	fi
	i=$((i + 1))
	sleep "${pause}"
	read_runs
done

cp "${tmp}/wait" "${tmp}/red"
if [ -z "${codeql_id}" ]; then
	printf 'CodeQL\tis switched off\thttps://github.com/%s/settings/security_analysis\n' "${repo}" >>"${tmp}/red"
fi
for file in ${files}; do
	name=$(name_of "${file}")
	page=$(page_of "${file}")
	grep '	completed	' "${tmp}/runs-${file}" >"${tmp}/done" || true
	# These two ask everything every time, so the newest run is the answer.
	case "${file}" in ci.yml | codeql) sed -n 1p "${tmp}/done" >"${tmp}/one" && mv "${tmp}/one" "${tmp}/done" ;; esac
	if [ ! -s "${tmp}/done" ]; then
		if ! grep -q "^${name}	" "${tmp}/wait"; then printf '%s\thas not run\t%s\n' "${name}" "${page}" >>"${tmp}/red"; fi
		continue
	fi
	: >"${tmp}/jobs"
	while IFS='	' read -r id _ conclusion url; do
		ask --paginate "repos/${repo}/actions/runs/${id}/jobs?per_page=100" \
			--jq '.jobs[] | [.name, (.conclusion // "none"), .html_url] | @tsv' </dev/null >"${tmp}/of-run"
		cat "${tmp}/of-run" >>"${tmp}/jobs"
		# A run whose file GitHub could not read has no jobs to be red. One that
		# was cancelled before it began has none either: for a schedule the run
		# before it still stands, but CI and CodeQL are asked for this one alone.
		if [ -s "${tmp}/of-run" ]; then
			conclusion=success
		else
			case "${conclusion}/${file}" in cancelled/ci.yml | cancelled/codeql) ;; cancelled/*) conclusion=skipped ;; esac
		fi
		printf 'the run itself\t%s\t%s\n' "${conclusion}" "${url}" >>"${tmp}/jobs"
	done <"${tmp}/done"
	awk -F '\t' -v name="${name}" -v page="${page}" -v ci="${file}" '
		$2 == "skipped" { if (!($1 in said)) idle[$1] = 1; next }
		!($1 in said) { said[$1] = 1; delete idle[$1]; if ($2 != "success") print name ": " $1 "\t" $2 "\t" $3 }
		END { if (ci != "ci.yml") for (job in idle) if (job != "the run itself") print name ": " job "\thas not run\t" page }
	' "${tmp}/jobs" >>"${tmp}/red"
done

if [ -n "${commit}" ]; then
	awk -F '\t' -v cured="${cured}" '$1 == cured' "${tmp}/red" >"${tmp}/cured"
	awk -F '\t' -v cured="${cured}" '$1 != cured' "${tmp}/red" >"${tmp}/left"
	mv "${tmp}/left" "${tmp}/red"
	awk -F '\t' '{ print $1 ": " $2 ". A new release is the cure, so it does not stop one.\n  " $3 }' "${tmp}/cured" >&2
fi
if [ -s "${tmp}/red" ]; then
	sort "${tmp}/red"
	sort "${tmp}/red" | awk -F '\t' '{ print "NOT GREEN: " $1 ": " $2 "\n  " $3 }' >&2
else
	echo green
fi
