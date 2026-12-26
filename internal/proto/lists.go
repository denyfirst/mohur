package proto

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// A JSON array from someone else is read one element at a time against its
// limit. Read whole first, a long array of tiny values, such as [0,0,...] or
// [{},{},...], would become that many elements in memory, many times the
// size of the request, before its length could be checked (S49).
var (
	ErrTooMany = errors.New("a list longer than allowed")
	errNotList = errors.New("not a list")
)

// EachOf reads data, a JSON array, calling each with a decoder at each
// element in turn, and refuses data with ErrTooMany once it has more than
// max elements, before each is called for one past max. strict refuses
// fields an element does not have. null is an empty list; anything after
// the list is refused.
func EachOf(data []byte, max int, strict bool, each func(*json.Decoder) error) error {
	// JSON's four spaces only: TrimSpace takes others too, such as \v.
	if string(bytes.Trim(data, " \t\r\n")) == "null" {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if strict {
		dec.DisallowUnknownFields()
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('[') {
		return errNotList
	}
	for n := 0; dec.More(); n++ {
		if n == max {
			return ErrTooMany
		}
		if err := each(dec); err != nil {
			return err
		}
	}
	if t, err := dec.Token(); err != nil || t != json.Delim(']') {
		return errNotList
	}
	if _, err := dec.Token(); err != io.EOF {
		return errNotList
	}
	return nil
}

// ListOf reads data, a JSON array of at most max elements, as EachOf does.
func ListOf[T any](data []byte, max int, strict bool) ([]T, error) {
	list := []T{}
	err := EachOf(data, max, strict, func(dec *json.Decoder) error {
		var v T
		if err := dec.Decode(&v); err != nil {
			return err
		}
		list = append(list, v)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return list, nil
}

// Blobs are the files an envelope names: at most MaxBlobsPerEnv, so a
// longer list is refused as it is read.
type Blobs []string

// UnmarshalJSON reads at most MaxBlobsPerEnv files.
func (b *Blobs) UnmarshalJSON(data []byte) (err error) {
	*b, err = ListOf[string](data, MaxBlobsPerEnv, true)
	return err
}

// Devices are a person's certified devices: at most MaxDevices, so a longer
// list is refused as it is read. A partner's newer Mohur may add fields to a
// certificate; they are not refused.
type Devices []DeviceCert

// UnmarshalJSON reads at most MaxDevices certificates.
func (d *Devices) UnmarshalJSON(data []byte) (err error) {
	*d, err = ListOf[DeviceCert](data, MaxDevices, false)
	return err
}
