package store

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sort"
	"time"

	bolt "go.etcd.io/bbolt"
)

// ErrFull means there is no room for more: too many open reports, or too
// much waiting for every device a message is for.
var ErrFull = errors.New("full")

// ErrOwnReports means this person has as many open reports as one may have.
var ErrOwnReports = errors.New("too many open reports from this person")

// MaxOpenReports caps open reports, so they cannot fill the disk, and
// MaxOpenFrom those of one person, so no one keeps the others from reaching
// their admin (S16).
const (
	MaxOpenReports = 1000
	MaxOpenFrom    = 20
)

// ReportKeep is how long a handled report stays on the Reports page.
const ReportKeep = 90 * 24 * time.Hour

// Report is a person telling their own admin about someone they talk to.
// It holds the reason and the person's own words, never message content:
// messages stay encrypted between the two people.
type Report struct {
	ID     string `json:"id"`
	From   string `json:"from"`  // username here
	About  string `json:"about"` // address, here or at a partner
	Reason string `json:"reason"`
	Note   string `json:"-"`
	// NoteLost says that there is a note that does not open.
	NoteLost bool   `json:"-"`
	At       int64  `json:"at"`
	Closed   int64  `json:"closed,omitempty"`
	ClosedBy string `json:"closedBy,omitempty"`
}

type reportRecord struct {
	Report
	Note []byte `json:"note,omitempty"` // sealed
}

// eachReport runs do for each report as stored, its note still sealed, and
// counts the records that do not read. One damaged record takes nothing from
// the others (C75).
func eachReport(tx *bolt.Tx, do func(reportRecord)) (damaged int) {
	_ = tx.Bucket(bucketReports).ForEach(func(k, v []byte) error {
		var rec reportRecord
		if jsonUnmarshal(v, &rec) != nil || rec.ID != string(k) {
			damaged++
		} else {
			do(rec)
		}
		return nil
	})
	return damaged
}

// AddReport stores a new report and returns it with its ID and time.
func (s *Store) AddReport(r Report) (Report, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return Report{}, err
	}
	r.ID = hex.EncodeToString(raw)
	r.At = s.now().Unix()
	r.Closed, r.ClosedBy = 0, ""
	err := s.db.Update(func(tx *bolt.Tx) error {
		if err := s.dropHandledReports(tx); err != nil {
			return err
		}
		// Of each person at most MaxOpenFrom count, so what one sent before
		// there was that limit keeps no one else out either.
		open, from := 0, map[string]int{}
		eachReport(tx, func(rec reportRecord) {
			if rec.Closed != 0 {
				return
			}
			if from[rec.From]++; from[rec.From] <= MaxOpenFrom {
				open++
			}
		})
		if from[r.From] >= MaxOpenFrom {
			return ErrOwnReports
		}
		if open >= MaxOpenReports {
			return ErrFull
		}
		rec := reportRecord{Report: r}
		if r.Note != "" {
			rec.Note = s.seal("report/"+r.ID, []byte(r.Note))
		}
		return put(tx, bucketReports, r.ID, rec)
	})
	return r, err
}

// Reports lists reports, open ones first, newest first within each, and says
// how many records are damaged and left out. A note that does not open costs
// only the note.
func (s *Store) Reports() (out []Report, damaged int, err error) {
	err = s.db.View(func(tx *bolt.Tx) error {
		damaged = eachReport(tx, func(rec reportRecord) {
			r := rec.Report
			if len(rec.Note) > 0 {
				note, err := s.open("report/"+r.ID, rec.Note)
				r.Note, r.NoteLost = string(note), err != nil
			}
			out = append(out, r)
		})
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Closed == 0) != (out[j].Closed == 0) {
			return out[i].Closed == 0
		}
		return out[i].At > out[j].At
	})
	return out, damaged, err
}

// OpenReports counts the reports no admin has handled yet. It opens no note.
func (s *Store) OpenReports() (int, error) {
	n := 0
	err := s.db.View(func(tx *bolt.Tx) error {
		eachReport(tx, func(rec reportRecord) {
			if rec.Closed == 0 {
				n++
			}
		})
		return nil
	})
	return n, err
}

// CloseReports marks reports handled by admin, those of ids still open, and
// returns how many it marked. When none was open it says why: ErrRefused when
// one was handled before, ErrNotFound when there is none of them.
func (s *Store) CloseReports(ids []string, admin string) (int, error) {
	n := 0
	err := s.db.Update(func(tx *bolt.Tx) error {
		none := ErrNotFound
		for _, id := range ids {
			rec, err := get[reportRecord](tx, bucketReports, id)
			if errors.Is(err, ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if rec.Closed != 0 {
				none = ErrRefused
				continue
			}
			rec.Closed, rec.ClosedBy = s.now().Unix(), admin
			if err := put(tx, bucketReports, id, rec); err != nil {
				return err
			}
			n++
		}
		if n == 0 {
			return none
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// dropHandledReports deletes reports handled more than ReportKeep ago: when a
// new one comes, and with the sweep, so they go even when none does. A
// damaged record stays, as no one can tell what it was.
func (s *Store) dropHandledReports(tx *bolt.Tx) error {
	var stale []string
	eachReport(tx, func(rec reportRecord) {
		if rec.Closed != 0 && s.now().Sub(time.Unix(rec.Closed, 0)) > ReportKeep {
			stale = append(stale, rec.ID)
		}
	})
	for _, id := range stale {
		if err := tx.Bucket(bucketReports).Delete([]byte(id)); err != nil {
			return err
		}
	}
	return nil
}
