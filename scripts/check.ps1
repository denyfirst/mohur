# Mohur's checks. CI runs this same script, so a change that passes here
# passes there; CONTRIBUTING.md says what only CI adds.
#
#   ./scripts/check.ps1             base, tests and app
#   ./scripts/check.ps1 -Analysis   and analysis, which needs four more tools
#   ./scripts/check.ps1 -Only app   one part; parts can run side by side
#
# base      Go's version, format, go.mod, vet and build for each system, that
#           each page script parses, that each pinned version can be read, and
#           that a release is built apart from its tests
# tests     the Go tests, shuffled; CI runs them with the race detector
# app       the app's packages against npm's list of known weaknesses, and its
#           tests, with two real servers, real libsignal, and the app window and
#           the admin pages in a real browser: Chrome, Edge or Chromium
# analysis  staticcheck, gosec and govulncheck for each system the code is
#           for, and actionlint, each in the version CI names
param(
    [switch]$Analysis,
    [ValidateSet('base', 'tests', 'app', 'analysis')][string[]]$Only
)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$parts = if ($Only) { $Only } elseif ($Analysis) { 'base', 'tests', 'app', 'analysis' } else { 'base', 'tests', 'app' }
$code = './cmd/...', './docs/...', './internal/...', './web/...'
$ci = [IO.File]::ReadAllText([IO.Path]::Combine($root, '.github', 'workflows', 'ci.yml'))

# Confirm-Passed stops when the program before it failed.
function Confirm-Passed([string]$what) { if ($LASTEXITCODE -ne 0) { throw "$what failed" } }

# Use-System runs a block for each named system, as Go builds for it. Code for
# Linux alone is read nowhere else on another system.
function Use-System([string[]]$systems, [scriptblock]$block) {
    $before = $env:GOOS
    try { foreach ($system in $systems) { $env:GOOS = $system; & $block $system } }
    finally { $env:GOOS = $before }
}

# Confirm-Node stops unless this is the Node that CI installs.
function Confirm-Node {
    $wanted = @([regex]::Matches($ci, '/node-(v[0-9.]+)-') | ForEach-Object { $_.Groups[1].Value } | Select-Object -Unique)
    if ($wanted.Count -ne 1) { throw "ci.yml names $($wanted.Count) versions of Node" }
    $have = node --version
    if ($have -cne $wanted[0]) { throw "this is Node $have, and CI has $($wanted[0])" }
}

# Confirm-Tools stops unless each analysis tool is the one CI installs: another
# version finds other things.
function Confirm-Tools {
    $wanted = [regex]::Matches($ci, '(?m)^\s+go install (\S+/([a-z]+))@(v\S+)$')
    $names = @($wanted | ForEach-Object { $_.Groups[2].Value } | Sort-Object)
    if ("$names" -cne 'actionlint gosec govulncheck staticcheck') { throw "ci.yml installs other tools: $names" }
    foreach ($one in $wanted) {
        $name = $one.Groups[2].Value
        $get = "go install $($one.Groups[1].Value)@$($one.Groups[3].Value)"
        $found = Get-Command $name -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
        if (-not $found) { throw "$name is not here: $get" }
        $have = @(go version -m $found.Source | Where-Object { $_ -match '^\s+mod\s' } | ForEach-Object { ($_ -split '\s+')[3] })
        if ("$have" -cne $one.Groups[3].Value) { throw "$name is $have, and CI has $($one.Groups[3].Value): $get" }
    }
}

function Test-Base {
    $wanted = 'go' + [regex]::Match([IO.File]::ReadAllText([IO.Path]::Combine($root, 'go.mod')), '(?m)^go (\S+)$').Groups[1].Value
    $have = go env GOVERSION
    if ($have -cne $wanted) { throw "this is $have, and go.mod names $wanted" }
    Confirm-Node
    $unformatted = @(gofmt -l cmd docs internal web)
    if ($LASTEXITCODE -ne 0 -or $unformatted.Count -ne 0) { throw "gofmt would change: $unformatted" }
    # The tests of the app window and of the admin pages open them in a browser,
    # in the part app; a page that does not parse is told here, by its file. A
    # new file counts before it is added.
    foreach ($script in @(git ls-files --cached --others --exclude-standard 'client/src/*.mjs' 'client/src/*.cjs' 'web/*.mjs' | Where-Object { Test-Path -LiteralPath $_ })) {
        node --check $script
        Confirm-Passed "reading $script"
    }
    $packages = @(go list -deps -test ./...)
    Confirm-Passed 'the list of packages'
    if ($packages -match '^golang\.org/x/crypto/openpgp($|/)') { throw 'the unmaintained OpenPGP package is linked' }
    node scripts/pins-test.mjs
    Confirm-Passed 'reading the pinned versions'
    node scripts/build-release-test.mjs
    Confirm-Passed 'reading the release workflow'
    go mod tidy -diff
    Confirm-Passed 'go mod tidy: go.mod or go.sum is not as it leaves them, which'
    go mod verify
    Confirm-Passed 'module verification'
    Use-System 'linux', 'darwin', 'windows' {
        param($system)
        go vet -trimpath ./...
        Confirm-Passed "go vet for $system"
        go build -trimpath ./...
        Confirm-Passed "the build for $system"
    }
}

function Test-Go {
    go test -shuffle=on -count=1 -timeout=10m ./...
    Confirm-Passed 'a Go test'
}

function Test-App {
    Confirm-Node
    Push-Location client
    try {
        npm audit --audit-level=high
        Confirm-Passed 'npm audit'
        node --test test/
        Confirm-Passed 'a test of the app'
    } finally { Pop-Location }
}

function Test-Analysis {
    Confirm-Tools
    actionlint
    Confirm-Passed 'actionlint'
    Use-System 'linux', 'windows' {
        param($system)
        staticcheck $code
        Confirm-Passed "staticcheck for $system"
        gosec -quiet -severity medium -confidence medium $code
        Confirm-Passed "gosec for $system"
        govulncheck $code
        Confirm-Passed "govulncheck for $system"
    }
}

Push-Location $root
try {
    foreach ($part in $parts) {
        switch ($part) {
            'base' { Test-Base }
            'tests' { Test-Go }
            'app' { Test-App }
            'analysis' { Test-Analysis }
        }
        "${part}: passed"
    }
}
finally { Pop-Location }
