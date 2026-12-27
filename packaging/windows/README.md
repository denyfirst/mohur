# Windows package

This folder builds the Mohur desktop app (`../../client`) into an MSIX package
(`.appx`) for the Microsoft Store. It is a separate npm project, so the app and
its tests never depend on the packaging tools.

```powershell
.\build.ps1 -DryRun       # the last commit, to look at
.\build.ps1 -Tag v0.3.0   # a signed release tag, for the Store
```

It needs git and the Node.js version that CI uses. The package lands in
`.work/store/dry-run` or `.work/store/v0.3.0`. It is unsigned on purpose. The
Microsoft Store signs what it publishes, so users see no SmartScreen warning
and nobody has to buy a certificate.

## Where it comes from

- **The commit, and no file of this checkout.** The commit is taken into an
  empty folder and built there, so a change that is not committed, a file that
  git ignores or an old `node_modules` cannot get in. With `-Tag` it is the
  commit of a tag that [signed.ps1](../../scripts/signed.ps1) takes.
- **The lockfiles.** `npm ci` installs what they name, by hash, and runs no
  package's own scripts. With `-Tag` the build stops when npm knows a high or
  critical fault in the app's packages.
- **Electron** comes from the archive whose hash its npm package carries.
- **No settings of the machine.** A registry, a mirror, a cache or a script
  named in the environment, or in a file of settings of npm or git, is left
  out.

Beside the package lies `FILES`: the commit, the versions of the app and of
Electron, and the SHA-256 of every file in the package. The same commit gives
the same list in another folder and on another machine. CI builds each change
this way and prints the list, and so does the Reproduce workflow for each
release. The `.appx` itself differs each time: it is a zip, with the time of
each file and in the order they came. Windows' own two lists in it,
`AppxBlockMap.xml` and `[Content_Types].xml`, follow that order, so `FILES`
leaves those out. To check a release's app, check out its tag, run
`build.ps1 -DryRun` and compare the list with the one in Reproduce's run.

The app's identity stands in `electron-builder.yml`. Partner Center gives it
once the name is reserved, and it goes there by a pull request before the tag.

## What goes in

- `src`, the icon and `package.json` from the app.
- Of third-party packages, the three the app runs: `libsignal-client`, its
  Windows library, and `node-gyp-build`, which loads that library. libsignal
  names more, such as `zod`, but only for its types. They were 843 of the
  1,010 files in `app.asar`, and none of them ever ran.
- One libsignal library, the x64 one. libsignal also ships one for arm64 and
  two for its own tests.
- The licences of everything in the package, in `app\resources\licenses`, with
  a page that says which is whose; the privacy page and the terms.
- Only English Chromium resources, because the window is English only.
- Tile and taskbar images from `build/appx`. They are made from
  `client/assets/mohur.svg` at each scale and target size, so Windows never
  stretches a small image.

`build.ps1` unpacks the finished package and runs `check-package.mjs` on it. The
build fails when a file is there that does not belong, is missing, or differs
from the one it was built from, Electron's own files among them; when one of
Electron's switches in `Mohur.exe` is not as Mohur wants it; and when the
package asks Windows for more than `runFullTrust` or would start anything but
`Mohur.exe`. The manifest may hold no comment but the one the builder writes,
since another could hide an element from this check. A new Electron that has
another switch fails too, until someone has looked at it.
[ARCHITECTURE.md](../../docs/ARCHITECTURE.md#what-the-installed-app-takes-from-outside)
says what the switches are for.

The package declares `runFullTrust`, as every Electron app must, and needs
Windows 10 1809 or later. electron-builder uses its current Windows SDK tools
(`toolsets.winCodeSign: 1.1.0`, SDK 10.0.26100, checksums pinned inside
electron-builder). The default older bundle cannot sign MSIX on Windows 11.

`package.json` lifts three of the build tools' dependencies past published
advisories:

- **`minimatch`**: copies from 7.x to 11.0.7 become 11.0.22, which fixes
  denials of service through crafted glob patterns and a wrong `escape()`. The
  older 3.x and 5.x copies are not affected and stay as they are.
- **`cross-spawn`**: 7.1.2, which fixes command injection through batch files
  on Windows. It is in the range its callers ask for.
- **`tar`**: 8.2.0. Every 7.x release has advisories that are fixed only in
  8.x. Version 8 is a new API and needs Node.js 22 or later.
  - electron-builder calls tar only in two ways, which work the same in
    version 8:
    - `create({ file, portable, cwd, prefix })`, for tar targets;
    - `extract({ file, cwd, strip })`, for Electron downloads in `.tar.gz`.
  - This build makes an MSIX from Electron's `.zip`, so it calls neither.
  - node-gyp uses the old stream API, but it never runs here, because
    `npmRebuild` and `nodeGypRebuild` are off.

On 25 December 2026 the package was built with the versions before these and
with these. Every file of the app in it was byte for byte the same. Only the
order in `AppxBlockMap.xml`, the package's own list, differed.

One advisory has no fix that this build can take, and the build never reaches
it:

- **`glob`** 7.2.3 (GHSA-c6wh-w8c3-cv3g): an absolute `ignore` pattern is
  skipped when the search's `root` or `cwd` contains braces, so files meant to
  be left out are listed. It is fixed only in 14.0.6, whose API is not 7's.
  `@electron/asar` and `rimraf` ask for `^7`, so an override would break them.
  - `@electron/asar` loads glob as it starts, but only its `crawl` calls it,
    to pack a folder. Only the macOS universal build packs a folder.
    electron-builder writes `app.asar` from streams and reads it back with
    `statFile`.
  - `rimraf` comes only through `temp` and `electron-winstaller`, which make
    Squirrel installers. The MSIX build never loads it.
  - On 6 December 2026 v0.1.5's package was built with every load and call of
    glob and rimraf recorded. glob was loaded and never called, and rimraf was
    not loaded.
  - The package itself holds no glob. It carries the app's only dependency,
    libsignal, and the packages libsignal needs.

## Trying a build before the Store

Windows installs only signed packages. To test locally:

1. Sign the build with a short-lived test certificate whose subject matches
   `Publisher`.
2. Trust that one certificate in the machine's Trusted People store. This
   needs an admin.
3. Install the package with `Add-AppxPackage`.
4. Afterwards, remove the package with `Remove-AppxPackage` and take the
   certificate out of the store again.

On 24 November 2026 this was done on Windows 11 (26200) with the lab:

- The package installed and appeared in Start as Mohur, published by Denyfirst.
- It started from its package and sealed its key with the operating system.
- The same build, outside the package, joined a lab organization and
  exchanged messages both ways.

A build no longer takes the lab's DNS server and certificate authority. To try
the packaged files against the lab, pack this checkout's app without making a
package, and start it with the Electron of `client`, where `npm ci` has run:

```powershell
npm ci --ignore-scripts
node ..\..\client\node_modules\electron\install.js
npx electron-builder --projectDir ..\..\client --config ..\packaging\windows\electron-builder.yml --win --dir --x64
Set-Location ..\..\client
npx electron ..\.work\dist\windows\win-unpacked\resources\app.asar --profile=aylin
```

## What the Store asks of Mohur

From the Microsoft Store Policies, version 7.20:

- **10.5.1:** a privacy policy URL. Win32 and Desktop Bridge apps always need
  one.
- **10.2.4:** the start of the description must say that Mohur needs the
  organization's Mohur server.
- **10.3.1 and 10.3.2:** a working demo account and a working server for the
  certification testers. Each submission needs fresh invites to a test
  organization.
- **11.12 (user-generated content):** terms of use in the app and on the web,
  an in-app way to report content, and removal on Microsoft's request.
  Messages are end-to-end encrypted and servers are self-hosted, so the answer
  has to be a report that goes to the person's own organization, plus
  blocking. Whether the Store accepts that is not yet known.
- **10.14:** organizations must use a company account. Denyfirst is a team,
  not a company, so the account will be an individual one.
