package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// namesNobody checks that a text names neither of the two who write.
func namesNobody(t *testing.T, what, text string) {
	t.Helper()
	for _, s := range []string{"aylin", "kamran", "from=", "to=", "user="} {
		if strings.Contains(text, s) {
			t.Fatalf("%s holds %q: %s", what, s, text)
		}
	}
}

// A file that does not reach a partner, at once or at a later try, is logged
// with the partner, its server and the cause, and not with who sent it to
// whom (C133).
func TestAFailedDeliveryLogsNeitherSenderNorRecipient(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	blob := aylin.upload(kamran.address, []byte("sealed file"))
	beta.gate.Store(gateCut)
	before := len(alpha.logs.String())
	body := randomB64(64, 0)
	aylin.say(kamran, body, 200, blob)
	alpha.srv.retryDone(heldPartner)
	alpha.srv.deliverHeld(context.Background())
	logged := alpha.logs.String()[before:]
	namesNobody(t, "the log", logged)
	for _, msg := range []string{"delivery to partner failed", "partner still cannot be reached"} {
		i := strings.Index(logged, msg)
		if i < 0 {
			t.Fatalf("%q was not logged:\n%s", msg, logged)
		}
		line, _, _ := strings.Cut(logged[i:], "\n")
		if !strings.Contains(line, "partner=beta.e2e.test") || !strings.Contains(line, "PUT "+beta.server+": ") || strings.HasSuffix(line, ": \"") {
			t.Fatalf("the line does not say what failed: %s", line)
		}
	}
	// What was held still goes, with its file, once the partner answers.
	beta.gate.Store(gateOpen)
	alpha.srv.retryDone(heldPartner)
	alpha.srv.deliverHeld(context.Background())
	if !got(t, kamran, body) {
		t.Fatal("the held message did not arrive")
	}
}

// The error of any request to a partner that got no answer names its method,
// its server and the cause, which can still be told apart, and nobody.
func TestAnUnansweredRequestToAPartnerNamesNobody(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	conn, err := alpha.st.Connection(heldPartner)
	if err != nil {
		t.Fatal(err)
	}
	keys := keysPath("kamran", []uint32{1})
	call := func(ctx context.Context) error {
		return alpha.srv.fedCall(ctx, conn, "GET", keys, nil, new(bundleList))
	}

	beta.gate.Store(gateCut)
	err = call(context.Background())
	if err == nil || !waitable(err) || !strings.HasPrefix(err.Error(), "GET "+beta.server+": ") {
		t.Fatalf("cut off: %v", err)
	}
	namesNobody(t, "the error of a request cut off", err.Error())

	ended, cancel := context.WithCancel(context.Background())
	cancel()
	err = call(ended)
	if !errors.Is(err, context.Canceled) || !waitable(err) {
		t.Fatalf("given up: %v", err)
	}
	namesNobody(t, "the error of a request given up", err.Error())

	// One that could not even be made, for its keys or for a file.
	unmade := conn
	unmade.Server = "mohur.beta.e2e.test:port"
	blob := aylin.upload(kamran.address, []byte("sealed file"))
	for what, err := range map[string]error{
		"keys": alpha.srv.fedCall(context.Background(), unmade, "GET", keys, nil, nil),
		"file": alpha.srv.putBlob(context.Background(), unmade, blob, nil),
	} {
		if err == nil || waitable(err) || !strings.Contains(err.Error(), "port") {
			t.Fatalf("a request for a %s that cannot be made: %v", what, err)
		}
		namesNobody(t, "the error of a request that cannot be made", err.Error())
	}

	// A redirect is never followed. Go quotes one it cannot read, which here
	// repeats what was asked for.
	beta.gate.Store(gateOpen)
	for _, location := range []string{"https://elsewhere.test:port/x?", "https://elsewhere.test:port/\"kamran\"?", "https://elsewhere.test/x?"} {
		f := func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.HasPrefix(r.URL.Path, "/fed/v1/keys") {
				return false
			}
			w.Header().Set("Location", location+r.URL.RawQuery)
			w.WriteHeader(http.StatusFound)
			return true
		}
		beta.answer.Store(&f)
		err = call(context.Background())
		if err == nil {
			t.Fatalf("a redirect to %s was taken as an answer", location)
		}
		namesNobody(t, "the error of a redirect", err.Error())
		if unread := strings.Contains(location, ":port"); unread != strings.Contains(err.Error(), "Location") {
			t.Fatalf("a redirect to %s: %v", location, err)
		}
	}
}

// What a partner answers about people is logged in our words, as its own
// could name them. What it says between organizations is kept: it tells an
// admin what to do.
func TestAPartnersWordsAboutPeopleAreNotLogged(t *testing.T) {
	alpha, beta, aylin, kamran, _ := heldLab(t)
	conn, err := alpha.st.Connection(heldPartner)
	if err != nil {
		t.Fatal(err)
	}
	status, words := http.StatusServiceUnavailable, `{"error":"kamran does not read what aylin writes"}`
	f := func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasPrefix(r.URL.Path, "/fed/v1/") {
			return false
		}
		if r.URL.Path == "/fed/v1/directory" {
			fail(w, http.StatusServiceUnavailable, "Ask our admin.")
			return true
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(words))
		return true
	}
	beta.answer.Store(&f)
	before := len(alpha.logs.String())
	aylin.say(kamran, randomB64(64, 0), 200)
	logged := alpha.logs.String()[before:]
	namesNobody(t, "the log", logged)
	if !strings.Contains(logged, "beta.e2e.test answered 503: the mail was refused") {
		t.Fatalf("the log does not say what failed:\n%s", logged)
	}
	ask := func(path string) error {
		return alpha.srv.fedCall(context.Background(), conn, "GET", path, nil, new(bundleList))
	}
	err = ask(keysPath("kamran", []uint32{1}))
	if err == nil || !waitable(err) || err.Error() != "beta.e2e.test answered 503: the request for keys was refused" {
		t.Fatalf("keys refused: %v", err)
	}
	if err = ask("/fed/v1/directory"); err == nil || err.Error() != "beta.e2e.test answered 503: Ask our admin." {
		t.Fatalf("the words between organizations were not kept: %v", err)
	}
	// An answer that cannot be read is no answer, and mail would wait for it.
	status, words = http.StatusOK, "<html>kamran</html>"
	err = ask(keysPath("kamran", []uint32{1}))
	if err == nil || !waitable(err) || !strings.HasPrefix(err.Error(), "GET "+beta.server+": ") {
		t.Fatalf("keys that cannot be read: %v", err)
	}
	namesNobody(t, "the error of an answer that cannot be read", err.Error())
}

// The check that every test's log goes through finds what it is for, and
// lets through what a log may say.
func TestTheLogCheckFindsWhoWritesWithWhom(t *testing.T) {
	for line, bad := range map[string]bool{
		`msg=x err="Put \"https://m.beta.test/fed/v1/blobs/a?from=aylin@alpha.test&to=kamran@beta.test\": EOF"`: true,
		`msg=x err="Get \"https://m.beta.test/fed/v1/keys?user=kamran\": EOF"`:                                  true,
		`msg=x to=kamran@beta.test`:                                                         true,
		`msg=x to=kamran%40beta.test`:                                                       true,
		`msg=x partner=beta.test person=aylin`:                                              true,
		`msg="person removed" person=aylin "partners told"=2`:                               false,
		`msg="admin signed in" admin=admin from=192.0.2.7`:                                  false,
		`msg="delivery to partner failed" partner=beta.test err="PUT mohur.beta.test: EOF"`: false,
	} {
		if got := saysTraffic(line); got != bad {
			t.Errorf("%v for %s", got, line)
		}
	}
}
