package server

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// everyDevice is whose devices a message must all reach, as the app says when
// it sends one: with ?every=to the recipient's, and with ?every=own the
// sender's other ones. ?without=to.3 is a device it leaves out and knows of,
// such as one whose keys do not check out. The address of a request holds
// device numbers only, never who writes to whom. An app of version 0.2.0 asks
// for neither and is answered as it was.
type everyDevice struct {
	to, own       bool
	toBut, ownBut []uint32
}

// maxWithout is how many devices an app may say it leaves out. It knows at
// most proto.MaxDevices of each person, and that many it was told of.
const maxWithout = 4 * proto.MaxDevices

// readEvery reads what the app asks for. Anything it does not know is
// refused, so no app believes it is checked when it is not.
func readEvery(q url.Values) (everyDevice, bool) {
	var e everyDevice
	for _, v := range q["every"] {
		switch {
		case v == "to" && !e.to:
			e.to = true
		case v == "own" && !e.own:
			e.own = true
		default:
			return e, false
		}
	}
	if len(q["without"]) > maxWithout {
		return e, false
	}
	for _, v := range q["without"] {
		who, number, _ := strings.Cut(v, ".")
		id, ok := readDeviceNumber(number)
		switch {
		case ok && who == "to" && e.to:
			e.toBut = append(e.toBut, id)
		case ok && who == "own" && e.own:
			e.ownBut = append(e.ownBut, id)
		default:
			return e, false
		}
	}
	return e, true
}

// recipient is the one person other than the sender the envelopes are for,
// when the app asks for all of their devices. It is not ok with none or with
// several: the app sends a message to one person at a time.
func (e everyDevice) recipient(envs []proto.Envelope, from string) (to string, ok bool) {
	if !e.to {
		return "", true
	}
	for _, env := range envs {
		switch {
		case env.To == from || env.To == to:
		case to != "":
			return "", false
		default:
			to = env.To
		}
	}
	return to, to != ""
}

// here is what the store looks at as it takes a message that stays on this
// server, in the same change, so no device added just before is left out.
func (e everyDevice) here(to, from string, device uint32) []store.Every {
	var out []store.Every
	if e.to {
		out = append(out, store.Every{Address: to, But: e.toBut})
	}
	if e.own {
		out = append(out, store.Every{Address: from, But: append([]uint32{device}, e.ownBut...)})
	}
	return out
}

// partnerDevices is the devices of someone at a partner that user may write
// to, in the list this server last read from there, which is the one the app
// gets too. It asks the partner nothing, and is empty for anyone not listed,
// whom the rest of send answers about.
func (s *Server) partnerDevices(user, address string) []uint32 {
	_, domain, err := proto.Address(address)
	if err != nil {
		return nil
	}
	conn, err := s.st.Connection(domain)
	if err != nil || conn.State != store.Connected || !conn.Allows(user) {
		return nil
	}
	people, _, err := s.st.Directory(domain)
	if err != nil {
		return nil
	}
	for _, p := range people {
		if p.Address != address || p.Left != nil {
			continue
		}
		out := make([]uint32, len(p.Devices))
		for i, d := range p.Devices {
			out[i] = d.Device
		}
		return out
	}
	return nil
}

// missed is the devices a message leaves out that it should have reached.
type missed struct {
	To  []uint32 `json:"to,omitempty"`
	Own []uint32 `json:"own,omitempty"`
}

// devicesChanged tells the app to read the directory and try again, with the
// devices it left out, when that is why. Nothing of the message was taken.
func devicesChanged(w http.ResponseWriter, m missed) {
	out := map[string]any{"error": "That person's devices changed. Try again."}
	if len(m.To) > 0 || len(m.Own) > 0 {
		out["missing"] = m
	}
	writeJSON(w, http.StatusConflict, out)
}
