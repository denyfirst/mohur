package proto

import (
	"crypto/ed25519"
	"slices"
	"strconv"
	"strings"
	"time"
)

// OrgDoc is served at /.well-known/mohur and says who runs this server.
type OrgDoc struct {
	V      int    `json:"v"`
	Domain string `json:"domain"`
	Name   string `json:"name"`
	Server string `json:"server"`
	Key    string `json:"key"`
	Sig    string `json:"sig"`
}

// SignOrg fills in the document's signature.
func SignOrg(d *OrgDoc, key ed25519.PrivateKey) {
	d.V = 1
	d.Sig = Sign(key, ContextOrg, d.Domain, d.Name, d.Server, d.Key)
}

// Check validates every field and the signature, and returns the key.
func (d OrgDoc) Check() (ed25519.PublicKey, error) {
	key, err := PublicKey(d.Key)
	if err != nil || d.V != 1 {
		return nil, ErrInvalid
	}
	domain, err := Domain(d.Domain)
	if err != nil || domain != d.Domain {
		return nil, ErrInvalid
	}
	if s, err := ServerName(d.Server, d.Domain); err != nil || s != d.Server {
		return nil, ErrInvalid
	}
	if n, ok := DisplayName(d.Name); !ok || n != d.Name {
		return nil, ErrInvalid
	}
	if !Verify(key, d.Sig, ContextOrg, d.Domain, d.Name, d.Server, d.Key) {
		return nil, ErrInvalid
	}
	return key, nil
}

// TXT is the content of the _mohur.<domain> record.
type TXT struct {
	Server string
	Key    ed25519.PublicKey
}

// TXTValue is the record text an admin adds to DNS.
func TXTValue(server string, key ed25519.PublicKey) string {
	return "v=mohur1 server=" + server + " key=" + B64(key)
}

// ParseTXT reads the record for domain. Exactly one record must start with
// v=mohur1; two would leave the choice to whoever answers DNS.
func ParseTXT(records []string, domain string) (TXT, error) {
	found := MohurRecords(records)
	if len(found) != 1 {
		return TXT{}, ErrInvalid
	}
	fields := strings.Fields(found[0])
	var out TXT
	seen := map[string]bool{}
	for _, f := range fields[1:] {
		k, v, ok := strings.Cut(f, "=")
		if !ok || seen[k] {
			return TXT{}, ErrInvalid
		}
		seen[k] = true
		switch k {
		case "server":
			s, err := ServerName(v, domain)
			if err != nil {
				return TXT{}, ErrInvalid
			}
			out.Server = s
		case "key":
			key, err := PublicKey(v)
			if err != nil {
				return TXT{}, ErrInvalid
			}
			out.Key = key
		default:
			// Unknown fields are ignored so the record can grow.
		}
	}
	if out.Server == "" || out.Key == nil {
		return TXT{}, ErrInvalid
	}
	return out, nil
}

// MohurRecords picks the TXT records that are Mohur's: those that start
// v=mohur1. A name may hold other TXT records too.
func MohurRecords(records []string) []string {
	var found []string
	for _, r := range records {
		if r == "v=mohur1" || strings.HasPrefix(r, "v=mohur1 ") {
			found = append(found, r)
		}
	}
	return found
}

// DeviceCert is the organization's statement that a device belongs to a person.
type DeviceCert struct {
	Address     string `json:"address"`
	Name        string `json:"name"`
	Device      uint32 `json:"device"`
	IdentityKey string `json:"identityKey"`
	AuthKey     string `json:"authKey"`
	Issued      int64  `json:"issued"`
	Sig         string `json:"sig"`
}

func (c DeviceCert) fields() []string {
	return []string{c.Address, c.Name, strconv.FormatUint(uint64(c.Device), 10), c.IdentityKey, c.AuthKey, strconv.FormatInt(c.Issued, 10)}
}

// SignDevice fills in the certificate's signature.
func SignDevice(c *DeviceCert, key ed25519.PrivateKey) {
	c.Sig = Sign(key, ContextDevice, c.fields()...)
}

// IdentityKeyBytes is the serialized libsignal public key: a 0x05 type byte
// and 32 bytes.
func IdentityKeyBytes(s string) ([]byte, error) {
	b, err := UnB64(s)
	if err != nil || len(b) != 33 || b[0] != 0x05 {
		return nil, ErrInvalid
	}
	return b, nil
}

// Check validates the certificate against the organization key and domain.
func (c DeviceCert) Check(org ed25519.PublicKey, domain string) error {
	_, d, err := Address(c.Address)
	if err != nil || d != domain || c.Device < 1 || c.Device > MaxDeviceID || c.Issued <= 0 {
		return ErrInvalid
	}
	if n, ok := DisplayName(c.Name); !ok || n != c.Name {
		return ErrInvalid
	}
	if _, err := IdentityKeyBytes(c.IdentityKey); err != nil {
		return ErrInvalid
	}
	if _, err := PublicKey(c.AuthKey); err != nil {
		return ErrInvalid
	}
	if !Verify(org, c.Sig, ContextDevice, c.fields()...) {
		return ErrInvalid
	}
	return nil
}

// Envelope carries one libsignal ciphertext from one device to another.
// Servers fill in ID, From, FromDevice, FromCert and Time; the app only
// chooses the recipient and the ciphertext.
type Envelope struct {
	ID         string     `json:"id"`
	From       string     `json:"from"`
	FromDevice uint32     `json:"fromDevice"`
	FromCert   DeviceCert `json:"fromCert"`
	To         string     `json:"to"`
	ToDevice   uint32     `json:"toDevice"`
	Type       int        `json:"type"`
	Body       string     `json:"body"`
	Blobs      Blobs      `json:"blobs,omitempty"`
	Time       int64      `json:"time"`
}

// Ciphertext types, as libsignal numbers them.
const (
	TypeWhisper = 2
	TypePreKey  = 3
)

// Limits shared by servers and apps.
const (
	MaxBody          = 256 << 10
	MaxBlobsPerEnv   = 4
	MaxBlob          = 100<<20 + 64
	MaxEnvelopesSend = 32
	// MaxDevices is how many devices one person may have. A message then
	// goes to at most five of the recipient's and four more of the sender's.
	MaxDevices = 5
	// MaxDeviceID is the highest device number: the Signal protocol library
	// the apps use takes device numbers from 1 to 127. Numbers are never
	// given twice, so a person who used them all adds no more devices.
	MaxDeviceID   = 127
	QueueLifetime = 30 * 24 * time.Hour
	FedClockSkew  = 5 * time.Minute
)

// CheckShape validates the parts of an envelope a sender controls.
func (e Envelope) CheckShape() error {
	if _, _, err := Address(e.To); err != nil || e.ToDevice < 1 || e.ToDevice > MaxDeviceID {
		return ErrInvalid
	}
	if e.Type != TypeWhisper && e.Type != TypePreKey {
		return ErrInvalid
	}
	body, err := UnB64(e.Body)
	if err != nil || len(body) == 0 || len(body) > MaxBody {
		return ErrInvalid
	}
	if len(e.Blobs) > MaxBlobsPerEnv {
		return ErrInvalid
	}
	for _, b := range e.Blobs {
		if !ID(b) {
			return ErrInvalid
		}
	}
	return nil
}

// LeftOut is which of the devices in have, all of the person at address, none
// of envs is for, less those in but.
func LeftOut(envs []Envelope, address string, have, but []uint32) []uint32 {
	var out []uint32
	for _, id := range have {
		if !slices.Contains(but, id) && !slices.ContainsFunc(envs, func(e Envelope) bool { return e.To == address && e.ToDevice == id }) {
			out = append(out, id)
		}
	}
	return out
}

// ID reports whether s is a server-made identifier: 16 random bytes, base64url.
func ID(s string) bool {
	b, err := UnB64(s)
	return err == nil && len(b) == 16
}

// PreKey is a public one-time or signed prekey as the app uploaded it.
type PreKey struct {
	ID  uint32 `json:"id"`
	Pub string `json:"pub"`
	Sig string `json:"sig,omitempty"`
}

// Bundle is what a sender needs to start a session with one device.
type Bundle struct {
	Cert           DeviceCert `json:"cert"`
	RegistrationID uint32     `json:"registrationId"`
	PreKey         *PreKey    `json:"preKey,omitempty"`
	SignedPreKey   PreKey     `json:"signedPreKey"`
	KyberPreKey    PreKey     `json:"kyberPreKey"`
}

// Person is one entry in a directory. A person who left has no devices and
// carries their organization's signed Departure instead; servers from before
// departures skip such an entry, as it has no device.
type Person struct {
	Address string     `json:"address"`
	Name    string     `json:"name"`
	Devices Devices    `json:"devices"`
	Left    *Departure `json:"left,omitempty"`
}

// Departure is an organization's statement that a person left it. Their
// address is never given to anyone else, so apps refuse any later
// certificate for it.
type Departure struct {
	Address string `json:"address"`
	Name    string `json:"name"`
	Left    int64  `json:"left"`
	Sig     string `json:"sig"`
}

func (d Departure) fields() []string {
	return []string{d.Address, d.Name, strconv.FormatInt(d.Left, 10)}
}

// SignDeparture fills in the departure's signature.
func SignDeparture(d *Departure, key ed25519.PrivateKey) {
	d.Sig = Sign(key, ContextLeft, d.fields()...)
}

// Check validates the departure against the organization key and domain.
func (d Departure) Check(org ed25519.PublicKey, domain string) error {
	_, dom, err := Address(d.Address)
	if err != nil || dom != domain || d.Left <= 0 {
		return ErrInvalid
	}
	if n, ok := DisplayName(d.Name); !ok || n != d.Name {
		return ErrInvalid
	}
	if !Verify(org, d.Sig, ContextLeft, d.fields()...) {
		return ErrInvalid
	}
	return nil
}
