package server

import (
	"encoding/base64"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/backups"
)

type backupAnswer struct {
	Available bool   `json:"available"`
	Command   string `json:"command"`
	Folder    string `json:"folder"`
	KeyFile   string `json:"keyFile"`
	Keep      int    `json:"keep"`
	Count     int    `json:"count"`
	Newest    *struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	} `json:"newest"`
	Failed *struct {
		Reason string `json:"reason"`
	} `json:"failed"`
}

// The Server page shows admins where the copies are, the newest, and why the
// last attempt failed; it names the instance key's file, never its bytes.
func TestAdminsSeeTheBackupCopies(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	beta := l.start("beta.e2e.test")
	dir := filepath.Dir(alpha.keyFile)
	svc := &backups.Service{Store: alpha.st, Data: dir, KeyFile: alpha.keyFile, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	alpha.srv.SetBackups(svc)

	var st backupAnswer
	alpha.adminCall("backups", nil, &st, 200)
	if !st.Available || st.Command != "sudo mohurd restore" || st.Folder != filepath.Join(dir, "backups") || st.KeyFile != alpha.keyFile ||
		st.Keep != backups.Keep || st.Count != 0 || st.Newest != nil || st.Failed != nil {
		t.Fatalf("before any copy: %+v", st)
	}

	// The second copy below must fall in the same second as the first, so
	// they start at the top of one.
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second)))
	c, err := svc.Make()
	if err != nil {
		t.Fatal(err)
	}
	alpha.adminCall("backups", nil, &st, 200)
	if st.Count != 1 || st.Newest == nil || st.Newest.Name != c.Name || st.Newest.Size == 0 || st.Failed != nil {
		t.Fatalf("after a copy: %+v", st)
	}

	// A failure is shown in plain words until a copy works.
	if _, err := svc.Make(); err == nil {
		t.Fatal("a second copy in the same second took the first one's name")
	}
	alpha.adminCall("backups", nil, &st, 200)
	if st.Failed == nil || !strings.HasPrefix(st.Failed.Reason, "The copy cannot take its name") || st.Count != 1 {
		t.Fatalf("after a failure: %+v", st)
	}

	key, err := os.ReadFile(alpha.keyFile)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("GET", alpha.url("/admin/api/backups"), nil)
	req.Header.Set("X-Mohur", "1")
	req.Header.Set("Origin", "https://"+alpha.server)
	resp, err := alpha.admin.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, secret := range []string{string(key), hex.EncodeToString(key), base64.StdEncoding.EncodeToString(key), base64.RawURLEncoding.EncodeToString(key)} {
		if strings.Contains(string(body), secret) {
			t.Fatal("the page holds the instance key")
		}
	}

	// Other sites and signed-out browsers get nothing.
	req, _ = http.NewRequest("GET", alpha.url("/admin/api/backups"), nil)
	req.Header.Set("Origin", "https://"+alpha.server)
	alpha.do(req, nil, 403)
	req, _ = http.NewRequest("GET", alpha.url("/admin/api/backups"), nil)
	req.Header.Set("X-Mohur", "1")
	req.Header.Set("Origin", "https://evil.test")
	alpha.do(req, nil, 403)
	req, _ = http.NewRequest("GET", alpha.url("/admin/api/backups"), nil)
	req.Header.Set("X-Mohur", "1")
	resp, err = l.client(nil).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("signed out: %d", resp.StatusCode)
	}

	// A server without the service says so.
	beta.adminCall("backups", nil, &st, 200)
	if st.Available || st.Count != 0 || st.Keep != backups.Keep {
		t.Fatalf("beta: %+v", st)
	}
}
