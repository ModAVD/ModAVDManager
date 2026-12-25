//go:build windows

package ui

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"modavd/internal/buildinfo"
)

// frontEnd is a third-party front end: it has the state file and API.md ("第三方界面怎么连接"), and nothing of the
// manager's code. Everything it reads is plain JSON.
type frontEnd struct {
	t     *testing.T
	state map[string]any // the state file
}

func (c frontEnd) send(method, path, body string, header ...string) (int, map[string]any) {
	c.t.Helper()
	base := c.state["url"].(string)
	req, err := http.NewRequest(method, base+path, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Cookie", fmt.Sprintf("modavd_ui_%v=%v", c.state["port"], c.state["token"]))
	if method != http.MethodGet {
		req.Header.Set("Origin", strings.TrimSuffix(base, "/"))
		req.Header.Set("Content-Type", "application/json")
	}
	for k := 0; k+1 < len(header); k += 2 {
		req.Header.Set(header[k], header[k+1])
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		c.t.Fatalf("%s %s: %v: %s", method, path, err, data)
	}
	return resp.StatusCode, out
}

func (c frontEnd) want(status int, method, path, body string) map[string]any {
	c.t.Helper()
	got, out := c.send(method, path, body)
	if got != status {
		c.t.Fatalf("%s %s: status %d, want %d: %v", method, path, got, status, out)
	}
	return out
}

// follow is the event stream: every event is handed to the channel, with the instance list first.
func (c frontEnd) follow() <-chan [2]string {
	c.t.Helper()
	req, err := http.NewRequest(http.MethodGet, c.state["url"].(string)+"api/events", nil)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Cookie", fmt.Sprintf("modavd_ui_%v=%v", c.state["port"], c.state["token"]))
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		c.t.Fatalf("events: %v %v", resp, err)
	}
	c.t.Cleanup(func() { resp.Body.Close() })
	events := make(chan [2]string, 1024)
	go func() {
		defer close(events)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(nil, 4<<20)
		var name string
		for sc.Scan() {
			if v, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
				name = v
			} else if v, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				events <- [2]string{name, v}
			}
		}
	}()
	return events
}

// ended follows the job through its events until it no longer runs; steps is how many had progress before that.
func (c frontEnd) ended(events <-chan [2]string, id any) (job map[string]any, steps int) {
	c.t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				c.t.Fatal("the event stream ended")
			}
			if ev[0] != "job" {
				continue
			}
			var v map[string]any
			if err := json.Unmarshal([]byte(ev[1]), &v); err != nil {
				c.t.Fatal(err)
			}
			if v["id"] != id {
				continue
			}
			if v["state"] != "running" {
				return v, steps
			}
			if v["progress"] != nil {
				steps++
			}
		case <-timeout:
			c.t.Fatalf("job %v did not end", id)
		}
	}
}

// TestFrontEndFollowsTheDoc is a third-party front end doing what API.md says: connect, list, create, boot and watch
// the progress, cancel, shut down.
func TestFrontEndFollowsTheDoc(t *testing.T) {
	h := newHarness(t, nil)
	u, err := url.Parse(h.ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	// what the state file says (cmd/modavd-gui: TestStateFileKeepsItsFormat)
	c := frontEnd{t, map[string]any{"url": h.ts.URL + "/", "port": u.Port(), "token": testToken}}

	info := c.want(http.StatusOK, "GET", "api/info", "")
	if info["api_version"] != float64(buildinfo.HTTPAPIVersion) || info["root"].(map[string]any)["root"] != fakeRoot.Root {
		t.Fatalf("info: %v", info)
	}
	events := c.follow()
	select {
	case ev := <-events:
		if ev[0] != "instances" || !strings.Contains(ev[1], `"instances":[{"index":3,`) {
			t.Fatalf("first event: %q", ev)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no instance list after connecting")
	}

	// a stale token, as after an update: 401 says read the state file again; no Origin or another page's: 403
	stale := frontEnd{t, map[string]any{"url": c.state["url"], "port": c.state["port"], "token": "the-one-before"}}
	for _, x := range []struct {
		who    frontEnd
		origin string
		status int
		code   string
	}{{stale, h.ts.URL, 401, "unauthorized"}, {c, "", 403, "forbidden"}, {c, "http://127.0.0.1:1", 403, "forbidden"}} {
		status, out := x.who.send("POST", "api/instances/3/start", "{}", "Origin", x.origin)
		if e, _ := out["error"].(map[string]any); status != x.status || e["code"] != x.code {
			t.Errorf("origin %q: %d %v, want %d %s", x.origin, status, out, x.status, x.code)
		}
	}

	job := c.want(http.StatusAccepted, "POST", "api/instances", `{"title":"new one"}`)
	if done, _ := c.ended(events, job["id"]); done["state"] != "done" || done["kind"] != "create" ||
		done["result"].(map[string]any)["title"] != "new one" {
		t.Fatalf("create: %v", done)
	}

	job = c.want(http.StatusAccepted, "POST", "api/instances/3/start", "{}")
	if done, steps := c.ended(events, job["id"]); done["state"] != "done" || steps == 0 || done["error"] != nil {
		t.Fatalf("start: %d steps, %v", steps, done)
	}
	if in := c.want(http.StatusOK, "GET", "api/instances/3", ""); in["status"] != "online" || in["running"] != true {
		t.Fatalf("after start: %v", in)
	}

	gate := make(chan struct{})
	h.f.mu.Lock()
	h.f.startGate = gate
	h.f.mu.Unlock()
	defer close(gate)
	job = c.want(http.StatusAccepted, "POST", "api/instances/4/start", "{}")
	c.want(http.StatusOK, "POST", fmt.Sprintf("api/jobs/%v/cancel", job["id"]), "{}")
	if done, _ := c.ended(events, job["id"]); done["state"] != "canceled" {
		t.Fatalf("cancel: %v", done)
	}

	job = c.want(http.StatusAccepted, "POST", "api/instances/3/stop", "{}")
	if done, _ := c.ended(events, job["id"]); done["state"] != "done" {
		t.Fatalf("stop: %v", done)
	}
	if in := c.want(http.StatusOK, "GET", "api/instances/3", ""); in["status"] != "offline" {
		t.Fatalf("after stop: %v", in)
	}
}
