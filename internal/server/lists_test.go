package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// allocatedBy reports how many bytes the whole process made while f ran:
// the servers of the lab run in it.
func allocatedBy(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// emptyObjects is a JSON array of n empty objects.
func emptyObjects(n int) string {
	return "[" + strings.TrimSuffix(strings.Repeat("{},", n), ",") + "]"
}

// mib is how many entries of emptyObjects fill about n MiB.
func mib(n int) int { return n << 20 / 3 }

// answerWith makes o answer requests for path with body, in its server's
// place.
func answerWith(o *org, path, body string) {
	b := []byte(body)
	f := func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != path {
			return false
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
		return true
	}
	o.answer.Store(&f)
}

// postRaw sends body to path as d's request, as it is, and returns the
// status.
func postRaw(t *testing.T, d *device, path string, body []byte) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, d.org.url(path), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+d.token)
	if d.app != "" {
		req.Header.Set(AppHeader, d.app)
	}
	resp, err := d.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

// The envelopes an app sends, or a partner delivers, are refused as soon as
// there are more than any app sends: a request full of empty envelopes never
// becomes them here (S49).
func TestTooManyEnvelopesAreRefusedBeforeTheyAreMade(t *testing.T) {
	alpha, beta, _, aylin, kamran := fedLab(t)
	for name, list := range map[string]string{
		"one more than an app sends": emptyObjects(proto.MaxEnvelopesSend + 1),
		"4 MiB of empty envelopes":   emptyObjects(mib(4)),
	} {
		body := []byte(`{"envelopes":` + list + `}`)
		// Read whole, 4 MiB of them would be over 300 MB.
		var status int
		if n := allocatedBy(func() { status = postRaw(t, aylin, "/api/v1/send", body) }); status != http.StatusBadRequest || n > 128<<20 {
			t.Errorf("an app's %s: %d, %d bytes made", name, status, n)
		}
		if n := allocatedBy(func() { status = fedRaw(t, beta, alpha, "POST", "/fed/v1/deliver", body, nil) }); status != http.StatusBadRequest || n > 128<<20 {
			t.Errorf("a partner's %s: %d, %d bytes made", name, status, n)
		}
	}
	// An envelope naming more files than any app sends is refused as before,
	// however many it names. (Files are only strings: how few are made is
	// shown where envelopes are read.)
	id := `"` + randomID() + `",`
	for _, n := range []int{proto.MaxBlobsPerEnv + 1, 4 << 20 / len(id)} {
		files := `[` + strings.TrimSuffix(strings.Repeat(id, n), ",") + `]`
		body := []byte(`{"envelopes":[{"to":"kamran@beta.e2e.test","toDevice":1,"type":2,"body":"` + randomB64(64, 0) + `","blobs":` + files + `}]}`)
		var status int
		if got := allocatedBy(func() { status = postRaw(t, aylin, "/api/v1/send", body) }); status != http.StatusBadRequest || got > 128<<20 {
			t.Errorf("%d files: %d, %d bytes made", n, status, got)
		}
	}
	// Mail as apps send it still goes.
	aylin.send(kamran, http.StatusOK)
}

// A partner's keys for one of its people are read up to a bundle for each
// device anyone may have, and up to 64 KiB (S49).
func TestAPartnersKeysAreReadOnlyUpToTheirLimits(t *testing.T) {
	_, beta, _, aylin, _ := fedLab(t)
	const path = "/api/v1/keys?address=kamran@beta.e2e.test"
	for _, c := range []struct {
		name string
		body string
		want int
	}{
		{"a bundle for each device", emptyObjects(proto.MaxDevices), http.StatusOK},
		{"one more", emptyObjects(proto.MaxDevices + 1), http.StatusServiceUnavailable},
		{"past 64 KiB", "[" + strings.Repeat(" ", 64<<10) + "{}]", http.StatusServiceUnavailable},
		{"4 MiB of empty bundles", emptyObjects(mib(4)), http.StatusServiceUnavailable},
	} {
		answerWith(beta, "/fed/v1/keys", c.body)
		var got struct {
			Bundles []proto.Bundle `json:"bundles"`
		}
		aylin.call("GET", path, nil, &got, c.want)
		if c.want == http.StatusOK && len(got.Bundles) != proto.MaxDevices {
			t.Errorf("%s: %d bundles", c.name, len(got.Bundles))
		}
	}
}

// A partner's people are read up to as many as any Mohur lists, each with
// up to as many devices as anyone may have. An entry that cannot be read is
// dropped, as one that does not check is (S49).
func TestAPartnersPeopleAreReadOnlyUpToTheirLimits(t *testing.T) {
	alpha, beta, _, _, _ := fedLab(t)
	conn, err := alpha.st.Connection(beta.domain)
	if err != nil {
		t.Fatal(err)
	}
	read := func() bool {
		ok, _ := alpha.srv.fetchPartner(conn, alpha.st.DirectoryGen(beta.domain))
		return ok
	}
	people := func() []string {
		list, _, err := alpha.st.Directory(beta.domain)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range list {
			out = append(out, p.Address)
		}
		return out
	}
	if !read() || !slices.Equal(people(), []string{"kamran@beta.e2e.test"}) {
		t.Fatalf("beta's people: %v", people())
	}
	list, _, _ := alpha.st.Directory(beta.domain)
	kamran, _ := json.Marshal(list[0])
	devices, _ := json.Marshal(list[0].Devices[0])
	tooMany := strings.Replace(string(kamran), `"devices":[`+string(devices)+`]`, `"devices":`+emptyObjects(mib(4)), 1)
	if tooMany == string(kamran) {
		t.Fatal("kamran's devices not found")
	}
	most := store.MaxChosen + maxDepartures
	for _, c := range []struct {
		name   string
		answer string
		read   bool
		want   []string
	}{
		{"no one", `[]`, true, nil},
		{"a list past 64 KiB", "[" + string(kamran) + strings.Repeat(" ", 100<<10) + "]", true, []string{"kamran@beta.e2e.test"}},
		{"no one again", `[]`, true, nil},
		{"an entry that cannot be read before kamran", `[{"address":5},` + string(kamran) + `]`, true, []string{"kamran@beta.e2e.test"}},
		{"kamran with 4 MiB of empty devices", "[" + tooMany + "]", true, nil},
		{"as many as any Mohur lists", "[" + string(kamran) + "," + strings.Trim(emptyObjects(most-1), "[]") + "]", true, []string{"kamran@beta.e2e.test"}},
		{"one more", emptyObjects(most + 1), false, []string{"kamran@beta.e2e.test"}},
		{"8 MiB of empty entries", emptyObjects(mib(8)), false, []string{"kamran@beta.e2e.test"}},
	} {
		answerWith(beta, "/fed/v1/directory", c.answer)
		var ok bool
		// Read whole, 8 MiB of empty entries would be over 300 MB, and
		// kamran's devices nearly so.
		if n := allocatedBy(func() { ok = read() }); ok != c.read || !slices.Equal(people(), c.want) || n > 128<<20 {
			t.Errorf("%s: read %v, %v, %d bytes made", c.name, ok, people(), n)
		}
	}
}
