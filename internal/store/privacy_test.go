package store

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/denyfirst/mohur/internal/proto"
)

// The privacy page lists what the server keeps of a person. Each field of
// each record that names one is here with the words on the page that tell of
// it, so a field added to a record fails until the page has been read again
// (C14, C135).
func TestThePrivacyPageTellsWhatIsKeptOfAPerson(t *testing.T) {
	page := privacyPage(t)
	_, keeps, ok := strings.Cut(page, "\n## What your organization's server keeps\n")
	if !ok {
		t.Fatal("the page has no list of what the server keeps")
	}
	keeps, _, _ = strings.Cut(keeps, "\n## ")
	const (
		device  = "for each of your devices: its number and name, when it was added and from which of your devices, the version of the Mohur app on it, the day it last signed in (the date in UTC, not the time), its public keys and its certificate"
		removed = "For each device removed from your account, up to the newest 100: its number, its public sign-in key and when it was removed, so that it can be told; and, when another of your devices removed it, which one, and both names until you leave"
		added   = "The times at which you last added computers with a code, up to ten"
		left    = "The server keeps, for good, your user name, your display name, the day you left, which admin removed you, which partners you could write with then and whether your app was to delete your conversations"
		leftKey = "It also keeps, for good, the number and public sign-in key of each device you had, and for one removed before you left, the day and which of your devices removed it"
		invited = "Until your invite would end: whom it is for, which of your devices joined with it, and the invite itself only as a hash"
		asking  = "For a computer that asks to be added to your account: its name and public keys, until it first signs in"
		waiting = "Encrypted messages and files that wait for you, or that you sent and that wait for someone else, with their sender, recipient, time and size, and for a message the device on each side"
		reports = "The reports you send, and those others here send about you, until 90 days after your admin handled them"
		admin   = "About the admin: their user name, when they were added, their password only as a salted hash, their authenticator secret, their unused recovery codes only as hashes, how many wrong codes were just entered, and whether they chose light or dark"
	)
	for _, r := range []struct {
		kept any
		told map[string]string
	}{
		{Person{}, map[string]string{"Username": "About you: your user name and display name", "Name": "About you: your user name and display name",
			"State": invited, "Created": invited, "InviteExpires": invited, "NextDevice": device, "First": device, "Devices": device, "Removed": removed, "Added": added}},
		{Device{}, map[string]string{"ID": device, "Label": device, "Cert": device, "RegistrationID": device, "SignedPreKey": device, "KyberPreKey": device,
			"PreKeys": device, "Joined": device, "AddedBy": device, "App": device, "Seen": device}},
		{GoneDevice{}, map[string]string{"ID": removed, "AuthKey": leftKey, "Removed": leftKey, "By": leftKey, "Label": removed, "ByLabel": removed}},
		{Departure{}, map[string]string{"Username": left, "Name": left, "Left": left, "By": left, "Partners": left, "Erase": left, "Devices": leftKey}},
		{invite{}, map[string]string{"Username": invited, "Expires": invited, "Device": invited, "IdentityKey": invited, "AuthKey": invited}},
		{Link{}, map[string]string{"Username": asking, "By": asking, "ID": asking, "Expires": asking, "Asked": asking, "Device": asking}},
		{queued{}, map[string]string{"Env": waiting, "Expires": waiting}},
		{proto.Envelope{}, map[string]string{"ID": waiting, "From": waiting, "FromDevice": waiting, "FromCert": waiting, "To": waiting, "ToDevice": waiting,
			"Type": waiting, "Body": waiting, "Blobs": waiting, "Time": waiting}},
		{Blob{}, map[string]string{"ID": waiting, "To": waiting, "From": waiting, "Size": waiting, "Created": waiting, "Own": waiting, "Held": waiting}},
		{reportRecord{}, map[string]string{"Report": reports, "Note": "report notes are sealed"}},
		{Report{}, map[string]string{"ID": reports, "From": reports, "About": reports, "Reason": reports, "Note": reports, "NoteLost": reports, "At": reports,
			"Closed": reports, "ClosedBy": reports}},
		{Admin{}, map[string]string{"Username": admin, "Salt": admin, "Sum": admin, "Seed": admin, "LastCounter": admin, "Recovery": admin, "CodeFails": admin,
			"CodeWait": admin, "Created": admin, "Look": admin, "MustReset": "When an admin puts a copy back"}},
	} {
		kind := reflect.TypeOf(r.kept)
		for i := range kind.NumField() {
			name := kind.Field(i).Name
			words, ok := r.told[name]
			switch {
			case !ok:
				t.Errorf("the server keeps %s.%s: read the privacy page again, and give the words that tell of it here", kind.Name(), name)
			case !strings.Contains(keeps, words):
				t.Errorf("the privacy page does not say of %s.%s: %q", kind.Name(), name, words)
			}
			delete(r.told, name)
		}
		for name := range r.told {
			t.Errorf("%s has no %s any more", kind.Name(), name)
		}
	}
}

func privacyPage(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../docs/policies/privacy.md")
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}
