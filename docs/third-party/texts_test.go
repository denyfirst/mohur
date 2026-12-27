package thirdparty

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func goSays(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Env = append(os.Environ(), "GOOS=linux")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// What mohurd links and what it prints are the same, each text is the one
// that came with the version in use, and README.md has a line for each (C149).
func TestEveryPartOfTheServerHasItsLicence(t *testing.T) {
	want := map[string]string{ // the name, and where its own text is
		"Go, its runtime and standard library":                                        filepath.Join(goSays(t, "env", "GOROOT"), "LICENSE"),
		"Schibsted Grotesk, a typeface":                                               "schibsted-grotesk-LICENSE.txt",
		"QR Code generator, by Project Nayuki, whose steps `internal/qrcode` follows": "nayuki-qrcodegen-LICENSE.txt",
	}
	list := goSays(t, "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Dir}}{{end}}{{end}}", "github.com/denyfirst/mohur/cmd/mohurd")
	for line := range strings.Lines(list) {
		if name, dir, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok {
			want[name] = filepath.Join(dir, "LICENSE")
		}
	}
	if len(want) != 8 {
		t.Fatalf("mohurd is built from %d parts: %v", len(want), want)
	}
	var printed bytes.Buffer
	if err := Write(&printed, "https://example.test/source"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(printed.String(), "Its source, with that licence: https://example.test/source\n") {
		t.Fatalf("it does not say where the source is: %.300s", printed.String())
	}
	readme := read(t, "README.md")
	var names []string
	for _, part := range server {
		names = append(names, part[0])
		its, ok := want[part[0]]
		if !ok {
			t.Errorf("mohurd does not link %s", part[0])
			continue
		}
		text := read(t, part[1])
		if text != read(t, its) {
			t.Errorf("%s is not the licence that came with %s", part[1], part[0])
		}
		if !strings.Contains(printed.String(), "\n--- "+part[0]+"\n\n"+text) {
			t.Errorf("the licence of %s is not printed", part[0])
		}
		row := func(line string) bool {
			return (strings.HasPrefix(line, "| `"+part[0]+"` | `mohurd`") || strings.HasPrefix(line, "| "+part[0]+" | `mohurd`")) &&
				strings.HasSuffix(line, " | `"+part[1]+"` |")
		}
		if !slices.ContainsFunc(strings.Split(readme, "\n"), row) {
			t.Errorf("README.md has no line for %s", part[0])
		}
	}
	for name := range want {
		if !slices.Contains(names, name) {
			t.Errorf("mohurd links %s, and its licence is not printed", name)
		}
	}
	if n := strings.Count(readme, "| `mohurd`"); n != len(want) {
		t.Errorf("README.md has %d lines for mohurd, which is built from %d parts", n, len(want))
	}
}
