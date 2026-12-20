package store

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/denyfirst/mohur/internal/proto"
)

// Mail that should reach every device of someone is stored whole or refused
// whole, with the devices it leaves out.
func TestMailForEveryDeviceLeavesNoneOut(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	const aylin, murad = "aylin@alpha.e2e.test", "murad@alpha.e2e.test"
	one := joinAs(t, s, "aylin", "Aylin").Devices[0].ID
	two, err := s.AddDevice("aylin", one, joinOther(2), func(*proto.DeviceCert) {})
	if err != nil {
		t.Fatal(err)
	}
	mine := joinAs(t, s, "murad", "Murad").Devices[0].ID
	other, err := s.AddDevice("murad", mine, joinOther(3), func(*proto.DeviceCert) {})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	to := func(address string, devices ...uint32) []Mail {
		var out []Mail
		for _, d := range devices {
			n++
			out = append(out, Mail{Env: proto.Envelope{ID: fmt.Sprint(n), From: murad, To: address, ToDevice: d}, Sent: s.now()})
		}
		return out
	}
	waits := func(want ...int) {
		t.Helper()
		got := []int{len(inboxIDs(t, s, "aylin", one)), len(inboxIDs(t, s, "aylin", two.ID)), len(inboxIDs(t, s, "murad", mine)), len(inboxIDs(t, s, "murad", other.ID))}
		if !slices.Equal(got, want) {
			t.Fatalf("waiting: %v, want %v", got, want)
		}
	}
	hers, his := Every{Address: aylin}, Every{Address: murad, But: []uint32{mine}}
	for _, c := range []struct {
		name  string
		mail  []Mail
		every []Every
		want  map[string][]uint32
	}{
		{"one of two devices", to(aylin, one), []Every{hers}, map[string][]uint32{aylin: {two.ID}}},
		{"the other of two", to(aylin, two.ID), []Every{hers}, map[string][]uint32{aylin: {one}}},
		{"no copy for one's own", to(aylin, one, two.ID), []Every{hers, his}, map[string][]uint32{murad: {other.ID}}},
		{"both", to(aylin, one), []Every{hers, his}, map[string][]uint32{aylin: {two.ID}, murad: {other.ID}}},
		{"the same numbers, of someone else", to(murad, one, two.ID), []Every{hers}, map[string][]uint32{aylin: {one, two.ID}}},
		{"another left out on purpose", to(aylin, one), []Every{{Address: aylin, But: []uint32{one, 9}}}, map[string][]uint32{aylin: {two.ID}}},
	} {
		got, full, err := s.EnqueueAll(c.mail, true, c.every...)
		var left *MissedError
		if !errors.As(err, &left) || !reflect.DeepEqual(left.Devices, c.want) || got != nil || full != nil {
			t.Fatalf("%s: %v %v %v, want %v", c.name, got, full, err, c.want)
		}
	}
	waits(0, 0, 0, 0)
	for _, every := range [][]Every{{hers, his}, {{Address: aylin, But: []uint32{two.ID}}, his}, nil} {
		if _, _, err := s.EnqueueAll(append(to(aylin, one, two.ID), to(murad, other.ID)...), true, every...); err != nil {
			t.Fatalf("%v: %v", every, err)
		}
	}
	if _, _, err := s.EnqueueAll(to(aylin, one), true, Every{Address: aylin, But: []uint32{two.ID}}); err != nil {
		t.Fatalf("one left out on purpose: %v", err)
	}
	waits(4, 3, 0, 3)

	// Someone who is not here misses nothing, and an address that is none is
	// refused.
	if _, _, err := s.EnqueueAll(to(aylin, one), true, Every{Address: "nigar@alpha.e2e.test"}); err != nil {
		t.Fatalf("someone who is not here: %v", err)
	}
	if _, _, err := s.EnqueueAll(to(aylin, one), true, Every{Address: "nigar"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("an address that is none: %v", err)
	}
	waits(5, 3, 0, 3)
}

// A device is added while mail comes in from all sides: whatever is stored
// after it was added is there for it too.
func TestADeviceAddedMeanwhileMissesNothing(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	const aylin = "aylin@alpha.e2e.test"
	one := joinAs(t, s, "aylin", "Aylin").Devices[0].ID
	var mu sync.Mutex
	known := []uint32{one}
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Go(func() {
			for i := range 40 {
				mu.Lock()
				devices := slices.Clone(known)
				mu.Unlock()
				// As an app does: tried again with what the refusal named.
				for {
					var mail []Mail
					for _, d := range devices {
						mail = append(mail, Mail{Env: proto.Envelope{ID: fmt.Sprintf("%d-%d", w, i), From: fmt.Sprintf("c%d@alpha.e2e.test", w), To: aylin, ToDevice: d}, Sent: s.now()})
					}
					_, _, err := s.EnqueueAll(mail, true, Every{Address: aylin})
					var left *MissedError
					if errors.As(err, &left) {
						devices = append(devices, left.Devices[aylin]...)
						continue
					}
					if err != nil {
						t.Error(err)
					}
					break
				}
			}
		})
	}
	var second Device
	wg.Go(func() {
		var err error
		if second, err = s.AddDevice("aylin", one, joinOther(2), func(*proto.DeviceCert) {}); err != nil {
			t.Error(err)
		}
	})
	wg.Wait()
	if t.Failed() {
		return
	}
	first, late := inboxIDs(t, s, "aylin", one), inboxIDs(t, s, "aylin", second.ID)
	if len(first) != 160 || !slices.Equal(first[len(first)-len(late):], late) {
		t.Fatalf("the first device has %d, the one added meanwhile %d, which are not the last of them", len(first), len(late))
	}
}
