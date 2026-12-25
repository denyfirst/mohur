package updates

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/denyfirst/mohur/internal/release"
)

// Every file on a list that is read has one hash, the one its line gives, and
// all of Mohur's name one release.
func FuzzList(f *testing.F) {
	h := strings.Repeat("ab", 32)
	for _, s := range []string{
		h + "  mohurd_v0.2.0_linux_amd64\n" + h + "  install.sh\n", h + " *mohurd_v0.2.0_linux_arm64\r\n",
		h + "  mohurd_v0.2.0_linux_amd64\n" + h + "  mohurd_v0.3.0_linux_arm64\n", "\n", "", h + "  ../x\n", "\ufeff" + h + "  mohurd_v0.2.0_linux_amd64\n",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, sums []byte) {
		r, err := ReadList(sums)
		if err != nil {
			return
		}
		if !release.Is(r.Version) {
			t.Fatalf("read as release %q", r.Version)
		}
		lines := strings.Split(strings.TrimRight(string(sums), "\n"), "\n")
		if len(lines) != len(r.sums) {
			t.Fatalf("%d lines, %d files", len(lines), len(r.sums))
		}
		for _, line := range lines {
			line = strings.TrimSuffix(line, "\r")
			sum, ok := r.sums[line[66:]]
			if !ok || hex.EncodeToString(sum[:]) != line[:64] {
				t.Fatalf("the line %q is not on the list", line)
			}
			if name := line[66:]; strings.HasPrefix(name, "mohurd_v") && strings.Contains(name, "_linux_a") && artifact.MatchString(name) && !strings.HasPrefix(name, "mohurd_"+r.Version+"_") {
				t.Fatalf("%q on the list of %s", name, r.Version)
			}
		}
	})
}
