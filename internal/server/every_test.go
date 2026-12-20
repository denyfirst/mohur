package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/denyfirst/mohur/internal/proto"
)

// trySend sends envelopes with a query, and returns the status and the
// devices the server says the message leaves out.
func (d *device) trySend(query string, envs ...map[string]any) (status int, to, own []uint32) {
	d.org.lab.t.Helper()
	b, _ := json.Marshal(map[string]any{"envelopes": envs})
	req, _ := http.NewRequest("POST", d.org.url("/api/v1/send"+query), strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+d.token)
	resp, err := d.http.Do(req)
	if err != nil {
		d.org.lab.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out struct {
		Error   string `json:"error"`
		Missing *struct {
			To  []uint32 `json:"to"`
			Own []uint32 `json:"own"`
		} `json:"missing"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		d.org.lab.t.Fatalf("send answered %d %q", resp.StatusCode, raw)
	}
	if resp.StatusCode == http.StatusConflict && out.Error != "That person's devices changed. Try again." {
		d.org.lab.t.Fatalf("409 says %q", out.Error)
	}
	if out.Missing != nil {
		return resp.StatusCode, out.Missing.To, out.Missing.Own
	}
	return resp.StatusCode, nil, nil
}

// wantSend sends as trySend does and checks the answer.
func (d *device) wantSend(query string, status int, to, own []uint32, envs ...map[string]any) {
	d.org.lab.t.Helper()
	s, gotTo, gotOwn := d.trySend(query, envs...)
	if s != status || !slices.Equal(gotTo, to) || !slices.Equal(gotOwn, own) {
		d.org.lab.t.Fatalf("send%s: %d, missing %v and %v of one's own; want %d, %v and %v", query, s, gotTo, gotOwn, status, to, own)
	}
}

// emptied checks how much waits for each device, and takes it.
func emptied(t *testing.T, want int, devices ...*device) {
	t.Helper()
	for _, d := range devices {
		got := d.inbox()
		if len(got) != want {
			t.Fatalf("device %d of %s has %d envelopes, want %d", d.id, d.address, len(got), want)
		}
		ids := make([]string, len(got))
		for i, e := range got {
			ids[i] = e.ID
		}
		d.call("POST", "/api/v1/inbox/ack", map[string]any{"ids": ids}, nil, 200)
	}
}

// A message says whose devices it must all reach. One that leaves out a
// device its app has not heard of is refused whole, with that device's
// number, for a colleague, a partner and the sender's own other devices
// alike; a device the app says it leaves out is no reason (C30).
func TestAMessageThatLeavesOutADeviceIsRefused(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	nigar := alpha.join(alpha.invite("nigar", "Nigar"), 200)
	kamran := beta.join(beta.invite("kamran", "Kamran"), 200)
	connect(t, alpha, beta)
	alpha.access("beta.e2e.test", []string{"aylin", "nigar"}, 200)
	beta.access("alpha.e2e.test", []string{"kamran"}, 200)
	body := randomB64(64, 0)

	// With one device each, everyone is reached.
	aylin.wantSend("?every=to&every=own", 200, nil, nil, envTo(nigar, body))
	emptied(t, 1, nigar)

	// A colleague's new laptop, and then one's own.
	nigarLaptop := nigar.addDevice()
	two := []uint32{nigarLaptop.id}
	aylin.wantSend("?every=to&every=own", 409, two, nil, envTo(nigar, body))
	emptied(t, 0, nigar, nigarLaptop)
	laptop := aylin.addDevice()
	mine := []uint32{laptop.id}
	aylin.wantSend("?every=to&every=own", 409, two, mine, envTo(nigar, body))
	aylin.wantSend("?every=to&every=own", 409, nil, mine, envTo(nigar, body), envTo(nigarLaptop, body))
	aylin.wantSend("?every=to&every=own", 409, two, nil, envTo(nigar, body), envTo(laptop, body))
	emptied(t, 0, nigar, nigarLaptop, laptop)
	aylin.wantSend("?every=to&every=own", 200, nil, nil, envTo(nigar, body), envTo(nigarLaptop, body), envTo(laptop, body))
	emptied(t, 1, nigar, nigarLaptop, laptop)

	// What goes to one's own devices alone, as a block does, and a receipt,
	// which has no copies.
	aylin.wantSend("?every=own", 200, nil, nil, envTo(laptop, body))
	third := laptop.addDevice()
	aylin.wantSend("?every=own", 409, nil, []uint32{third.id}, envTo(laptop, body))
	laptop.wantSend("?every=own", 409, nil, []uint32{aylin.id}, envTo(third, body))
	aylin.wantSend("?every=to", 200, nil, nil, envTo(nigar, body), envTo(nigarLaptop, body))
	emptied(t, 1, laptop, nigar, nigarLaptop)

	// A device the app says it leaves out is no reason, and only that one.
	aylin.wantSend("?every=to&without=to.2", 200, nil, nil, envTo(nigar, body))
	aylin.wantSend("?every=to&without=to.1", 409, two, nil, envTo(nigar, body))
	aylin.wantSend("?every=to&every=own&without=own.2&without=own.3&without=to.2", 200, nil, nil, envTo(nigar, body))
	aylin.wantSend("?every=to&every=own&without=own.2&without=to.2", 409, nil, []uint32{third.id}, envTo(nigar, body))
	emptied(t, 2, nigar)
	emptied(t, 0, nigarLaptop, laptop, third)

	// An app of version 0.2.0 asks for nothing, and is answered as it was.
	aylin.wantSend("", 200, nil, nil, envTo(nigar, body))
	emptied(t, 1, nigar)

	// A device its recipient no longer has is refused as before.
	ghost := &device{address: nigar.address, id: nigarLaptop.id + 1}
	aylin.wantSend("?every=to", 409, nil, nil, envTo(nigar, body), envTo(nigarLaptop, body), envTo(ghost, body))

	// At a partner, the list this server last read counts: nothing goes there
	// before every device in it is sent to, with the copies.
	own := []map[string]any{envTo(laptop, body), envTo(third, body)}
	aylin.wantSend("?every=to&every=own", 200, nil, nil, append(own, envTo(kamran, body))...)
	emptied(t, 1, kamran, laptop, third)
	kamranLaptop := kamran.addDevice()
	aylin.wantSend("?every=to&every=own", 200, nil, nil, append(own, envTo(kamran, body))...)
	emptied(t, 1, kamran, laptop, third)
	aylin.call("GET", "/api/v1/contacts?fresh=1", nil, nil, 200)
	theirs := []uint32{kamranLaptop.id}
	aylin.wantSend("?every=to&every=own", 409, theirs, nil, append(own, envTo(kamran, body))...)
	aylin.wantSend("?every=to&every=own", 409, nil, mine, envTo(kamran, body), envTo(kamranLaptop, body), envTo(third, body))
	aylin.wantSend("?every=to", 409, theirs, nil, envTo(kamran, body))
	emptied(t, 0, kamran, kamranLaptop, laptop, third)
	aylin.wantSend("?every=to&every=own&without=to.2", 200, nil, nil, append(own, envTo(kamran, body))...)
	aylin.wantSend("?every=to&every=own", 200, nil, nil, append(own, envTo(kamran, body), envTo(kamranLaptop, body))...)
	emptied(t, 2, kamran, laptop, third)
	emptied(t, 1, kamranLaptop)

	// Whom a person may not write to, they hear nothing about: the answer is
	// the one without the question.
	alpha.access("beta.e2e.test", []string{"nigar"}, 200)
	if s, to, _ := aylin.trySend("?every=to", envTo(kamran, body)); s != 403 || to != nil {
		t.Fatalf("a partner's person not chosen for aylin: %d, %v", s, to)
	}
	emptied(t, 0, kamran)
}

// Anything else asked for is refused before anything is sent, so no app
// believes that a check was made that was not.
func TestAMalformedAskForEveryDeviceIsRefused(t *testing.T) {
	l := newLab(t)
	alpha := l.start("alpha.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	laptop := aylin.addDevice()
	nigar := alpha.join(alpha.invite("nigar", "Nigar"), 200)
	murad := alpha.join(alpha.invite("murad", "Murad"), 200)
	body := randomB64(64, 0)
	many := "?every=to" + strings.Repeat("&without=to.2", maxWithout)
	for _, q := range []string{"?every=", "?every=all", "?every=TO", "?every=to&every=to", "?every=own&every=own&every=to", "?without=to.1", "?every=own&without=to.2",
		"?every=to&without=own.2", "?every=to&without=", "?every=to&without=to", "?every=to&without=to.", "?every=to&without=to.0", "?every=to&without=to.128", "?every=to&without=to.02",
		"?every=to&without=to.-1", "?every=to&without=to.2.3", "?every=to&without=2", "?every=to&without=nigar@alpha.e2e.test.2", "?every=to&without=to.99999999999999999999", many + "&without=to.2"} {
		aylin.wantSend(q, 400, nil, nil, envTo(nigar, body), envTo(laptop, body))
	}
	emptied(t, 0, nigar, laptop)
	// As many as it may name are taken.
	aylin.wantSend(many, 200, nil, nil, envTo(nigar, body))
	// The recipient is one person, and someone other than the sender.
	aylin.wantSend("?every=to", 400, nil, nil, envTo(nigar, body), envTo(murad, body))
	aylin.wantSend("?every=to", 400, nil, nil, envTo(laptop, body))
	emptied(t, 1, nigar)
	emptied(t, 0, murad, laptop)
}

// endingContext is a context that ends when the test says, and tells when
// someone first waits for it.
type endingContext struct {
	context.Context
	once        sync.Once
	asked, done chan struct{}
}

func (c *endingContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.asked) })
	return c.done
}

// While a partner's list is read for longer than an app waits, the app gets
// the newest one there is, not the one from before it asked: an older list
// after a newer one would look like a device removed and back again.
func TestAContactsReadThatRunsOutGivesTheNewestList(t *testing.T) {
	l := newLab(t)
	alpha, beta := l.start("alpha.e2e.test"), l.start("beta.e2e.test")
	aylin := alpha.join(alpha.invite("aylin", "Aylin"), 200)
	kamran := beta.join(beta.invite("kamran", "Kamran"), 200)
	connect(t, alpha, beta)
	alpha.access("beta.e2e.test", []string{"aylin"}, 200)
	beta.access("alpha.e2e.test", []string{"kamran"}, 200)
	quiet(t, alpha, beta)
	aylin.call("GET", "/api/v1/contacts?fresh=1", nil, nil, 200)
	conn, err := alpha.st.Connection("beta.e2e.test")
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := alpha.st.Directory("beta.e2e.test")
	if err != nil || len(old) != 1 || len(old[0].Devices) != 1 {
		t.Fatalf("alpha's list: %+v, %v", old, err)
	}
	laptop := kamran.addDevice()
	newer := []proto.Person{{Address: old[0].Address, Name: old[0].Name, Devices: proto.Devices{old[0].Devices[0], laptop.cert}}}

	// The read does not end; meanwhile the new list comes in.
	alpha.srv.mu.Lock()
	alpha.srv.dirs[conn.Domain] = &dirRead{done: make(chan struct{})}
	alpha.srv.mu.Unlock()
	ctx := &endingContext{Context: t.Context(), asked: make(chan struct{}), done: make(chan struct{})}
	got := make(chan []proto.Person)
	go func() { got <- alpha.srv.partnerPeople(ctx, conn, true) }()
	<-ctx.asked
	if err := alpha.st.SetDirectory(conn.Domain, conn.Key, alpha.st.DirectoryGen(conn.Domain), newer); err != nil {
		t.Fatal(err)
	}
	close(ctx.done)
	if people := <-got; len(people) != 1 || len(people[0].Devices) != 2 {
		t.Fatalf("the app got %+v", people)
	}
}
