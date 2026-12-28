package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// roomUnknown is a disk whose free room cannot be read, as off Linux.
func roomUnknown() (uint64, bool) { return 0, false }

// tryUpload uploads data from d for to, and returns the file's id, the
// answer's status and what it says. A chunked upload declares no length.
func (d *device) tryUpload(to string, data []byte, chunked bool) (string, int, string) {
	d.org.lab.t.Helper()
	req, _ := http.NewRequest("POST", d.org.url("/api/v1/blobs?to="+url.QueryEscape(to)), bytes.NewReader(data))
	if chunked {
		req.ContentLength = -1
		req.Body = io.NopCloser(bytes.NewReader(data))
	}
	req.Header.Set("Authorization", "Bearer "+d.token)
	resp, err := d.http.Do(req)
	if err != nil {
		d.org.lab.t.Fatal(err)
	}
	defer resp.Body.Close()
	var res struct {
		ID    string `json:"id"`
		Error string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&res)
	return res.ID, resp.StatusCode, res.Error
}

// parts counts the files o is still receiving.
func parts(t *testing.T, o *org) int {
	n := 0
	for _, name := range blobsOn(t, o) {
		if strings.HasSuffix(name, ".part") {
			n++
		}
	}
	return n
}

// One of our people at the bound on their files is told why, and how much
// they may have waiting; a colleague is not held up by it.
func TestOurPeopleAreToldWhenTheirFilesWouldPassTheirBound(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	alpha.st.SetFileLimits(store.FileLimits{Sender: 3 << 20, Partner: 1 << 40, Free: roomUnknown})
	mb := bytes.Repeat([]byte("s"), 1<<20)

	first := aylin.upload(murad.address, mb)
	aylin.upload(murad.address, mb)
	_, status, msg := aylin.tryUpload(murad.address, append(bytes.Clone(mb), mb[:1<<19]...), false)
	if status != http.StatusRequestEntityTooLarge || !strings.Contains(msg, "up to 3 MB on your server") || !strings.Contains(msg, "smaller file") {
		t.Fatalf("past the bound: %d %q", status, msg)
	}
	murad.upload(aylin.address, mb)
	aylin.upload(murad.address, mb) // the bound, exactly
	if _, status, _ := aylin.tryUpload(murad.address, []byte("x"), false); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("one byte past the bound: %d", status)
	}
	if data, status := murad.download(first); status != 200 || !bytes.Equal(data, mb) {
		t.Fatalf("a file within the bound: %d, %d bytes", status, len(data))
	}

	// A file sent with no length counts as large as any.
	alpha.st.SetFileLimits(store.FileLimits{Sender: proto.MaxBlob, Partner: 1 << 40, Free: roomUnknown})
	if _, status, _ := murad.tryUpload(aylin.address, []byte("x"), true); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("an undeclared length with a file waiting: %d", status)
	}
	nigar := alpha.join(alpha.invite("nigar", "Nigar"), 200)
	id, status, _ := nigar.tryUpload(aylin.address, []byte("sealed"), true)
	if status != 200 {
		t.Fatalf("an undeclared length with nothing waiting: %d", status)
	}
	if data, status := aylin.download(id); status != 200 || string(data) != "sealed" {
		t.Fatalf("the undeclared file: %d %q", status, data)
	}
	// Our own people are told, and not logged.
	if strings.Contains(alpha.logs.String(), "refused") {
		t.Fatalf("a person at their bound was logged:\n%s", alpha.logs)
	}
}

// Files stop before the disk fills: our people are told, a partner keeps its
// file and tries again, the admin hears of it once, and mail goes on.
func TestFilesStopBeforeTheDiskFillsWhileMailGoesOn(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	var room atomic.Uint64
	room.Store(10<<20 + 600<<10)
	alpha.st.SetFileLimits(store.FileLimits{Sender: 1 << 40, Partner: 1 << 40, Reserve: 10 << 20, Free: func() (uint64, bool) { return room.Load(), true }})
	mb := bytes.Repeat([]byte("s"), 1<<20)

	aylin.upload(murad.address, mb[:500<<10])
	if _, status, msg := aylin.tryUpload(murad.address, mb, false); status != http.StatusInsufficientStorage || !strings.Contains(msg, "short of disk space") || !strings.Contains(msg, "Messages still go") {
		t.Fatalf("a file into the reserve: %d %q", status, msg)
	}
	const short = "files are refused: they would leave too little room on the disk"
	if n := strings.Count(alpha.logs.String(), short); n != 1 {
		t.Fatalf("our person's refusal was logged %d times:\n%s", n, alpha.logs)
	}
	text := randomB64(64, 0)
	aylin.sendAll(200, envTo(murad, text))
	if in := murad.inbox(); len(in) != 1 || in[0].Body != text {
		t.Fatalf("mail while files wait: %+v", in)
	}

	blob := kamran.upload(aylin.address, mb)
	body := randomB64(64, 0)
	kamran.sendAll(200, envTo(aylin, body, blob))
	if got := heldBodies(t, beta, "alpha.e2e.test"); len(got) != 1 || got[0] != body {
		t.Fatalf("the partner's file did not wait there: %v", got)
	}
	if in := aylin.inbox(); len(in) != 0 {
		t.Fatalf("a message came without its file: %+v", in)
	}
	if n := strings.Count(alpha.logs.String(), short); n != 1 {
		t.Fatalf("the refusals within a minute were logged %d times:\n%s", n, alpha.logs)
	}

	room.Store(1 << 40)
	beta.srv.retryDone("alpha.e2e.test")
	beta.srv.deliverHeld(context.Background())
	in := aylin.inbox()
	if len(in) != 1 || in[0].Body != body || len(in[0].Blobs) != 1 {
		t.Fatalf("after room came back: %+v", in)
	}
	if data, status := aylin.download(in[0].Blobs[0]); status != 200 || !bytes.Equal(data, mb) {
		t.Fatalf("the file that waited: %d, %d bytes", status, len(data))
	}
}

// A partner's people together, and each of them, have a bound on the files
// waiting here; past it the partner keeps the mail and tries again, and the
// admin hears which partner. Our own people are not held to it.
func TestAPartnersFilesWaitThereWhileTheirBoundHereIsReached(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	samir := beta.join(beta.invite("samir", "Samir"), 200)
	leyla := beta.join(beta.invite("leyla", "Leyla"), 200)
	beta.access("alpha.e2e.test", []string{"kamran", "samir", "leyla"}, 200)
	alpha.st.SetFileLimits(store.FileLimits{Sender: 3 << 19, Partner: 5 << 19, Free: roomUnknown})
	mb := bytes.Repeat([]byte("s"), 1<<20)
	send := func(from *device) string {
		t.Helper()
		blob := from.upload(aylin.address, mb)
		body := randomB64(64, 0)
		from.sendAll(200, envTo(aylin, body, blob))
		return body
	}
	deliver := func(want ...string) {
		t.Helper()
		beta.srv.retryDone("alpha.e2e.test")
		beta.srv.deliverHeld(context.Background())
		if got := heldBodies(t, beta, "alpha.e2e.test"); len(got) != 0 {
			t.Fatalf("still held: %v", got)
		}
		in := aylin.inbox()
		if len(in) != len(want) {
			t.Fatalf("inbox %+v", in)
		}
		for i, e := range in {
			if e.Body != want[i] {
				t.Fatalf("inbox %d: %q, want %q", i, e.Body, want[i])
			}
			if data, status := aylin.download(e.Blobs[0]); status != 200 || !bytes.Equal(data, mb) {
				t.Fatalf("file %d: %d, %d bytes", i, status, len(data))
			}
		}
	}

	first, second := send(kamran), send(samir)
	third := send(leyla)
	if got := heldBodies(t, beta, "alpha.e2e.test"); len(got) != 1 || got[0] != third {
		t.Fatalf("past the partner's bound: held %v", got)
	}
	if !strings.Contains(alpha.logs.String(), `msg="a partner's files are refused: its people's files waiting here are at their limit" partner=beta.e2e.test`) {
		t.Fatalf("the partner's bound was not logged:\n%s", alpha.logs)
	}
	if _, status, _ := aylin.tryUpload(kamran.address, mb, false); status != 200 {
		t.Fatalf("one of ours, to the partner: %d", status)
	}
	alpha.st.SetFileLimits(store.FileLimits{Sender: 3 << 19, Partner: 1 << 40, Free: roomUnknown})
	deliver(first, second, third)

	fourth := send(kamran)
	if got := heldBodies(t, beta, "alpha.e2e.test"); len(got) != 1 || got[0] != fourth {
		t.Fatalf("past the person's bound: held %v", got)
	}
	if !strings.Contains(alpha.logs.String(), `msg="a file from a partner's person is refused: that person's files waiting here are at their limit" partner=beta.e2e.test`) {
		t.Fatalf("the person's bound was not logged:\n%s", alpha.logs)
	}
	if strings.Contains(alpha.logs.String(), "kamran") {
		t.Fatalf("the log names the person:\n%s", alpha.logs)
	}
	alpha.st.SetFileLimits(store.FileLimits{Sender: 1 << 40, Partner: 1 << 40, Free: roomUnknown})
	deliver(first, second, third, fourth)
}

// A file for someone who leaves while it comes is not kept: from one of our
// people, who is told they left, or from a partner (C176).
func TestAFileForSomeoneWhoLeavesWhileItComesIsNotKept(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	samir := alpha.join(alpha.invite("samir", "Samir"), 200)
	alpha.access("beta.e2e.test", []string{"aylin", "samir"}, 200)
	data := bytes.Repeat([]byte("s"), 1<<20)

	// slow sends req with data as its body, the first bytes at once and the
	// rest once leave has run, after the server began to write the file.
	slow := func(req *http.Request, client *http.Client, leave func()) *http.Response {
		t.Helper()
		pr, pw := io.Pipe()
		req.Body, req.ContentLength = pr, int64(len(data))
		answer := make(chan *http.Response, 1)
		go func() {
			resp, err := client.Do(req)
			if err != nil {
				answer <- nil
				return
			}
			answer <- resp
		}()
		go func() { _, _ = pw.Write(data[:1000]) }()
		eventually(t, func() bool { return parts(t, alpha) == 1 }, "the upload did not begin")
		leave()
		go func() {
			_, _ = pw.Write(data[1000:])
			_ = pw.Close()
		}()
		resp := <-answer
		if resp == nil {
			t.Fatal("no answer")
		}
		return resp
	}

	req, _ := http.NewRequest("POST", alpha.url("/api/v1/blobs?to="+url.QueryEscape(aylin.address)), nil)
	req.Header.Set("Authorization", "Bearer "+murad.token)
	resp := slow(req, murad.http, func() {
		alpha.adminCall("people/remove", map[string]any{"username": "aylin", "erase": false}, nil, 200)
	})
	var p Problem
	_ = json.NewDecoder(resp.Body).Decode(&p)
	resp.Body.Close()
	if resp.StatusCode != http.StatusGone || !strings.HasPrefix(p.Error, "Aylin left ") {
		t.Fatalf("a file for someone who left during its upload: %d %q", resp.StatusCode, p.Error)
	}
	if left := blobsOn(t, alpha); len(left) != 0 {
		t.Fatalf("files left: %v", left)
	}

	// A sender removed during their own upload signs in again.
	req, _ = http.NewRequest("POST", alpha.url("/api/v1/blobs?to="+url.QueryEscape(samir.address)), nil)
	req.Header.Set("Authorization", "Bearer "+murad.token)
	resp = slow(req, murad.http, func() {
		alpha.adminCall("people/remove", map[string]any{"username": "murad", "erase": false}, nil, 200)
	})
	p = Problem{}
	_ = json.NewDecoder(resp.Body).Decode(&p)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || p.Error != "Sign in again." {
		t.Fatalf("a sender removed during their upload: %d %q", resp.StatusCode, p.Error)
	}
	if left := blobsOn(t, alpha); len(left) != 0 {
		t.Fatalf("files left: %v", left)
	}

	path := "/fed/v1/blobs/" + randomID() + "?from=" + kamran.address + "&to=" + samir.address
	req, _ = http.NewRequest("PUT", alpha.url(path), nil)
	req.Header.Set("Content-Type", "application/octet-stream")
	if err := beta.srv.signRequest(req, alpha.domain, sha256Sum(data)); err != nil {
		t.Fatal(err)
	}
	resp = slow(req, beta.lab.client(nil), func() {
		alpha.adminCall("people/remove", map[string]any{"username": "samir", "erase": false}, nil, 200)
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a partner's file for someone who left while it came: %d", resp.StatusCode)
	}
	if left := blobsOn(t, alpha); len(left) != 0 {
		t.Fatalf("files left: %v", left)
	}
}

// An older partner, which names no hash, so that its file is read before its
// signature is checked, is held to the same bounds, and hears of them only once
// its signature checked: anyone else is refused, and nothing is logged with the
// partner they name.
func TestAnOlderPartnersFilesAreBoundToo(t *testing.T) {
	alpha, beta, _, aylin, kamran := fedLab(t)
	var room atomic.Uint64
	room.Store(1 << 40)
	free := func() (uint64, bool) { return room.Load(), true }
	beta.st.SetFileLimits(store.FileLimits{Sender: 1 << 20, Partner: 1 << 40, Reserve: 10 << 20, Free: free})
	sealed := bytes.Repeat([]byte{7}, 1<<20)
	first := randomID()
	if s := fedRaw(t, alpha, beta, "PUT", filePath(first, aylin.address, kamran.address), sealed, older); s != http.StatusOK {
		t.Fatalf("a file within the bound: %d", s)
	}
	put := func(to string) int {
		t.Helper()
		id := randomID()
		before := beta.logs.String()
		if s := fedRaw(t, alpha, beta, "PUT", filePath(id, aylin.address, to), sealed[:1000], func(r *http.Request) { older(r); r.Header.Set(hSig, randomB64(64, 0)) }); s != http.StatusForbidden {
			t.Fatalf("not signed: %d", s)
		}
		if said := strings.TrimPrefix(beta.logs.String(), before); said != "" {
			t.Fatalf("a file that was not signed was logged: %s", said)
		}
		s := fedRaw(t, alpha, beta, "PUT", filePath(id, aylin.address, to), sealed[:1000], older)
		if _, err := beta.st.Blob(id); err == nil {
			t.Fatalf("a refused file was kept (%d)", s)
		}
		return s
	}
	if s := put(kamran.address); s != http.StatusServiceUnavailable {
		t.Fatalf("past the sender's bound: %d", s)
	}
	beta.st.SetFileLimits(store.FileLimits{Sender: 1 << 40, Partner: 1 << 20, Reserve: 10 << 20, Free: free})
	if s := put(kamran.address); s != http.StatusServiceUnavailable {
		t.Fatalf("past the partner's bound: %d", s)
	}
	for _, said := range []string{"that person's files waiting here are at their limit", "its people's files waiting here are at their limit"} {
		if !strings.Contains(beta.logs.String(), said) {
			t.Fatalf("the log does not say %q:\n%s", said, beta.logs)
		}
	}
	beta.st.SetFileLimits(store.FileLimits{Sender: 1 << 40, Partner: 1 << 40, Reserve: 10 << 20, Free: free})
	room.Store(10<<20 + 500)
	if s := put(kamran.address); s != http.StatusServiceUnavailable {
		t.Fatalf("into the reserve: %d", s)
	}
	if !strings.Contains(beta.logs.String(), "files are refused: they would leave too little room on the disk") {
		t.Fatalf("a disk short of room was not logged:\n%s", beta.logs)
	}
	room.Store(1 << 40)
	beta.adminCall("people/remove", map[string]any{"username": "kamran", "erase": false}, nil, 200)
	if s := put(kamran.address); s != http.StatusNotFound {
		t.Fatalf("for someone who left: %d", s)
	}
	if left := blobsOn(t, beta); len(left) != 0 {
		t.Fatalf("files on disk: %v", left)
	}
}
