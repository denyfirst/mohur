# What Mohur is built from

Mohur's own code is free software under the GNU Affero General Public
License, version 3 only (`LICENSE`). Its source is at
https://github.com/denyfirst/mohur, each release under its tag. This is what
ships with it, under which licence, and where that licence's text is:

| What | In | Licence | Text |
|---|---|---|---|
| Go, its runtime and standard library | `mohurd` | BSD-3-Clause | `go-LICENSE.txt` |
| `golang.org/x/crypto` | `mohurd` | BSD-3-Clause | `golang-x-crypto-LICENSE.txt` |
| `golang.org/x/net` | `mohurd` | BSD-3-Clause | `golang-x-net-LICENSE.txt` |
| `golang.org/x/sys` | `mohurd` | BSD-3-Clause | `golang-x-sys-LICENSE.txt` |
| `golang.org/x/text` | `mohurd` | BSD-3-Clause | `golang-x-text-LICENSE.txt` |
| `go.etcd.io/bbolt` | `mohurd` | MIT | `bbolt-LICENSE.txt` |
| QR Code generator, by Project Nayuki, whose steps `internal/qrcode` follows | `mohurd` | MIT | `nayuki-qrcodegen-LICENSE.txt` |
| Schibsted Grotesk, a typeface | `mohurd`, the app | OFL-1.1 | `schibsted-grotesk-LICENSE.txt` |
| `@signalapp/libsignal-client`, from https://github.com/signalapp/libsignal/tree/v0.110.0 | the app | AGPL-3.0-only | `LICENSE`; of what it is built from, `libsignal-acknowledgments.md` |
| `@signalapp/libsignal-client-win32`, from the same source | the app | AGPL-3.0-only | the same two |
| `node-gyp-build` | the app | MIT | `node-gyp-build-LICENSE.txt` |
| `electron` | the app | MIT | `electron-LICENSE.txt`; of what it is built from, `LICENSES.chromium.html` |

`mohurd licences` prints what belongs to the server. The app's package
carries this page and the app's texts in `app\resources\licenses`, and
`LICENSES.chromium.html` beside `Mohur.exe`.

Tests hold this table to what the server links and the app's package carries,
and each text to the one its package came with. So a new dependency that
ships, or a licence that changes with a version, fails until it is here.
