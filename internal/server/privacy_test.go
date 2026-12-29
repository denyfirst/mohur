package server

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/denyfirst/mohur/internal/backups"
	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// Each number of days, minutes or copies on the privacy page is the one this
// server goes by.
func TestThePrivacyPageGivesTheNumbersThatHold(t *testing.T) {
	b, err := os.ReadFile("../../docs/policies/privacy.md")
	if err != nil {
		t.Fatal(err)
	}
	page := string(b)
	days := func(d time.Duration) int { return int(d / (24 * time.Hour)) }
	// A number the page writes as a word; one that is not here has none on the
	// page either.
	word := func(n int) string {
		w, ok := map[int]string{7: "seven", 10: "ten", 11: "eleven", 20: "twenty"}[n]
		if !ok {
			t.Errorf("the privacy page has no word for %d", n)
		}
		return w
	}
	minutes := func(d time.Duration) string { return word(int(d/time.Minute)) + " minutes" }
	for _, words := range []string{
		fmt.Sprintf("until the recipient's app collects it, and at most %d days.", days(proto.QueueLifetime)),
		fmt.Sprintf("A server keeps an encrypted file at most %d days", days(proto.QueueLifetime)),
		fmt.Sprintf("stays encrypted on your organization's server for %d days", days(proto.QueueLifetime)),
		fmt.Sprintf("until %d days after your admin handled them", days(store.ReportKeep)),
		fmt.Sprintf("up to the newest %d:", store.MaxRemoved),
		fmt.Sprintf("for %d days they tell it to their people's apps", days(LeftShown)),
		"at which you last added computers with a code, up to " + word(store.AddsPerDay) + ",",
		fmt.Sprintf("and one for %d days that marks it as a browser", days(store.KnownLifetime)),
		fmt.Sprintf("hides the rest and deletes that %d days later", heldDays),
		"of which it keeps the newest " + word(backups.Keep) + ".",
		"for up to " + word(days(backups.Keep*backups.Every)) + " days, also while no new copy can be made",
		"recent requests for at most " + minutes(new(limiter).length()+sweepEvery) + ",",
		"or for at most " + minutes(store.LinkLifetime+sweepEvery) + " if you do not add it",
	} {
		if !strings.Contains(page, words) {
			t.Errorf("the privacy page does not say: %q", words)
		}
	}
}
