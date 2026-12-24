package phone

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"modavd/internal/host"
	"modavd/internal/remotemodule"
)

const (
	// DefaultPort is used until the user picks another one.
	DefaultPort = 20080
	minPort     = 1024
	maxDevices  = 20
	// deviceIdle: a phone that has not been used for this long has to be paired again.
	deviceIdle = 30 * 24 * time.Hour
	// undoTime: how long a removed phone can be put back.
	undoTime = 10 * time.Second
	// seenEvery: the time of the last use goes to the disk this often, not with every request.
	seenEvery   = time.Hour
	fileVersion = 1
	maxNetworks = 20
	maxFile     = 64 << 10
)

// device is one paired phone. Its key is only known to the phone: the file has the hash.
type device struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"` // guessed from its User-Agent, for people; nothing is decided by it
	Hash    string    `json:"key"`  // hex SHA-256 of the key (32 random bytes, so a plain hash is enough)
	Paired  time.Time `json:"paired"`
	Seen    time.Time `json:"seen"`
	Control bool      `json:"control"`
	// Via is remotemodule.WayMesh or WayPublic for a phone that came through the module; its key is good there only.
	Via string `json:"via,omitempty"`
}

// over: the phone has to be paired again.
func (d device) over(now time.Time) bool {
	return now.Sub(d.Seen) >= deviceIdle || d.Via != "" && now.Sub(d.Paired) >= remoteLife
}

// settings is the file: one per Windows user and installation.
type settings struct {
	Version int      `json:"v"`
	Enabled bool     `json:"enabled"`
	Port    int      `json:"port"`
	Cookie  string   `json:"cookie"` // the end of the cookie's name: cookies are per host, not per port
	Devices []device `json:"devices"`
	// Networks are the public ones the user has chosen (placeOf), the latest last.
	Networks []string `json:"networks"`
	// Remote is the module the user has imported; nil, as it is for everybody else: none.
	Remote *remoteSet `json:"remote,omitempty"`
}

// SettingsPath is the file of the ModAVD installation in rootDir, next to the Windows user's other settings.
func SettingsPath(rootDir string) string {
	dir := host.UserSettingsDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "phone-"+host.ManagerRootKey(rootDir)+".json")
}

var (
	cookieForm = regexp.MustCompile(`^[0-9a-f]{8}$`)
	idForm     = regexp.MustCompile(`^[0-9a-f]{16}$`)
	hashForm   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	placeForm  = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

func defaults() settings {
	return settings{Version: fileVersion, Port: DefaultPort, Cookie: randomHex(4), Devices: []device{}}
}

// errUnread: the file is there, but could not be read just now. Nothing is known of what it says.
var errUnread = errors.New("unread")

// load reads the settings. Anything that is not exactly what save writes gives the defaults, which are off and without
// phones, and the reason; there is no half of a file to be trusted.
func load(path string, now time.Time) (settings, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return defaults(), nil
	} else if err != nil {
		return defaults(), errors.Join(errUnread, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return defaults(), errors.Join(errUnread, err)
	}
	if len(data) > maxFile {
		return defaults(), errors.New("too large")
	}
	var s settings
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return defaults(), err
	}
	if err := s.check(); err != nil {
		return defaults(), err
	}
	kept := []device{}
	for _, d := range s.Devices {
		if d.Seen.After(now) { // the clock was wrong when it was written: it must not live on for years
			d.Seen = now
		}
		if d.Via != "" && (s.Remote == nil || d.Paired.After(now)) {
			continue
		}
		if !d.over(now) {
			kept = append(kept, d)
		}
	}
	s.Devices = kept
	return s, nil
}

func (s settings) check() error {
	if s.Version != fileVersion || !validPort(s.Port) || !cookieForm.MatchString(s.Cookie) || len(s.Devices) > maxDevices || len(s.Networks) > maxNetworks {
		return errors.New("not a file of this version")
	}
	ids, keys := map[string]bool{}, map[string]bool{}
	for _, d := range s.Devices {
		if !idForm.MatchString(d.ID) || !hashForm.MatchString(d.Hash) || ids[d.ID] || keys[d.Hash] || d.Name != cleanName(d.Name) {
			return fmt.Errorf("bad phone entry")
		}
		if d.Via != "" && (d.Control || d.Via != remotemodule.WayMesh && d.Via != remotemodule.WayPublic) {
			return fmt.Errorf("bad phone entry")
		}
		ids[d.ID], keys[d.Hash] = true, true
	}
	for _, n := range s.Networks {
		if !placeForm.MatchString(n) {
			return fmt.Errorf("bad network entry")
		}
	}
	return s.Remote.check()
}

// save writes the whole file next to the old one and swaps them.
func (s settings) save(path string) error {
	if path == "" {
		return os.ErrNotExist
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func validPort(p int) bool { return p >= minPort && p <= 65535 }

// newKey is a phone's key and its hash.
func newKey() (key, hash string) {
	key = randomText(32)
	return key, hashKey(key)
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// deviceByKey compares with every phone, whichever matches.
func (s *settings) deviceByKey(key string) *device {
	if len(key) > 128 {
		return nil
	}
	hash := []byte(hashKey(key))
	var found *device
	for i := range s.Devices {
		if subtle.ConstantTimeCompare(hash, []byte(s.Devices[i].Hash)) == 1 {
			found = &s.Devices[i]
		}
	}
	return found
}

func (s *settings) deviceByID(id string) *device {
	for i := range s.Devices {
		if s.Devices[i].ID == id {
			return &s.Devices[i]
		}
	}
	return nil
}

// drop takes a phone out and returns it.
func (s *settings) drop(id string) (device, bool) {
	for i, d := range s.Devices {
		if d.ID == id {
			kept := make([]device, 0, len(s.Devices))
			s.Devices = append(append(kept, s.Devices[:i]...), s.Devices[i+1:]...)
			return d, true
		}
	}
	return device{}, false
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b) // never fails: crypto/rand ends the program when the system gives no randomness
	return b
}

func randomHex(n int) string  { return hex.EncodeToString(randomBytes(n)) }
func randomText(n int) string { return base64.RawURLEncoding.EncodeToString(randomBytes(n)) }

const maxName = 24

// cleanName keeps what can be shown and written into a log line: letters, digits and a few signs.
func cleanName(name string) string {
	var out []rune
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(" ._-+()", r) {
			out = append(out, r)
		}
		if len(out) == maxName {
			break
		}
	}
	return strings.Join(strings.Fields(string(out)), " ")
}

var localeForm = regexp.MustCompile(`^[a-z]{2}([-_][A-Za-z]{2,4})?$`)

// nameOf guesses what to call a phone from its User-Agent: the model where the browser still says it (Chrome says K).
func nameOf(agent string) string {
	if len(agent) > 512 {
		agent = agent[:512]
	}
	for _, apple := range []string{"iPhone", "iPad"} {
		if strings.Contains(agent, apple) {
			return apple
		}
	}
	_, system, _ := strings.Cut(agent, "(")
	system, _, _ = strings.Cut(system, ")")
	if _, after, ok := strings.Cut(system, "Android"); ok {
		fields := strings.Split(after, ";")
		for _, f := range fields[1:] {
			f, _, _ = strings.Cut(strings.TrimSpace(f), " Build/")
			if f = cleanName(f); f != "" && f != "K" && f != "wv" && !localeForm.MatchString(f) {
				return f
			}
		}
		return "Android"
	}
	for _, known := range []string{"Windows", "Macintosh", "Linux"} {
		if strings.Contains(system, known) {
			return known
		}
	}
	return "Browser"
}

// freeName is name, or with a number behind it when another phone has it: most phones only say Android.
func (s *settings) freeName(name string) string {
	used := map[string]bool{}
	for _, d := range s.Devices {
		used[d.Name] = true
	}
	out := name
	for n := 2; used[out]; n++ {
		end := fmt.Sprintf(" %d", n)
		short := []rune(name)
		out = cleanName(string(short[:min(len(short), maxName-len(end))]) + end)
	}
	return out
}
