package server

import (
	"errors"
	"net/http"

	"github.com/denyfirst/mohur/internal/backups"
	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// retentionView is what the Server page shows: the organization's two
// choices, and what this server keeps for a time no one chooses.
type retentionView struct {
	store.Retention
	Choices []int `json:"choices"`
	// QueueDays is how long messages and files wait for someone to collect
	// them; ReportDays how long a handled report stays; LeftDays how long
	// those who wrote with someone are told that they left; Removed how many
	// of one person's removed devices are remembered; Copies how many daily
	// copies of the database are kept.
	QueueDays  int `json:"queueDays"`
	ReportDays int `json:"reportDays"`
	LeftDays   int `json:"leftDays"`
	Removed    int `json:"removed"`
	Copies     int `json:"copies"`
}

func (s *Server) retentionView() retentionView {
	const day = 24 * 60 * 60
	return retentionView{Retention: s.st.Retention(), Choices: store.RetentionDays,
		QueueDays: int(proto.QueueLifetime.Seconds()) / day, ReportDays: int(store.ReportKeep.Seconds()) / day,
		LeftDays: int(LeftShown.Seconds()) / day, Removed: store.MaxRemoved, Copies: backups.Keep}
}

func (s *Server) retentionState(w http.ResponseWriter, _ *http.Request, _ string) {
	writeJSON(w, http.StatusOK, s.retentionView())
}

// retentionChoice is the two choices as a page sends them, both or none.
type retentionChoice struct {
	Days           *int  `json:"days"`
	EraseOnRemoval *bool `json:"eraseOnRemoval"`
}

func (c *retentionChoice) read() (store.Retention, bool) {
	if c == nil || c.Days == nil || c.EraseOnRemoval == nil {
		return store.Retention{}, false
	}
	return store.Retention{Days: *c.Days, EraseOnRemoval: *c.EraseOnRemoval}, true
}

// retentionSet records both choices at once, over those the page showed
// (was) and no others. Apps read the new one with their contacts at once, and
// apply it to what they hold.
func (s *Server) retentionSet(w http.ResponseWriter, r *http.Request, admin string) {
	var in struct {
		retentionChoice
		Was *retentionChoice `json:"was"`
	}
	if readJSON(r, 1<<10, &in) != nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	choice, whole := in.read()
	was, seen := in.Was.read()
	if !whole || !seen {
		fail(w, http.StatusBadRequest, oldPage)
		return
	}
	if !choice.Valid() {
		fail(w, http.StatusBadRequest, "Choose one of the times offered.")
		return
	}
	changed, err := s.st.SetRetention(was, choice)
	if errors.Is(err, store.ErrStale) {
		stale(w, http.StatusConflict, "This was changed on another page meanwhile, so nothing was saved. What holds now is shown; choose again if you still want to.")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "The choice could not be saved.")
		return
	}
	if changed {
		s.changed()
		s.log.Info("retention changed", "admin", admin, "days", choice.Days, "erase on removal", choice.EraseOnRemoval)
	}
	writeJSON(w, http.StatusOK, s.retentionView())
}
