package store

import (
	"crypto/cipher"
	"encoding/json"
	"fmt"

	bolt "go.etcd.io/bbolt"
)

// KeyError means the instance key does not fit the server's data: it is
// missing, or it opens nothing the data holds sealed. Nothing was changed.
type KeyError struct {
	// Key is the instance key file.
	Key string
	// Data is the data directory, or "" when there is no data to open yet.
	Data string
	// Missing means the key file does not exist.
	Missing bool
	// err is why the key could not be read.
	err error
}

// Unwrap returns why the key could not be read, if it could not.
func (e *KeyError) Unwrap() error { return e.err }

func (e *KeyError) Error() string {
	switch {
	case e.Missing && e.Data == "":
		return fmt.Sprintf("the instance key %s is missing, so nothing was changed", e.Key)
	case e.Missing:
		return fmt.Sprintf("the instance key %s is missing, and %s holds this server's data, so nothing was changed. Only the key the data was made with opens it: put that key back at %s", e.Key, e.Data, e.Key)
	}
	return fmt.Sprintf("the instance key %s does not open this server's data in %s, so nothing was changed. Put back the key the data was made with", e.Key, e.Data)
}

// keyOpens says whether the instance key opens what the database holds
// sealed with it: the organization's key, the admins' authenticator seeds
// and the certificate records. One that opens is enough, so a damaged record
// does not keep the server from starting. With nothing sealed yet, any key
// opens it.
func keyOpens(tx *bolt.Tx, aead cipher.AEAD) bool {
	sealed := false
	if b := tx.Bucket(bucketMeta); b != nil {
		var o Org
		if raw := b.Get([]byte("org")); raw != nil && json.Unmarshal(raw, &o) == nil && len(o.Priv) > 0 {
			sealed = true
			if opens(aead, "org", o.Priv) {
				return true
			}
		}
	}
	if b := tx.Bucket(bucketAdmins); b != nil {
		c := b.Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			var a Admin
			if json.Unmarshal(v, &a) != nil || len(a.Seed) == 0 {
				continue
			}
			sealed = true
			if opens(aead, "admin/"+a.Username, a.Seed) {
				return true
			}
		}
	}
	if b := tx.Bucket(bucketACME); b != nil {
		c := b.Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			if v == nil {
				continue
			}
			sealed = true
			if opens(aead, "acme/"+string(k), v) {
				return true
			}
		}
	}
	return !sealed
}

// opens says whether sealed opens with aead as the record named label.
func opens(aead cipher.AEAD, label string, sealed []byte) bool {
	plain, err := unseal(aead, label, sealed)
	clear(plain)
	return err == nil
}
