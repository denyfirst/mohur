package store

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"strings"

	"github.com/denyfirst/mohur/internal/proto"
	bolt "go.etcd.io/bbolt"
)

// MaxQueued bounds the envelopes waiting for one device, and MaxQueuedBytes
// their bytes. Each device has its own bound, so one that nobody opens holds
// up none of the person's others; and no one sender may take it all, so none
// can keep everyone else's mail from a device (S5). All of one partner's
// people together may take a half, as the partner could make up as many of
// them as it likes, and one person, there or here, a quarter. The copies of
// what a person sent from another of their devices may take a half too: they
// hold up nobody's mail but that person's own.
const (
	MaxQueued      = 10000
	MaxQueuedBytes = 64 << 20

	groupShare  = 2
	senderShare = 4
)

// A person's waiting mail is keyed by device, then by the order it came, so
// each device's envelopes lie together and are read and counted without the
// others'. How many bytes an envelope takes here and who sent it follow, so
// what each sender has waiting is counted from the keys alone.
const (
	queueOrderLen = 12 // the device and the order
	queueKeyLen   = 16 // and the bytes; the sender's address follows
)

func devicePrefix(device uint32) []byte {
	return binary.BigEndian.AppendUint32(make([]byte, 0, queueKeyLen), device)
}

// queueKey is the key of an envelope that came as seq and takes size bytes.
func queueKey(e proto.Envelope, seq uint64, size int) []byte {
	k := binary.BigEndian.AppendUint64(devicePrefix(e.ToDevice), seq)
	k = binary.BigEndian.AppendUint32(k, uint32(size)) // #nosec G115 -- an envelope is far smaller than 4 GB
	return append(k, e.From...)
}

// tally is how many envelopes wait, and the bytes they take.
type tally struct {
	n     int
	bytes int64
}

func (t *tally) add(size int) {
	t.n++
	t.bytes += int64(size)
}

// fits reports whether one more envelope of size bytes stays within one
// share-th of what may wait for a device.
func (t *tally) fits(size, share int) bool {
	return (t.n+1)*share <= MaxQueued && (t.bytes+int64(size))*int64(share) <= MaxQueuedBytes
}

// waits is what waits for one device: in all, from each sender, by address,
// and from each organization's people together, by "@" and its domain.
type waits struct {
	all  tally
	from map[string]*tally
}

// waitingFor counts what waits for a device.
func waitingFor(b *bolt.Bucket, device uint32) *waits {
	w := &waits{from: map[string]*tally{}}
	p := devicePrefix(device)
	c := b.Cursor()
	for k, _ := c.Seek(p); k != nil && bytes.HasPrefix(k, p); k, _ = c.Next() {
		if len(k) >= queueKeyLen {
			w.add(string(k[queueKeyLen:]), int(binary.BigEndian.Uint32(k[queueOrderLen:])))
		}
	}
	return w
}

func (w *waits) of(key string) *tally {
	t := w.from[key]
	if t == nil {
		t = new(tally)
		w.from[key] = t
	}
	return t
}

// group is the key of a sender's organization in waits.from.
func group(from string) string { return from[strings.IndexByte(from, '@')+1:] }

func (w *waits) add(from string, size int) {
	w.all.add(size)
	w.of(from).add(size)
	w.of("@" + group(from)).add(size)
}

// take counts one more envelope of size bytes, unless it would go past a
// bound: what its sender, its sender's organization where that is a partner,
// or everyone together may have waiting for the device.
func (w *waits) take(e proto.Envelope, size int) bool {
	ok := w.all.fits(size, 1)
	switch here := group(e.To); {
	case e.From == e.To:
		ok = ok && w.of(e.From).fits(size, groupShare)
	case group(e.From) != here:
		ok = ok && w.of("@"+group(e.From)).fits(size, groupShare) && w.of(e.From).fits(size, senderShare)
	default:
		ok = ok && w.of(e.From).fits(size, senderShare)
	}
	if ok {
		w.add(e.From, size)
	}
	return ok
}

// migrateQueue gives waiting mail kept by earlier servers today's keys: up to
// 0.2.0 by the order it came alone, and later by its device and that order.
func migrateQueue(tx *bolt.Tx) error {
	q := tx.Bucket(bucketQueue)
	return q.ForEachBucket(func(user []byte) error {
		b := q.Bucket(user)
		type old struct{ k, v []byte }
		var olds []old
		_ = b.ForEach(func(k, v []byte) error {
			if len(k) < queueKeyLen {
				olds = append(olds, old{append([]byte(nil), k...), append([]byte(nil), v...)})
			}
			return nil
		})
		for _, o := range olds {
			if err := b.Delete(o.k); err != nil {
				return err
			}
			var x queued
			if (len(o.k) != 8 && len(o.k) != queueOrderLen) || json.Unmarshal(o.v, &x) != nil {
				continue
			}
			seq := binary.BigEndian.Uint64(o.k[len(o.k)-8:])
			if err := b.Put(queueKey(x.Env, seq, len(o.v)), o.v); err != nil {
				return err
			}
		}
		return nil
	})
}
