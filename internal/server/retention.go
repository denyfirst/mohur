package server

import (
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
	// those who wrote with someone are told that they left; Copies how many
	// daily copies of the database are kept.
	QueueDays  int `json:"queueDays"`
	ReportDays int `json:"reportDays"`
	LeftDays   int `json:"leftDays"`
	Copies     int `json:"copies"`
}

func (s *Server) retentionView() retentionView {
	const day = 24 * 60 * 60
	return retentionView{Retention: s.st.Retention(), Choices: store.RetentionDays,
		QueueDays: int(proto.QueueLifetime.Seconds()) / day, ReportDays: int(store.ReportKeep.Seconds()) / day,
		LeftDays: int(LeftShown.Seconds()) / day, Copies: backups.Keep}
}

func (s *Server) retentionState(w http.ResponseWriter, _ *http.Request, _ string) {
	writeJSON(w, http.StatusOK, s.retentionView())
}

// retentionSet records both choices at once. Apps read the new one with
// their contacts at once, and apply it to what they hold.
func (s *Server) retentionSet(w http.ResponseWriter, r *http.Request, admin string) {
	var in struct {
		Days           *int  `json:"days"`
		EraseOnRemoval *bool `json:"eraseOnRemoval"`
	}
	if readJSON(r, 1<<10, &in) != nil || in.Days == nil || in.EraseOnRemoval == nil {
		fail(w, http.StatusBadRequest, "Refused.")
		return
	}
	choice := store.Retention{Days: *in.Days, EraseOnRemoval: *in.EraseOnRemoval}
	if !choice.Valid() {
		fail(w, http.StatusBadRequest, "Choose one of the times offered.")
		return
	}
	if err := s.st.SetRetention(choice); err != nil {
		fail(w, http.StatusInternalServerError, "The choice could not be saved.")
		return
	}
	s.changed()
	s.log.Info("retention changed", "admin", admin, "days", choice.Days, "erase on removal", choice.EraseOnRemoval)
	writeJSON(w, http.StatusOK, s.retentionView())
}
