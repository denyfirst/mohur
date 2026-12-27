// Package thirdparty holds the licences of what mohurd is built from, which
// ask to come with every copy of it. README.md lists the app's as well.
package thirdparty

import (
	"embed"
	"fmt"
	"io"
)

//go:embed go-LICENSE.txt golang-x-*-LICENSE.txt bbolt-LICENSE.txt nayuki-qrcodegen-LICENSE.txt schibsted-grotesk-LICENSE.txt
var texts embed.FS

// server is what mohurd is built from besides Mohur's own code: each name as
// README.md has it, and the file with its licence.
var server = [][2]string{
	{"Go, its runtime and standard library", "go-LICENSE.txt"},
	{"golang.org/x/crypto", "golang-x-crypto-LICENSE.txt"},
	{"golang.org/x/net", "golang-x-net-LICENSE.txt"},
	{"golang.org/x/sys", "golang-x-sys-LICENSE.txt"},
	{"golang.org/x/text", "golang-x-text-LICENSE.txt"},
	{"go.etcd.io/bbolt", "bbolt-LICENSE.txt"},
	{"QR Code generator, by Project Nayuki, whose steps `internal/qrcode` follows", "nayuki-qrcodegen-LICENSE.txt"},
	{"Schibsted Grotesk, a typeface", "schibsted-grotesk-LICENSE.txt"},
}

// Write writes Mohur's own licence with where its source is, then the text of
// each other one.
func Write(w io.Writer, source string) error {
	out := "Mohur is free software under the GNU Affero General Public License, version 3.\n" +
		"Its source, with that licence: " + source + "\n\nIt is built from what follows, each under its own licence.\n"
	for _, part := range server {
		text, err := texts.ReadFile(part[1])
		if err != nil {
			return err
		}
		out += "\n--- " + part[0] + "\n\n" + string(text)
	}
	_, err := fmt.Fprint(w, out)
	return err
}
