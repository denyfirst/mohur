package proto

import (
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"testing"
)

// A list is read up to its limit and no further; anything that is not one
// list, or not well formed, is refused (S49).
func TestAListIsReadOnlyUpToItsLimit(t *testing.T) {
	for _, c := range []struct {
		data string
		max  int
		want []int
		err  error
	}{
		{`[1,2,3]`, 3, []int{1, 2, 3}, nil},
		{` [ 1 , 2 ] `, 3, []int{1, 2}, nil},
		{`[]`, 3, []int{}, nil},
		{`[]`, 0, []int{}, nil},
		{`null`, 3, []int{}, nil},
		{" \t\r\nnull\n\r\t ", 3, []int{}, nil},
		{"null\v", 3, nil, errNotList}, // spaces elsewhere, not in JSON
		{"\fnull", 3, nil, errNotList},
		{"\u00a0null", 3, nil, errNotList},
		{`null null`, 3, nil, errNotList},
		{`[1,2,3,4]`, 3, nil, ErrTooMany},
		{`[1]`, 0, nil, ErrTooMany},
		{`{}`, 3, nil, errNotList},
		{`"[1]"`, 3, nil, errNotList},
		{`5`, 3, nil, errNotList},
		{``, 3, nil, errNotList},
		{`[1]]`, 3, nil, errNotList},
		{`[1][2]`, 3, nil, errNotList},
		{`[1,`, 3, nil, nil},
		{`[1 2]`, 3, nil, nil},
		{`[1,"a"]`, 3, nil, nil},
		{`[1,[2]]`, 3, nil, nil},
	} {
		got, err := ListOf[int]([]byte(c.data), c.max, true)
		switch {
		case c.err != nil && !errors.Is(err, c.err), c.err == nil && c.want == nil && err == nil:
			t.Errorf("%q: %v, %v; want %v", c.data, got, err, c.err)
		case c.want != nil && (err != nil || len(got) != len(c.want) || got == nil):
			t.Errorf("%q: %v, %v; want %v", c.data, got, err, c.want)
		case c.want != nil && strings.Trim(strings.Join(strings.Fields(strings.Trim(jsonOf(got), "[]")), ""), ",") != strings.Trim(jsonOf(c.want), "[]"):
			t.Errorf("%q: %v; want %v", c.data, got, c.want)
		case c.want == nil && got != nil:
			t.Errorf("%q gave %v with %v", c.data, got, err)
		}
	}

	// A strict list refuses fields its elements do not have.
	type item struct{ A int }
	for _, strict := range []bool{true, false} {
		got, err := ListOf[item]([]byte(`[{"A":1,"B":2}]`), 3, strict)
		if strict && err == nil || !strict && (err != nil || len(got) != 1 || got[0].A != 1) {
			t.Errorf("strict %v: %v, %v", strict, got, err)
		}
	}
}

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// allocated reports how many bytes f made.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// tiny is a JSON array of n empty objects.
func tiny(n int) string {
	return "[" + strings.TrimSuffix(strings.Repeat("{},", n), ",") + "]"
}

// A long list of tiny entries is refused before it becomes that many
// entries, wherever it is in what is read: the envelopes of a request, an
// envelope's files, a person's devices (S49).
func TestALongListOfTinyEntriesIsRefusedBeforeItIsMade(t *testing.T) {
	long := tiny(4 << 20 / 3)
	envelopes := []byte(long)
	files := []byte(`{"blobs":` + strings.ReplaceAll(long, "{}", `""`) + `}`)
	devices := []byte(`{"devices":` + long + `}`)
	for _, c := range []struct {
		name string
		read func() error
	}{
		{"envelopes", func() error { _, err := ListOf[Envelope](envelopes, MaxEnvelopesSend, true); return err }},
		{"an envelope's files", func() error { var e Envelope; return json.Unmarshal(files, &e) }},
		{"a person's devices", func() error { var p Person; return json.Unmarshal(devices, &p) }},
	} {
		var err error
		// Read whole, the envelopes alone would be about 300 MB.
		if n := allocated(func() { err = c.read() }); !errors.Is(err, ErrTooMany) || n > 1<<20 {
			t.Errorf("%s: %v after %d bytes made", c.name, err, n)
		}
	}
}

// Each list takes exactly as many entries as any Mohur sends.
func TestEachListTakesAsManyAsAnyMohurSends(t *testing.T) {
	if got, err := ListOf[Envelope]([]byte(tiny(MaxEnvelopesSend)), MaxEnvelopesSend, true); err != nil || len(got) != MaxEnvelopesSend {
		t.Fatalf("%d envelopes: %d, %v", MaxEnvelopesSend, len(got), err)
	}
	if _, err := ListOf[Envelope]([]byte(`[{"oops":1}]`), MaxEnvelopesSend, true); err == nil {
		t.Fatal("an envelope with a field envelopes do not have was taken")
	}
	ids := `"` + strings.Repeat("A", 22) + `"`
	for n := 0; n <= MaxBlobsPerEnv+1; n++ {
		var e Envelope
		err := json.Unmarshal([]byte(`{"blobs":[`+strings.TrimSuffix(strings.Repeat(ids+",", n), ",")+`]}`), &e)
		if ok := n <= MaxBlobsPerEnv; ok != (err == nil) || ok && len(e.Blobs) != n {
			t.Errorf("%d files: %d, %v", n, len(e.Blobs), err)
		}
	}
	for n := 0; n <= MaxDevices+1; n++ {
		var p Person
		err := json.Unmarshal([]byte(`{"devices":`+tiny(n)+`}`), &p)
		if ok := n <= MaxDevices; ok != (err == nil) || ok && len(p.Devices) != n {
			t.Errorf("%d devices: %d, %v", n, len(p.Devices), err)
		}
	}
	// A newer Mohur's certificate may carry more; a person is not refused
	// for it.
	var p Person
	if err := json.Unmarshal([]byte(`{"devices":[{"device":1,"later":true}]}`), &p); err != nil || len(p.Devices) != 1 || p.Devices[0].Device != 1 {
		t.Fatalf("a newer certificate: %+v, %v", p, err)
	}
	// No files and no devices stay as they were written.
	var e Envelope
	if err := json.Unmarshal([]byte(`{"blobs":null}`), &e); err != nil || len(e.Blobs) != 0 {
		t.Fatalf("no files: %+v, %v", e, err)
	}
	if b, _ := json.Marshal(Envelope{}); strings.Contains(string(b), "blobs") {
		t.Fatalf("an envelope without files: %s", b)
	}
}
