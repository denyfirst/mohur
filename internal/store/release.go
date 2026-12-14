package store

import (
	"encoding/json"
	"fmt"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/denyfirst/mohur/internal/release"
)

// A database keeps the newest release that opened it, and an older release
// refuses it: Mohur never goes back to an older release, which lacks the
// newer one's fixes and may misread what it wrote. An upgrade goes straight
// to the latest release, so every release opens what any older one wrote.
// Development builds neither check it nor move it on.
const releaseKey = "release"

// OlderError refuses a release older than the newest one that opened the
// data it was given.
type OlderError struct {
	// What is the data, as the sentence begins: "this server's data was last
	// opened by".
	What    string
	Newest  string // the newest release that opened it
	Running string // this program's release
}

func (e *OlderError) Error() string {
	return fmt.Sprintf("%s Mohur %s, and this is %s, an older release, so nothing was changed. Mohur does not go back to an older release: install %s or newer", e.What, e.Newest, e.Running, e.Newest)
}

// newestRelease is the newest release that opened the database tx reads, or
// "" when no release did.
func newestRelease(tx *bolt.Tx) string {
	b := tx.Bucket(bucketMeta)
	if b == nil {
		return ""
	}
	var v string
	if raw := b.Get([]byte(releaseKey)); raw == nil || json.Unmarshal(raw, &v) != nil || !release.Is(v) {
		return ""
	}
	return v
}

// releaseIn is the newest release that opened the database file at path,
// or "" when none did or it cannot be read.
func releaseIn(path string) string {
	var v string
	_ = guarded(func() error {
		db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: time.Second, ReadOnly: true})
		if err != nil {
			return err
		}
		defer db.Close()
		return db.View(func(tx *bolt.Tx) error {
			v = newestRelease(tx)
			return nil
		})
	})
	return v
}

// newest is the newest release among vs, or "" when none is a release.
func newest(vs ...string) string {
	out := ""
	for _, v := range vs {
		if release.Is(v) && (out == "" || release.Newer(out, v)) {
			out = v
		}
	}
	return out
}
