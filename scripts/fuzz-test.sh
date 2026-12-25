#!/bin/sh
# Checks scripts/fuzz.sh in a small module of its own: it finds every fuzz
# test, fails when one does, and shows the input that failed on the machine
# of who runs it but never in a public log.
set -eu
root="$(cd "$(dirname "$0")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
fail() { printf 'fuzz test failed: %s\n' "$1" >&2; cat "${work}/out" >&2; exit 1; }
unset GITHUB_ACTIONS

mkdir -p "${work}/scripts" "${work}/a" "${work}/b"
cp "${root}/scripts/fuzz.sh" "${work}/scripts/"
printf 'module fuzz.test\n\n%s\n' "$(grep '^go ' "${root}/go.mod")" > "${work}/go.mod"
fuzz() {
  # fuzz package name "what the test does with b"
  printf 'package %s\n\nimport "testing"\n\nfunc %s(f *testing.F) {\n\tf.Add([]byte("example"))\n\tf.Fuzz(func(t *testing.T, b []byte) {\n\t\t%s\n\t})\n}\n' "$1" "$2" "$3" > "${work}/$1/$2_test.go"
}
run() { sh "${work}/scripts/fuzz.sh" "$@" > "${work}/out" 2>&1; }

printf 'package a\n' > "${work}/a/a.go"
if run 2s; then fail 'passed with nothing to run'; fi

fuzz a FuzzOne '_ = b'
fuzz a FuzzTwo '_ = b'
fuzz b FuzzThree '_ = b'
run 2s || fail 'did not pass'
for name in FuzzOne FuzzTwo FuzzThree; do
  grep -qE "^ok ${name}, [1-9][0-9]* inputs\$" "${work}/out" || fail "did not run ${name}"
done
grep -qx 'fuzz passed: 3 tests, 2s each' "${work}/out" || fail 'did not count its tests'
if run 1ms; then fail "passed though no input was tried"; fi
if run 2s FuzzFour; then fail 'passed for a name no test has'; fi

# One that fails does not hide the others.
fuzz a FuzzTwo 'if string(b) != "example" { t.Fatalf("found the hidden fault") }'
if run 2s; then fail 'passed with a test that fails'; fi
grep -q 'found the hidden fault' "${work}/out" || fail 'did not show what failed'
grep -q '^ok FuzzThree' "${work}/out" || fail 'stopped at the first that failed'
rm -r "${work}/a/testdata"
if GITHUB_ACTIONS=true run 2s FuzzTwo; then fail 'passed with a test that fails, on GitHub'; fi
grep -q '^FAILED FuzzTwo: not shown' "${work}/out" || fail 'did not name what failed'
if grep -qE 'hidden|testdata|\[\]byte' "${work}/out"; then fail 'showed what failed in a public log'; fi
rm -r "${work}/a/testdata"

# An example that fails is no secret.
fuzz a FuzzTwo 'if string(b) == "example" { t.Fatalf("found the example") }'
if GITHUB_ACTIONS=true run 2s FuzzTwo; then fail 'passed with an example that fails'; fi
grep -q 'found the example' "${work}/out" || fail 'did not show which example fails'

# Nor is one that does not compile, and it is none that passes.
fuzz b FuzzThree 'b'
if GITHUB_ACTIONS=true run 2s; then fail 'passed with a test that does not compile'; fi
grep -q 'FuzzThree_test.go' "${work}/out" || fail 'did not show what does not compile'
printf 'fuzz test passed\n'
