<#
.SYNOPSIS
  Builds Mohur's Windows package (.appx) for the Microsoft Store from a signed
  release tag, and lists the hash of every file in it.

.DESCRIPTION
  The Store signs whatever it is given and brings it to everybody, so what is
  built is what the tag holds and nothing else:

    - scripts/signed.ps1 checks the tag: signed by a key main trusts, under its
      own name, and on main;
    - the tag's commit is taken into an empty folder and built there. No file
      that lies in this checkout can get in, changed, forgotten or hidden;
    - npm installs what the lockfiles name, by their hashes, and Electron comes
      from the archive whose hash its npm package carries;
    - of this machine's environment only what Windows and a proxy need reaches
      the build, and none of npm's settings;
    - check-package.mjs looks at each file of the finished package.

  .work/store/<tag> then holds the unsigned package and FILES: the commit, the
  versions, and the SHA-256 of every file in the package. The same commit gives
  the same FILES on every machine. The Reproduce workflow builds each published
  release once more and prints its own, and docs/RELEASING.md compares the two
  before anything goes to the Store.

  -DryRun builds the last commit instead, without a tag and without asking npm
  for known vulnerabilities. CI and the Reproduce workflow use it.

.EXAMPLE
  .\packaging\windows\build.ps1 -Tag v0.3.0

.EXAMPLE
  .\packaging\windows\build.ps1 -DryRun
#>
[CmdletBinding()]
param(
  [Parameter(Mandatory, ParameterSetName = 'Tag')][AllowEmptyString()][string]$Tag,
  [Parameter(Mandatory, ParameterSetName = 'DryRun')][switch]$DryRun
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$root = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)

# What reaches the build. Everything else is left out: npm, Node, Electron and
# electron-builder take settings from the environment that name another
# registry, another Electron, another cache of tools or a script to run first.
$kept = 'ALLUSERSPROFILE', 'APPDATA', 'CommonProgramFiles', 'CommonProgramFiles(x86)', 'CommonProgramW6432', 'ComSpec', 'HOMEDRIVE', 'HOMEPATH',
  'HTTP_PROXY', 'HTTPS_PROXY', 'NO_PROXY', 'LOCALAPPDATA', 'NUMBER_OF_PROCESSORS', 'OS', 'Path', 'PATHEXT', 'PROCESSOR_ARCHITECTURE', 'ProgramData',
  'ProgramFiles', 'ProgramFiles(x86)', 'ProgramW6432', 'PSModulePath', 'SystemDrive', 'SystemRoot', 'TEMP', 'TMP', 'USERPROFILE', 'windir'

# Runs a program and stops when it fails. What it writes to stderr is not a
# failure, though Windows PowerShell takes it for one when somebody keeps the
# output.
function Invoke-Step([string]$what, [scriptblock]$run) {
  $ErrorActionPreference = 'Continue'
  $global:LASTEXITCODE = 0
  & $run | Out-Host
  if ($LASTEXITCODE) { throw "$what failed." }
}

# What differs here from HEAD, in these files or in all of them, asked with a
# list of files made anew: scripts/release.ps1 says why.
function Get-Changes([string[]]$files = @()) {
  $index = Join-Path ([IO.Path]::GetTempPath()) "mohur-index-$([guid]::NewGuid())"
  $before = $env:GIT_INDEX_FILE
  $env:GIT_INDEX_FILE = $index
  try {
    git read-tree HEAD
    if (-not $LASTEXITCODE) { git -c core.fsmonitor=false status --porcelain --untracked-files=all -- $files }
  } finally {
    Set-Item Env:GIT_INDEX_FILE $before
    Remove-Item -Force $index -ErrorAction SilentlyContinue
  }
}

function Get-Sha([string]$path) { (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLower() }

# Unpacks the package as Windows will, to look at what is uploaded and not at
# what it was made from, and returns the names of its files. They are written
# as in an address.
function Expand-Package([string]$package, [string]$to) {
  Add-Type -AssemblyName System.IO.Compression, System.IO.Compression.FileSystem
  $zip = [IO.Compression.ZipFile]::OpenRead($package)
  try {
    foreach ($entry in $zip.Entries) {
      $name = [Uri]::UnescapeDataString($entry.FullName).Replace('\', '/')
      if ($name -match '(^|/)\.{0,2}(/|$)|:') { throw "The package holds a file named $name." }
      $file = Join-Path $to $name
      if (Test-Path -LiteralPath $file) { throw "The package holds $name twice." }
      New-Item -ItemType Directory -Force (Split-Path -Parent $file) | Out-Null
      [IO.Compression.ZipFileExtensions]::ExtractToFile($entry, $file)
      $name
    }
  } finally { $zip.Dispose() }
}

$shell = [Environment]::GetEnvironmentVariables()
# Unpacked here and not beside the rest: Windows PowerShell opens no file whose
# whole name is longer than 260 characters, and one in the package has 134.
$payload = Join-Path ([IO.Path]::GetTempPath()) ('mohur-' + [guid]::NewGuid().ToString('n').Substring(0, 12))
$src = $null
$out = $null
Push-Location $root
try {
  foreach ($program in 'git', 'node', 'npm.cmd') {
    if (-not (Get-Command $program -CommandType Application -ErrorAction SilentlyContinue)) { throw "$program is needed to build the package." }
  }
  if ($DryRun) {
    $name = 'dry-run'
    $changes = @(Get-Changes)
    if ($LASTEXITCODE) { throw 'git could not say whether the working tree has changes.' }
    if ($changes.Count) { throw "The working tree has changes, and a dry run builds the last commit: $($changes -join ', ')" }
    $ref = 'HEAD'
  } else {
    # What decides whether the tag is ours runs from here, so it has to be as
    # it was committed. The rest of this folder is not built, and may differ.
    $changes = @(Get-Changes 'packaging/windows/build.ps1', 'scripts/signed.ps1')
    if ($LASTEXITCODE) { throw 'git could not say whether the scripts here were changed.' }
    if ($changes.Count) { throw "The scripts that check the tag were changed here: $($changes -join ', ')" }
    & (Join-Path $root 'scripts/signed.ps1') -Tag $Tag -Main refs/remotes/origin/main
    $name = $Tag
    $ref = "refs/tags/$Tag"
  }
  $commit = "$(git rev-parse --verify "$ref^{commit}")"
  if ($LASTEXITCODE -or $commit -cnotmatch '\A[0-9a-f]{40}\z') { throw "$ref is no commit here." }

  $made = Join-Path $root ".work/store/$name"
  if (Test-Path $made) { throw "$made exists; move it away first." }
  $src = Join-Path $made 'src'
  New-Item -ItemType Directory -Force $src | Out-Null
  $out = $made

  foreach ($k in $shell.Keys) { if ($kept -notcontains $k) { Set-Item -LiteralPath "Env:$k" $null } }
  # npm and git read files of settings besides, and git's can name programs
  # that a checkout runs. There is nothing at these names.
  $env:npm_config_userconfig = Join-Path $made 'no-user-npmrc'
  $env:npm_config_globalconfig = Join-Path $made 'no-global-npmrc'
  $env:GIT_CONFIG_GLOBAL = Join-Path $made 'no-gitconfig'
  $env:GIT_CONFIG_NOSYSTEM = '1'

  # The commit alone: no branch, no other tag, and none of git's templates,
  # which can hold such programs too.
  Invoke-Step 'Taking the commit' {
    git init -q --template= $src
    if (-not $LASTEXITCODE) { git -C $src fetch -q --no-tags --depth 1 $root $commit }
    if (-not $LASTEXITCODE) { git -C $src checkout -q --detach FETCH_HEAD }
  }
  if ("$(git -C $src rev-parse HEAD)" -cne $commit) { throw "The folder to build in does not hold $commit." }

  foreach ($part in 'client', 'packaging/windows') {
    Push-Location (Join-Path $src $part)
    try {
      Invoke-Step "npm ci in $part" { npm.cmd ci --ignore-scripts --no-fund --no-audit }
      # What packs the app has one known fault that has no fix and is not
      # reached; README.md says which. The app itself may have none.
      if ($part -ceq 'client' -and -not $DryRun) { Invoke-Step 'npm audit' { npm.cmd audit --audit-level=high } }
    } finally { Pop-Location }
  }
  # Its own installer compares the archive with the hash in its npm package.
  $electron = Join-Path $src 'client/node_modules/electron'
  Invoke-Step 'Getting Electron' { node (Join-Path $electron 'install.js') }
  # Electron's page for developers, and the file that names its version.
  Remove-Item -LiteralPath (Join-Path $electron 'dist/resources/default_app.asar'), (Join-Path $electron 'dist/version')

  Push-Location $src
  try {
    Invoke-Step 'electron-builder' {
      node packaging/windows/node_modules/electron-builder/cli.js --projectDir client --config ../packaging/windows/electron-builder.yml --win appx --x64 --publish never
    }
  } finally { Pop-Location }
  $packages = @(Get-ChildItem -LiteralPath (Join-Path $src '.work/dist/windows') -File -Filter *.appx)
  if ($packages.Count -ne 1) { throw "electron-builder made $($packages.Count) packages." }

  $names = @(Expand-Package $packages[0].FullName $payload)
  Invoke-Step 'check-package.mjs' { node (Join-Path $src 'packaging/windows/check-package.mjs') $payload $src }

  # Sorted by the characters' numbers, so the machine's language does not
  # count. Windows' own two lists are left out: they name every other file, in
  # whatever order the files were packed.
  $app = Get-Content -Raw -LiteralPath (Join-Path $src 'client/package.json') | ConvertFrom-Json
  $files = [string[]]@($names | Where-Object { $_ -cne 'AppxBlockMap.xml' -and $_ -cne '[Content_Types].xml' })
  [Array]::Sort($files, [StringComparer]::Ordinal)
  $lines = @("commit $commit", "app $($app.version)", "electron $($app.devDependencies.electron)") + @($files | ForEach-Object { "$(Get-Sha (Join-Path $payload $_))  $_" })
  $list = Join-Path $made 'FILES'
  [IO.File]::WriteAllText($list, (($lines -join "`n") + "`n"))
  $package = Join-Path $made "Mohur-$($app.version).appx"
  Move-Item -LiteralPath $packages[0].FullName $package
  $out = $null

  Write-Host ''
  Write-Host "Built from $commit with Node.js $(node --version), unsigned: $package"
  Write-Host "$($files.Count) files, listed in $list"
  Write-Host "SHA-256 of FILES: $(Get-Sha $list)"
} finally {
  Pop-Location
  foreach ($k in @([Environment]::GetEnvironmentVariables().Keys)) { if (-not $shell.Contains($k)) { Set-Item -LiteralPath "Env:$k" $null } }
  foreach ($k in $shell.Keys) { if ([Environment]::GetEnvironmentVariable($k) -cne $shell[$k]) { Set-Item -LiteralPath "Env:$k" $shell[$k] } }
  # What it was built in goes, and after a failure all of it, so that nothing
  # half made is taken for a package. rd, for the long names again.
  foreach ($rest in $payload, $src, $out) { if ($rest -and (Test-Path -LiteralPath $rest)) { cmd.exe /d /c rd /s /q "`"$rest`"" } }
}
