package server

import (
	"encoding/json"

	"github.com/denyfirst/mohur/internal/proto"
	"github.com/denyfirst/mohur/internal/store"
)

// The lists an app or a partner sends are read one element at a time
// against their limits, so a long list of tiny values is refused before it
// becomes that many elements here (S49).

// envelopeList is the envelopes one request carries: at most
// proto.MaxEnvelopesSend, each with only the fields an envelope has.
type envelopeList []proto.Envelope

func (l *envelopeList) UnmarshalJSON(data []byte) (err error) {
	*l, err = proto.ListOf[proto.Envelope](data, proto.MaxEnvelopesSend, true)
	return err
}

// bundleList is a partner's keys for one of its people: a bundle for each
// device, at most proto.MaxDevices.
type bundleList []proto.Bundle

func (l *bundleList) UnmarshalJSON(data []byte) (err error) {
	*l, err = proto.ListOf[proto.Bundle](data, proto.MaxDevices, false)
	return err
}

// personList is a partner's people: at most those it may choose for us and
// those who left there. An entry that cannot be read is dropped, as
// checkDirectory drops one that does not check; it still counts.
type personList []proto.Person

func (l *personList) UnmarshalJSON(data []byte) error {
	list := personList{}
	err := proto.EachOf(data, store.MaxChosen+maxDepartures, false, func(dec *json.Decoder) error {
		var p proto.Person
		if dec.Decode(&p) == nil {
			list = append(list, p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	*l = list
	return nil
}

// answerLimit bounds a partner's answer to path as it is read: a directory
// carries up to store.MaxChosen people and their devices; every other answer
// is small.
func answerLimit(path string) int64 {
	if path == "/fed/v1/directory" {
		return 32 << 20
	}
	return 64 << 10
}
