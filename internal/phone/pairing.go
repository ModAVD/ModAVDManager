package phone

import (
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"math/big"
	"time"
)

const (
	codeLife = 2 * time.Minute
	codeTry  = 5
	// openLife: the computer's page says every 20 seconds that it is open; without that for this long, it is not.
	openLife    = 60 * time.Second
	requestLife = 2 * time.Minute
	// A phone that asks makes a window pop up on the computer, whoever holds it.
	requestMax   = 6
	requestSpan  = 10 * time.Minute
	refusedQuiet = 5 * time.Minute
	// wrongMax: wrong codes in all, over any number of codes, until somebody at the computer closes the page and
	// opens it again or asks for a new code, or a phone gets in. Five tries per code alone would add up while nobody is there: a phone may ask again
	// and again, and an open page gets a new code every two minutes.
	wrongMax = 20
)

// codes is what gets one phone in: the six digits on the computer, or the long text inside its QR code.
type codes struct {
	code    string
	secret  string // "" while the computer's page is closed: then nobody shows the QR code
	expires time.Time
	left    int  // tries of the six digits; 0 ends the whole set
	used    bool // a phone got in with it
}

type request struct {
	id      string
	expires time.Time
}

// pairing decides which phone gets in. The server's lock guards it. There is one set of codes at a time, for the page and
// for a phone that asks, so every wrong try counts, wherever it comes from.
type pairing struct {
	openUntil time.Time
	set       *codes
	req       *request
	asked     []time.Time // when phones asked, the last requestSpan
	quiet     time.Time   // after 拒绝: no phone may ask until then
	wrong     int
	// shown: the page was opened and has not said that it is closed. Silence is not enough: a minimized window may speak
	// once a minute only, and wrong must not begin anew with every pause.
	shown bool
}

func (p *pairing) isOpen(now time.Time) bool { return now.Before(p.openUntil) }

func (c *codes) valid(now time.Time) bool {
	return c != nil && !c.used && c.left > 0 && now.Before(c.expires)
}

func newCodes(now time.Time, open bool) *codes {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		panic(err) // crypto/rand does not fail
	}
	c := &codes{code: fmt.Sprintf("%06d", n), expires: now.Add(codeLife), left: codeTry}
	if open {
		c.secret = randomText(24)
	}
	return c
}

// expire forgets what is over: a request nobody answered, the codes once neither the page nor a request needs them.
func (p *pairing) expire(now time.Time) (changed bool) {
	if p.req != nil && (!now.Before(p.req.expires) || !p.set.valid(now)) {
		p.req, changed = nil, true
	}
	if p.set != nil && !p.isOpen(now) {
		if p.req == nil {
			p.set, changed = nil, true
		} else if p.set.secret != "" {
			p.set.secret, changed = "", true
		}
	}
	return changed
}

// open: the computer's page is on the screen (it says so again and again).
func (p *pairing) open(now time.Time) {
	p.expire(now)
	fresh := !p.isOpen(now)
	p.openUntil = now.Add(openLife)
	if !p.shown {
		p.shown, p.wrong = true, 0
	}
	switch {
	case p.wrong >= wrongMax, p.set != nil && p.set.left == 0 && !fresh:
		// too many wrong tries: only 换一组 gives a new code
	case !p.set.valid(now):
		p.set = newCodes(now, true)
	case p.set.secret == "":
		p.set.secret = randomText(24)
	}
}

// close: the page is gone, and with it the codes, unless a phone that asked still needs the digits.
func (p *pairing) close(now time.Time) {
	p.openUntil, p.shown = time.Time{}, false
	p.expire(now)
}

// renew: 换一组. The old codes are worth nothing from now on.
func (p *pairing) renew(now time.Time) {
	p.expire(now)
	p.openUntil = now.Add(openLife)
	p.shown, p.wrong = true, 0
	p.set = newCodes(now, true)
	if p.req != nil && p.req.expires.After(p.set.expires) {
		p.set.expires = p.req.expires
	}
}

// ask: a phone without a key wants in. It learns nothing but how long the computer waits.
func (p *pairing) ask(now time.Time) (time.Duration, *Refusal) {
	p.expire(now)
	if now.Before(p.quiet) {
		return 0, refuse(429, "slow_down")
	}
	if p.req != nil {
		return p.req.expires.Sub(now), nil // one window at a time; a second phone waits with the first
	}
	recent := p.asked[:0]
	for _, t := range p.asked {
		if now.Sub(t) < requestSpan {
			recent = append(recent, t)
		}
	}
	p.asked = recent
	if p.wrong >= wrongMax {
		return 0, refuse(403, "closed")
	}
	if len(p.asked) >= requestMax {
		return 0, refuse(429, "slow_down")
	}
	p.asked = append(p.asked, now)
	p.req = &request{id: randomHex(8), expires: now.Add(requestLife)}
	if !p.set.valid(now) {
		p.set = newCodes(now, p.isOpen(now))
	}
	p.set.expires = p.req.expires // never earlier than before: codeLife is not longer than requestLife
	return requestLife, nil
}

// refuseRequest: 拒绝. The codes go with it; an open page gets new ones.
func (p *pairing) refuseRequest(id string, now time.Time) bool {
	p.expire(now)
	if p.req == nil || p.req.id != id {
		return false
	}
	p.req, p.set = nil, nil
	p.quiet = now.Add(refusedQuiet)
	if p.isOpen(now) && p.wrong < wrongMax {
		p.set = newCodes(now, true)
	}
	return true
}

// try checks what a phone sent. nil: it is right, and take uses it up. Only the digits have a limited number of tries:
// the long text cannot be guessed, and an old QR code opened again must not cost the user the current one.
func (p *pairing) try(secret, code string, now time.Time) *Refusal {
	over := p.set != nil && !p.set.valid(now)
	p.expire(now)
	switch {
	case over:
		return refuse(403, "pair_over")
	case p.set == nil && now.Before(p.quiet):
		return refuse(403, "refused")
	case p.set == nil:
		return refuse(403, "pair_closed")
	}
	if secret != "" {
		if p.set.secret == "" || subtle.ConstantTimeCompare([]byte(secret), []byte(p.set.secret)) != 1 {
			return refuse(403, "pair_over")
		}
		return nil
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(p.set.code)) == 1 {
		return nil
	}
	p.set.left--
	p.wrong++
	if p.set.left == 0 || p.wrong >= wrongMax {
		p.set.left = 0
		p.req = nil
		return refuse(403, "pair_over")
	}
	r := refuse(403, "pair_wrong")
	r.Left = p.set.left
	return r
}

// take uses the codes up: they let exactly one phone in.
func (p *pairing) take() {
	p.set.used = true
	p.req = nil
	p.wrong = 0
}
