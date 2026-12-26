# Shows that build.ps1 builds what a signed tag on main holds and nothing else,
# lists what is in the package, and leaves nothing behind when it refuses.
# It runs build.ps1 in a small repository of its own, signed with throwaway
# keys. npm and Node are stand-ins that write down how they were called, so
# nothing is downloaded and no package is made; CI builds the real one besides.
#
#   ./packaging/windows/build-test.ps1
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.IO.Compression, System.IO.Compression.FileSystem
$tmp = Join-Path ([IO.Path]::GetTempPath()) ('mohur store ' + [guid]::NewGuid().ToString('n').Substring(0, 8))
$repo = "$tmp/repo"
$fake = "$tmp/fake"
$failed = 0

function Write-Lf([string]$path, [string]$text) {
  New-Item -ItemType Directory -Force (Split-Path -Parent $path) | Out-Null
  [IO.File]::WriteAllText($path, $text)
}
function Invoke-Git {
  $ErrorActionPreference = 'Continue'
  $said = @(& git @args 2>&1 | ForEach-Object { "$_" })
  if ($LASTEXITCODE) { throw "git $args failed: $said" }
  return $said
}
function New-Key([string]$name) {
  $p = Start-Process ssh-keygen -NoNewWindow -Wait -PassThru -ArgumentList "-q -t ed25519 -N `"`" -C test -f `"$tmp/$name`""
  if ($p.ExitCode) { throw "ssh-keygen could not make $name" }
}
# Windows PowerShell has no empty variables: one it was started with is gone
# once it is touched, and cannot be put back. Those are left out.
function Get-Shell { $all = [Environment]::GetEnvironmentVariables(); return @("in $(Get-Location)") + @($all.Keys | Where-Object { $all[$_] } | Sort-Object | ForEach-Object { "$_=$($all[$_])" }) }
function Show([string]$why, [string]$wrong) {
  if ($wrong) { Write-Host "WRONG ${why}: $wrong" -ForegroundColor Red; $script:failed++ } else { Write-Host "ok    $why" -ForegroundColor Green }
}
# The package electron-builder would make, with these names in it.
function New-Package([string[]]$names) {
  Remove-Item -Force "$fake/package" -ErrorAction SilentlyContinue
  $zip = [IO.Compression.ZipFile]::Open("$fake/package", 'Create')
  try {
    foreach ($name in $names) {
      $stream = $zip.CreateEntry($name).Open()
      $bytes = [Text.Encoding]::ASCII.GetBytes("in $name")
      $stream.Write($bytes, 0, $bytes.Length)
      $stream.Dispose()
    }
  } finally { $zip.Dispose() }
}
# Runs build.ps1 from another folder and returns why it stopped, or ''. The
# shell has to be as it was, and Windows' folder for passing files empty.
function Invoke-Build([hashtable]$with) {
  Remove-Item -Force "$fake/calls", "$fake/env", "$fake/files" -ErrorAction SilentlyContinue
  Set-Location $fake
  $before = Get-Shell
  $why = ''
  try { & "$repo/packaging/windows/build.ps1" @with 6>&1 > "$tmp/log" } catch { $why = "$_" }
  # Names only: a value may be a secret, and CI's log is public.
  $script:after = @(Compare-Object $before (Get-Shell) -CaseSensitive | ForEach-Object { $_.InputObject -creplace '=.*' } | Select-Object -Unique) -join ', '
  Set-Location $repo
  $script:left = @(Get-ChildItem -Force "$tmp/temp" | ForEach-Object Name) -join ', '
  return $why
}
function Get-Calls { if (Test-Path "$fake/calls") { return @(Get-Content "$fake/calls") }; return @() }
# What is wrong when a build should have been refused with these words.
function Test-Refused([hashtable]$with, [string]$words, [switch]$Early) {
  $why = Invoke-Build $with
  if (-not $why) { return 'it was built' }
  if ($why -cnotmatch $words) { return "it was refused for another reason: $why" }
  if ($Early -and @(Get-Calls).Count) { return "npm or Node ran first: $(@(Get-Calls) -join '; ')" }
  if (Test-Path "$repo/.work/store/*") { return 'it left something in .work/store' }
  if ($script:left) { return "it left $($script:left) in the folder for temporary files" }
  if ($script:after) { return "it left the shell changed: $($script:after)" }
  return ''
}
function Set-Failure([string]$step) {
  Remove-Item -Force "$fake/fail-*" -ErrorAction SilentlyContinue
  if ($step) { Write-Lf "$fake/fail-$step" '' }
}

$saved = @{}
$set = @{
  Path = "$($fake.Replace('/', '\'));$env:Path"; TEMP = "$tmp\temp"; TMP = "$tmp\temp"
  # git reads .gitconfig there, with or without the first of these two.
  GIT_CONFIG_GLOBAL = "$tmp/.gitconfig"; GIT_CONFIG_NOSYSTEM = '1'; HOMEDRIVE = Split-Path -Qualifier $tmp; HOMEPATH = Split-Path -NoQualifier $tmp
  # Each of these changes what is built, or gives it a secret.
  NODE_OPTIONS = '--require=other'; npm_config_registry = 'https://registry.example/'; ELECTRON_MIRROR = 'https://mirror.example/'
  electron_use_remote_checksums = '1'; ELECTRON_BUILDER_CACHE = 'C:\other'; CSC_LINK = 'other.pfx'; GH_TOKEN = 'a token'; MOHUR_TEST_ANY = 'any'
}
New-Item -ItemType Directory $tmp, $fake, "$tmp/temp" | Out-Null
try {
  New-Key ours
  New-Key stranger
  # A person's own settings for git, which run a program at every checkout and
  # whenever git looks for changes.
  Write-Lf "$tmp/watch" "#!/bin/sh`necho ran >> '$($tmp.Replace('\', '/'))/hook-ran'`nexit 1`n"
  Write-Lf "$tmp/hooks/post-checkout" "#!/bin/sh`necho ran >> '$($tmp.Replace('\', '/'))/hook-ran'`n"
  Write-Lf "$tmp/template/hooks/post-checkout" "#!/bin/sh`necho ran >> '$($tmp.Replace('\', '/'))/hook-ran'`n"
  $where = $tmp.Replace('\', '/')
  Write-Lf "$tmp/.gitconfig" "[gpg]`n`tformat = ssh`n[user]`n`tname = test`n`temail = test@example.invalid`n`tsigningkey = $where/ours`n[init]`n`tdefaultBranch = main`n`ttemplateDir = $where/template`n[core]`n`tautocrlf = true`n`thooksPath = $where/hooks`n`tfsmonitor = `"'$where/watch'`"`n[advice]`n`tdetachedHead = false`n"
  # npm writes down where it was run, the environment and the files there.
  Write-Lf "$fake/npm.cmd" ("@echo off`r`necho npm %* in %CD%>> `"%~dp0calls`"`r`nset > `"%~dp0env`"`r`nif `"%~1`"==`"ci`" dir /s /b /a-d >> `"%~dp0files`"`r`n" +
    "if exist `"%~dp0fail-npm-%1`" exit /b 1`r`nexit /b 0`r`n")
  # Node does what each program it is given would leave behind.
  Write-Lf "$fake/node.cmd" ("@echo off`r`nif `"%~1`"==`"--version`" (echo v0.0.0& exit /b 0)`r`necho node %*>> `"%~dp0calls`"`r`nset `"step=%~nx1`"`r`nif exist `"%~dp0fail-%step%`" exit /b 1`r`n" +
    "if `"%step%`"==`"install.js`" (mkdir `"%~dp1dist\resources`" & echo x> `"%~dp1dist\version`" & echo x> `"%~dp1dist\resources\default_app.asar`")`r`n" +
    "if `"%step%`"==`"cli.js`" (mkdir .work\dist\windows & if not exist `"%~dp0fail-no-package`" copy /y `"%~dp0package`" `".work\dist\windows\Mohur 1.0.0.appx`" > nul)`r`nexit /b 0`r`n")
  foreach ($k in $set.Keys) { $saved[$k] = [Environment]::GetEnvironmentVariable($k); Set-Item -LiteralPath "Env:$k" $set[$k] }

  Invoke-Git init -q $repo | Out-Null
  Push-Location $repo
  try {
    $root = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
    foreach ($f in 'packaging/windows/build.ps1', 'scripts/signed.ps1') { Write-Lf "$repo/$f" ([IO.File]::ReadAllText("$root/$f")) }
    Write-Lf "$repo/.gitattributes" "* text=auto eol=lf`n"
    Write-Lf "$repo/.gitignore" "/.work/`n*.hidden`n"
    Write-Lf "$repo/.github/commit-signers" "test@example.invalid namespaces=`"git`" $((Get-Content "$tmp/ours.pub").Trim())`n"
    Write-Lf "$repo/client/package.json" "{`"version`":`"1.0.0`",`"devDependencies`":{`"electron`":`"4.5.6`"}}`n"
    Write-Lf "$repo/client/main.mjs" "first`n"
    Invoke-Git add -A | Out-Null
    Invoke-Git commit -q -S -m first | Out-Null
    $first = "$(Invoke-Git rev-parse HEAD)"
    Invoke-Git tag -s -m v1.0.0 v1.0.0 | Out-Null
    Invoke-Git tag v1.0.1 | Out-Null
    Invoke-Git -c "user.signingkey=$where/stranger" tag -s -m v1.0.2 v1.0.2 | Out-Null
    Invoke-Git checkout -q -b beside | Out-Null
    Invoke-Git commit -q -S --allow-empty -m beside | Out-Null
    Invoke-Git tag -s -m v1.0.3 v1.0.3 | Out-Null
    Invoke-Git checkout -q main | Out-Null
    # Main goes on, and this checkout has work in it that nobody committed.
    Write-Lf "$repo/client/later.mjs" "later`n"
    Invoke-Git add client/later.mjs | Out-Null
    Invoke-Git commit -q -S -m later | Out-Null
    $later = "$(Invoke-Git rev-parse HEAD)"
    Invoke-Git update-ref refs/remotes/origin/main HEAD | Out-Null
    Write-Lf "$repo/client/main.mjs" "changed here`n"
    Write-Lf "$repo/client/new.mjs" "new`n"
    Write-Lf "$repo/client/x.hidden" "hidden`n"
    Remove-Item -Force "$tmp/hook-ran" -ErrorAction SilentlyContinue

    # A tag is built only if signed.ps1 takes it, and before npm runs.
    New-Package 'app/Mohur.exe'
    foreach ($case in @(
        @{ why = 'a tag that is not signed'; with = @{ Tag = 'v1.0.1' }; words = 'not an annotated tag' },
        @{ why = 'a tag that a stranger signed'; with = @{ Tag = 'v1.0.2' }; words = 'not signed by a key' },
        @{ why = 'a signed tag that is not on main'; with = @{ Tag = 'v1.0.3' }; words = 'not on main' },
        @{ why = 'a tag that is not there'; with = @{ Tag = 'v9.9.9' }; words = 'no tag v9\.9\.9' },
        @{ why = 'a branch in place of a tag'; with = @{ Tag = 'main' }; words = 'a release tag is named' },
        @{ why = 'no name at all'; with = @{ Tag = '' }; words = 'a release tag is named' },
        @{ why = 'a dry run with changes nobody committed'; with = @{ DryRun = $true }; words = 'The working tree has changes.*main\.mjs.*new\.mjs' })) {
      Show "refuses $($case.why)" (Test-Refused $case.with $case.words -Early)
    }

    # A script that was changed here decides nothing, whether git shows the
    # change or was told not to. This one takes every tag.
    New-Package 'app/Mohur.exe'
    $signed = [IO.File]::ReadAllText("$repo/scripts/signed.ps1")
    foreach ($mark in '', '--assume-unchanged', '--skip-worktree') {
      if ($mark) { Invoke-Git update-index $mark scripts/signed.ps1 | Out-Null }
      Write-Lf "$repo/scripts/signed.ps1" "param([string]`$Tag, [string]`$Main)`n[IO.File]::WriteAllText('$where/other-ran', 'x')`n"
      $wrong = Test-Refused @{ Tag = 'v1.0.2' } 'The scripts that check the tag were changed here:  M scripts/signed\.ps1' -Early
      if (-not $wrong -and (Test-Path "$tmp/other-ran")) { $wrong = 'it ran first' }
      Show "refuses to check a tag with a script changed here$(if ($mark) { " and hidden with $mark" })" $wrong
      Write-Lf "$repo/scripts/signed.ps1" $signed
      if ($mark) { Invoke-Git update-index $mark.Replace('--', '--no-') scripts/signed.ps1 | Out-Null }
      Remove-Item -Force "$tmp/other-ran" -ErrorAction SilentlyContinue
    }
    Invoke-Git update-index --assume-unchanged packaging/windows/build.ps1 | Out-Null
    [IO.File]::AppendAllText("$repo/packaging/windows/build.ps1", "# changed here`n")
    Show 'and with build.ps1 itself changed here' (Test-Refused @{ Tag = 'v1.0.0' } 'changed here:  M packaging/windows/build\.ps1' -Early)
    Write-Lf "$repo/packaging/windows/build.ps1" ([IO.File]::ReadAllText("$root/packaging/windows/build.ps1"))
    Invoke-Git update-index --no-assume-unchanged packaging/windows/build.ps1 | Out-Null
    Remove-Item -Force "$tmp/hook-ran" -ErrorAction SilentlyContinue

    # The tag, from a checkout that is further on and has changes.
    New-Package 'app/Mohur.exe', 'app/%40a%2Bb.node', 'assets/Z.png', 'assets/a.png', 'AppxManifest.xml', 'AppxBlockMap.xml', '[Content_Types].xml'
    $why = Invoke-Build @{ Tag = 'v1.0.0' }
    if ($why) { throw "The tag was not built: $why $((Get-Content "$tmp/log" -Tail 5) -join ' ')" }
    $made = "$repo/.work/store/v1.0.0"
    if (-not (Test-Path "$made/FILES")) { throw 'The tag was not built, and nothing said so.' }
    $src = "$made/src".Replace('/', '\')
    $calls = @(Get-Calls | ForEach-Object { $_.Replace('"', '').Replace('/', '\') -creplace 'mohur-[0-9a-f]{12}', 'PAYLOAD' })
    $want = @("npm ci --ignore-scripts --no-fund --no-audit in $src\client", "npm audit --audit-level=high in $src\client", "npm ci --ignore-scripts --no-fund --no-audit in $src\packaging\windows",
      "node $src\client\node_modules\electron\install.js",
      'node packaging\windows\node_modules\electron-builder\cli.js --projectDir client --config ..\packaging\windows\electron-builder.yml --win appx --x64 --publish never',
      "node $src\packaging\windows\check-package.mjs $tmp\temp\PAYLOAD $src")
    Show 'installs from both lockfiles, asks for known vulnerabilities of the app, packs, and checks the package' $(if (($calls -join "`n") -cne ($want -join "`n")) { "`n$($calls -join "`n")" })
    $files = @(Get-Content "$fake/files" | ForEach-Object { $_.Substring($src.Length + 1) } | Sort-Object)
    Show 'builds the files of the tag, none that is newer, changed or hidden here' $(if ($files -join ' ' -cne 'client\main.mjs client\package.json packaging\windows\build.ps1') { $files -join ' ' })
    $environment = @(Get-Content "$fake/env" | Sort-Object)
    $settings = @($environment | Where-Object { $_ -match '^[^=]*(NODE|npm_|ELECTRON|CSC|TOKEN|MOHUR|GIT_)' }) -join ' '
    $nothing = $made.Replace('/', '\')
    Show 'passes on no setting of this machine, and none that npm or git keep in files' $(
      if ($settings -cne "GIT_CONFIG_GLOBAL=$nothing\no-gitconfig GIT_CONFIG_NOSYSTEM=1 npm_config_globalconfig=$nothing\no-global-npmrc npm_config_userconfig=$nothing\no-user-npmrc") { $settings -creplace '=[^ ]*' }
      elseif (-not ($environment -like 'SystemRoot=*')) { 'what Windows needs is gone too' })
    Show 'runs no program that git was told to run here' $(if (Test-Path "$tmp/hook-ran") { 'a hook ran' })
    Show 'leaves the shell as it was' $script:after
    $there = @(Get-ChildItem -Force $made | ForEach-Object Name | Sort-Object) -join ' '
    Show 'leaves the package and its list, and nothing else' $(if ($there -cne 'FILES Mohur-1.0.0.appx' -or $script:left) { "$there $($script:left)" })
    $sha = [Security.Cryptography.SHA256]::Create()
    $lines = @("commit $first", 'app 1.0.0', 'electron 4.5.6') + @(foreach ($f in @('AppxManifest.xml'), @('app/@a+b.node', 'app/%40a%2Bb.node'), @('app/Mohur.exe'), @('assets/Z.png'), @('assets/a.png')) {
        $hash = -join ($sha.ComputeHash([Text.Encoding]::ASCII.GetBytes("in $($f[-1])")) | ForEach-Object { $_.ToString('x2') })
        "$hash  $($f[0])"
      })
    $list = [IO.File]::ReadAllText("$made/FILES")
    Show 'lists the commit, the versions and each file, in the same order everywhere' $(if ($list -cne (($lines -join "`n") + "`n")) { $list })
    $hash = (Get-FileHash "$made/FILES" -Algorithm SHA256).Hash.ToLower()
    Show 'says the hash of the list' $(if (@(Get-Content "$tmp/log" -Tail 1) -cne "SHA-256 of FILES: $hash") { Get-Content "$tmp/log" -Tail 1 })
    $why = Invoke-Build @{ Tag = 'v1.0.0' }
    Show 'does not build over what is there' $(if ($why -notmatch 'exists; move it away' -or [IO.File]::ReadAllText("$made/FILES") -cne $list) { "it said: $why" })
    Remove-Item -Recurse -Force "$repo/.work/store"

    # Every step that fails stops the build, and leaves nothing.
    foreach ($case in @(
        @{ fail = 'npm-ci'; words = 'npm ci in client failed' }, @{ fail = 'npm-audit'; words = 'npm audit failed' }, @{ fail = 'install.js'; words = 'Getting Electron failed' },
        @{ fail = 'cli.js'; words = 'electron-builder failed' }, @{ fail = 'no-package'; words = 'made 0 packages' }, @{ fail = 'check-package.mjs'; words = 'check-package\.mjs failed' })) {
      Set-Failure $case.fail
      Show "stops when $($case.words.Replace('\', ''))" (Test-Refused @{ Tag = 'v1.0.0' } $case.words)
    }
    Set-Failure ''
    foreach ($name in '../out', '%2e%2e/out', 'app/..%5C..%5Cout', 'C%3A/out', '/out', 'app//out') {
      New-Package 'app/Mohur.exe', $name
      Show "refuses a package with a file named $name" (Test-Refused @{ Tag = 'v1.0.0' } 'holds a file named')
    }
    New-Package 'app/a+b', 'app/a%2Bb'
    Show 'refuses a package with one name twice' (Test-Refused @{ Tag = 'v1.0.0' } 'twice')

    # A dry run takes the last commit, hidden files or not.
    New-Package 'app/Mohur.exe'
    Invoke-Git checkout -q -- client/main.mjs | Out-Null
    Remove-Item "$repo/client/new.mjs"
    foreach ($mark in '--assume-unchanged', '--skip-worktree') {
      Invoke-Git update-index $mark client/later.mjs | Out-Null
      Write-Lf "$repo/client/later.mjs" "changed here`n"
      Show "refuses a dry run with a change hidden with $mark" (Test-Refused @{ DryRun = $true } 'The working tree has changes.*: +M client/later\.mjs$' -Early)
      Invoke-Git update-index $mark.Replace('--', '--no-') client/later.mjs | Out-Null
      Invoke-Git checkout -q -- client/later.mjs | Out-Null
    }
    $why = Invoke-Build @{ DryRun = $true }
    $built = if (-not $why) { @(Get-Content "$repo/.work/store/dry-run/FILES")[0] }
    Show 'a dry run builds the last commit' $(if ($why -or $built -cne "commit $later" -or (Get-Content "$fake/files") -match 'hidden') { "$why $built" })
    Show 'and does not ask for known vulnerabilities, so an old release can be built again' $(if (@(Get-Calls) -clike '*audit --*') { @(Get-Calls) -join '; ' })
  } finally { Pop-Location }
} finally {
  foreach ($k in $saved.Keys) { Set-Item -LiteralPath "Env:$k" $saved[$k] }
  Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
if ($failed) { throw "build.ps1 did the wrong thing in $failed case(s)." }
Write-Host 'build.ps1 builds only what a signed tag holds.'
