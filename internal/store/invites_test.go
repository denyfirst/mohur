package store

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

func invites(t *testing.T, s *Store) []invite {
	t.Helper()
	var out []invite
	if err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketInvites).ForEach(func(_, v []byte) error {
			var in invite
			if err := jsonUnmarshal(v, &in); err != nil {
				return err
			}
			out = append(out, in)
			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func redeemWith(s *Store, code, identity, auth string) (Person, Device, error) {
	return s.Redeem(Join{Code: code, Label: "laptop", IdentityKey: identity, AuthKey: auth}, func(*proto.DeviceCert) {})
}

// A new invite never takes over someone's record: not one only invited, and
// not one who uses Mohur. The first person's code keeps working.
func TestANewInviteNeverTakesOverSomeone(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	code, _, err := s.Invite("aylin", "Aylin Mammadova")
	if err != nil {
		t.Fatal(err)
	}
	newCode, p, _, err := s.NewInvite("aylin", "Aylin Huseynova", nil)
	if !errors.Is(err, ErrInvited) || newCode != "" || p.Name != "Aylin Mammadova" {
		t.Fatalf("a new invite for an invited user name: %q, %+v, %v", newCode, p, err)
	}
	if p, _ := s.Person("aylin"); p.Name != "Aylin Mammadova" {
		t.Fatalf("the record changed: %+v", p)
	}
	if _, _, err := redeemWith(s, code, "identity-1", "auth-1"); err != nil {
		t.Fatalf("the first person's code stopped working: %v", err)
	}
	if _, _, _, err := s.NewInvite("aylin", "Aylin Huseynova", nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("a new invite for someone active: %v", err)
	}
}

// A renewal names the record it renews: one withdrawn and made again
// meanwhile is not renewed. Someone who had a device keeps their name.
func TestARenewalNamesTheRecordItRenews(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	at := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return at })
	first, p, err := s.Invite("aylin", "Aylin Mamadova")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.RenewInvite("aylin", "Aylin Mammadova", p.Created+1, nil, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a renewal of another record: %v", err)
	}
	if _, _, _, err := s.RenewInvite("nobody", "Nobody", p.Created, nil, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a renewal of no one: %v", err)
	}
	at = at.Add(time.Hour)
	code, renewed, _, err := s.RenewInvite("aylin", "Aylin Mammadova", p.Created, nil, nil)
	if err != nil || code == "" || renewed.Name != "Aylin Mammadova" || renewed.Created != p.Created || renewed.InviteExpires != at.Add(InviteLifetime).Unix() {
		t.Fatalf("renewed %+v, %v", renewed, err)
	}
	if _, _, err := redeemWith(s, first, "identity-1", "auth-1"); !errors.Is(err, ErrRefused) {
		t.Fatalf("the replaced code still works: %v", err)
	}
	if _, _, err := redeemWith(s, code, "identity-1", "auth-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.RenewInvite("aylin", "Aylin Mammadova", p.Created, nil, nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("a renewal for someone active: %v", err)
	}

	// After New device, the name colleagues know stays.
	if _, _, err := s.ResetDevice("aylin"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.RenewInvite("aylin", "Aylin Huseynova", p.Created, nil, nil); !errors.Is(err, ErrNameKept) {
		t.Fatalf("a renewal renamed someone who had a device: %v", err)
	}
	if _, kept, _, err := s.RenewInvite("aylin", "Aylin Mammadova", p.Created, nil, nil); err != nil || kept.Name != "Aylin Mammadova" {
		t.Fatalf("a renewal with the same name: %+v, %v", kept, err)
	}
}

// An invite is made whole, with its partners, or not at all; a renewal
// without a partner list keeps them.
func TestAnInviteAndItsPartnersAreOneChange(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	connectedWith(t, s, "beta.e2e.test", Connected)
	connectedWith(t, s, "gamma.e2e.test", Connected)

	if code, _, _, err := s.NewInvite("ghost", "Ghost", []string{"beta.e2e.test", "omega.e2e.test"}); !errors.Is(err, ErrPartners) || code != "" {
		t.Fatalf("an invite with an unknown partner: %q, %v", code, err)
	}
	if _, err := s.Person("ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a refused invite left a person: %v", err)
	}
	if n := len(invites(t, s)); n != 0 {
		t.Fatalf("a refused invite left %d codes", n)
	}
	if c, _ := s.Connection("beta.e2e.test"); slices.Contains(c.People, "ghost") {
		t.Fatalf("a refused invite chose ghost for beta: %v", c.People)
	}

	_, p, changed, err := s.NewInvite("rauf", "Rauf", []string{"beta.e2e.test"})
	if err != nil || !slices.Equal(changed, []string{"beta.e2e.test"}) {
		t.Fatalf("changed %v, %v", changed, err)
	}
	if _, _, changed, err := s.RenewInvite("rauf", "Rauf", p.Created, nil, nil); err != nil || len(changed) != 0 {
		t.Fatalf("a renewal without partners changed %v, %v", changed, err)
	}
	if c, _ := s.Connection("beta.e2e.test"); !slices.Contains(c.People, "rauf") {
		t.Fatalf("a renewal without partners dropped them: %v", c.People)
	}
	if _, _, _, err := s.RenewInvite("rauf", "Rauf", p.Created, []string{"beta.e2e.test"}, []string{"omega.e2e.test"}); !errors.Is(err, ErrPartners) {
		t.Fatalf("a renewal with an unknown partner: %v", err)
	}
	if got := invites(t, s); len(got) != 1 || got[0].Username != "rauf" {
		t.Fatalf("a refused renewal changed the codes: %+v", got)
	}
}

// New device takes the devices and makes the invite in one change, so it
// always comes with a code that works.
func TestNewDeviceComesWithItsInvite(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	joinAs(t, s, "aylin", "Aylin")
	code, p, err := s.ResetDevice("aylin")
	if err != nil || code == "" || p.State != Invited || len(p.Devices) != 0 || p.InviteExpires == 0 {
		t.Fatalf("reset %q, %+v, %v", code, p, err)
	}
	got, d, err := redeemWith(s, code, "identity-2", "auth-2")
	if err != nil || got.State != Active || d.ID != 2 {
		t.Fatalf("joined again with %+v, %+v, %v", got, d, err)
	}
	if _, _, err := s.ResetDevice("nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a reset of no one: %v", err)
	}
	if _, _, err := s.ResetDevice("aylin"); err != nil {
		t.Fatal(err)
	}
	if code, _, err := s.ResetDevice("aylin"); !errors.Is(err, ErrRefused) || code != "" {
		t.Fatalf("a reset of someone already reset: %q, %v", code, err)
	}
}

// Withdrawing an invite never removes someone who joined with it meanwhile.
func TestAWithdrawalNeverRemovesSomeoneWhoJoined(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	code, _, err := s.Invite("aylin", "Aylin")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := redeemWith(s, code, "identity-1", "auth-1"); err != nil {
		t.Fatal(err)
	}
	if err := s.WithdrawInvite("aylin"); !errors.Is(err, ErrJoined) {
		t.Fatalf("withdrew someone who joined: %v", err)
	}
	if p, err := s.Person("aylin"); err != nil || p.State != Active {
		t.Fatalf("after a refused withdrawal: %+v, %v", p, err)
	}
	if _, err := s.Departure("aylin"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a refused withdrawal recorded a departure: %v", err)
	}
	// Someone reset is known too: only Remove takes them out.
	if _, _, err := s.ResetDevice("aylin"); err != nil {
		t.Fatal(err)
	}
	if err := s.WithdrawInvite("aylin"); !errors.Is(err, ErrJoined) {
		t.Fatalf("withdrew someone who had a device: %v", err)
	}

	if _, _, err := s.Invite("nigar", "Nigar"); err != nil {
		t.Fatal(err)
	}
	if err := s.WithdrawInvite("nigar"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Person("nigar"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a withdrawn invite left the person: %v", err)
	}
	if _, err := s.Departure("nigar"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a withdrawn invite recorded a departure: %v", err)
	}
	if _, _, err := s.Invite("nigar", "Nigar Rzayeva"); err != nil {
		t.Fatalf("the user name is not free again: %v", err)
	}
	if err := s.WithdrawInvite("nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("withdrew no one: %v", err)
	}
}

// A join whose answer was lost is answered again, with the same device,
// for the same keys only, and only until the invite would have expired.
func TestAJoinWhoseAnswerWasLostIsAnsweredAgain(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	at := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return at })
	code, _, err := s.Invite("aylin", "Aylin")
	if err != nil {
		t.Fatal(err)
	}
	signed := 0
	sign := func(c *proto.DeviceCert) { signed++; c.Sig = "signed" }
	j := Join{Code: code, Label: "laptop", IdentityKey: "identity-1", AuthKey: "auth-1"}
	_, d, err := s.Redeem(j, sign)
	if err != nil || d.ID != 1 {
		t.Fatal(d, err)
	}
	p, again, err := s.Redeem(j, sign)
	if err != nil || again.ID != d.ID || again.Cert != d.Cert || signed != 1 || len(p.Devices) != 1 || p.NextDevice != 2 {
		t.Fatalf("asked again: %+v, %+v, signed %d, %v", p, again, signed, err)
	}

	for name, other := range map[string]Join{
		"another auth key":     {Code: code, IdentityKey: "identity-1", AuthKey: "auth-2"},
		"another identity key": {Code: code, IdentityKey: "identity-2", AuthKey: "auth-1"},
		"no keys":              {Code: code},
		"another code":         {Code: RandomCode(15), IdentityKey: "identity-1", AuthKey: "auth-1"},
	} {
		if _, _, err := s.Redeem(other, sign); !errors.Is(err, ErrRefused) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if p, _ := s.Person("aylin"); len(p.Devices) != 1 || signed != 1 {
		t.Fatalf("a refused join changed the person: %+v", p)
	}

	// Once the invite would have expired, the sweep forgets it and nothing
	// answers it.
	at = at.Add(InviteLifetime)
	if _, _, err := s.Redeem(j, sign); !errors.Is(err, ErrRefused) {
		t.Fatalf("answered after the invite's time: %v", err)
	}
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if n := len(invites(t, s)); n != 0 {
		t.Fatalf("%d invites outlived their time", n)
	}
}

// A device that joined without keys is never answered for again: the code
// alone proves nothing.
func TestAJoinWithoutKeysIsNotAnsweredAgain(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	code, _, err := s.Invite("aylin", "Aylin")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := redeemWith(s, code, "", ""); err != nil {
		t.Fatal(err)
	}
	for _, keys := range [][2]string{{"", ""}, {"identity-1", ""}, {"", "auth-1"}} {
		if _, _, err := redeemWith(s, code, keys[0], keys[1]); !errors.Is(err, ErrRefused) {
			t.Fatalf("answered again for keys %q: %v", keys, err)
		}
	}
}

// A device the person no longer has is not answered for again.
func TestALostAnswerIsNotAnsweredForADeviceThatWent(t *testing.T) {
	s, _, _ := setUpAdmin(t, "a long enough admin password")
	code, _, err := s.Invite("aylin", "Aylin")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := redeemWith(s, code, "identity-1", "auth-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ResetDevice("aylin"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := redeemWith(s, code, "identity-1", "auth-1"); !errors.Is(err, ErrRefused) {
		t.Fatalf("answered for a device New device took: %v", err)
	}
}
