package server

import (
	"net/http"

	"github.com/denyfirst/mohur/internal/backups"
)

// SetBackups gives the admin pages the service that makes the daily copies.
// Without one (the lab and tests that do not need it) the Server page says
// copies are not made here.
func (s *Server) SetBackups(b *backups.Service) { s.backups = b }

// backupView is what the Server page shows about copies.
type backupView struct {
	backups.State
	Available bool   `json:"available"`
	Command   string `json:"command"`
}

// backupsState tells the page where the copies are, the newest, and why the
// last attempt failed, if it did. It changes nothing.
func (s *Server) backupsState(w http.ResponseWriter, _ *http.Request, _ string) {
	if s.backups == nil {
		writeJSON(w, http.StatusOK, backupView{State: backups.State{Keep: backups.Keep}})
		return
	}
	writeJSON(w, http.StatusOK, backupView{State: s.backups.State(), Available: true, Command: "sudo mohurd restore"})
}
