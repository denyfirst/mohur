#!/bin/sh
# Runs every fuzz test there is, one after another, each for a time (10s
# unless given). One feeds a reader of data from outside its examples with
# random changes, and checks what must hold whatever comes. What fails is
# written into testdata/fuzz beside the test, where every go test runs it from
# then on: fix the code and commit that file with the fix.
#
# usage: scripts/fuzz.sh [time] [name], for example scripts/fuzz.sh 5m FuzzNames;
# every test whose name begins so is run.
set -eu
cd "$(dirname "$0")/.."
each="${1:-10s}"
only="${2:-Fuzz}"
fail() { printf 'fuzz: %s\n' "$1" >&2; exit 1; }
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT

# go test lists the tests of a package, then the package.
go test -list '^Fuzz' ./... > "${work}/list"
awk '/^Fuzz/ { name[n++] = $1 } /^ok/ { for (i = 0; i < n; i++) print $2, name[i]; n = 0 }' "${work}/list" > "${work}/targets"
test "$(grep -c '^Fuzz' "${work}/list" || true)" = "$(wc -l < "${work}/targets" | tr -d ' ')" || fail 'the list of tests cannot be read'
grep -F " ${only}" "${work}/targets" > "${work}/chosen" || fail "no fuzz test is named ${only}"

failed=0
while read -r package name; do
  # An input is not made smaller first: that would take most of the time.
  if go test -run '^$' -fuzz "^${name}\$" -fuzztime "${each}" -fuzzminimizetime 0s -timeout 0 "${package}" > "${work}/out" 2>&1 < /dev/null; then
    inputs="$(sed -n 's/.*execs: \([0-9]*\) .*/\1/p' "${work}/out" | tail -n 1)"
    test "${inputs:-0}" -gt 0 || fail "${each} is too short for ${name}: its examples took all of it"
    printf 'ok %s, %s inputs\n' "${name}" "${inputs}"
    continue
  fi
  failed=1
  # The log on GitHub is public, and the fault may be in what people already
  # run. What fails there is shown only when no new input is in it: a test that
  # does not build, or one of its examples.
  if test -n "${GITHUB_ACTIONS:-}" && ! grep -qE '\[(build|setup) failed\]|failure while testing seed corpus entry' "${work}/out"; then
    printf 'FAILED %s: not shown in this public log; run scripts/fuzz.sh 5m %s on your own machine\n' "${name}" "${name}" >&2
  else
    printf 'FAILED %s\n' "${name}" >&2
    cat "${work}/out" >&2
  fi
done < "${work}/chosen"
test "${failed}" -eq 0 || fail 'something came that a reader does not handle'
printf 'fuzz passed: %s tests, %s each\n' "$(wc -l < "${work}/chosen" | tr -d ' ')" "${each}"
