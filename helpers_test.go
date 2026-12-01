package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const testToken = "tok-0123456789abcdef"

var (
	testZone = time.FixedZone("CET", 3600)
	// testNow is 2026-09-15 10:00 in testZone.
	testNow = time.Date(2026, 9, 15, 10, 0, 0, 0, testZone)
)

// call is one request the fake API received.
type call struct {
	Method string
	Path   string // without query
	Query  map[string]string
	Body   map[string]any
	Auth   string
}

// fakeAPI emulates TasksSphere with an httptest server. Responses are plain
// Go values (marshaled), or a raw body in raw.
type fakeAPI struct {
	t   *testing.T
	srv *httptest.Server

	mu     sync.Mutex
	calls  []call
	status map[string]int    // "METHOD path" -> forced status
	raw    map[string]string // "METHOD path" -> raw body (200)
	data   map[string]any    // "METHOD path" -> JSON answer
	block  chan struct{}     // if set, api/task-lists waits for it (or the request ends)
	token  string
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{t: t, status: map[string]int{}, raw: map[string]string{}, data: map[string]any{}, token: testToken}
	f.data["GET api/profile"] = map[string]any{"id": 1, "name": "Zuhause"}
	f.data["GET api/task-lists"] = []any{}
	f.data["GET api/tasks"] = []any{}
	f.data["GET api/tasks/completed"] = []any{}
	f.data["GET api/tasks/occurrences"] = []any{}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	c := call{Method: r.Method, Path: strings.TrimPrefix(r.URL.Path, "/"), Auth: r.Header.Get("Authorization"), Query: map[string]string{}}
	for k := range r.URL.Query() {
		c.Query[k] = r.URL.Query().Get(k)
	}
	if b, _ := io.ReadAll(r.Body); len(b) > 0 {
		_ = json.Unmarshal(b, &c.Body)
	}
	key := c.Method + " " + c.Path
	f.mu.Lock()
	f.calls = append(f.calls, c)
	block, st, raw, data := f.block, f.status[key], f.raw[key], f.data[key]
	token := f.token
	f.mu.Unlock()
	if c.Auth != "Bearer "+token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if block != nil && c.Path == "api/task-lists" {
		select {
		case <-block:
		case <-r.Context().Done():
			return
		}
	}
	if st != 0 {
		w.WriteHeader(st)
		_, _ = io.WriteString(w, "SECRET-BODY")
		return
	}
	if raw != "" {
		_, _ = io.WriteString(w, raw)
		return
	}
	if data == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	_ = json.NewEncoder(w).Encode(data)
}

func (f *fakeAPI) set(key string, v any) {
	f.mu.Lock()
	f.data[key] = v
	delete(f.raw, key)
	delete(f.status, key)
	f.mu.Unlock()
}

func (f *fakeAPI) setRaw(key, body string) {
	f.mu.Lock()
	f.raw[key] = body
	f.mu.Unlock()
}

func (f *fakeAPI) setStatus(key string, code int) {
	f.mu.Lock()
	f.status[key] = code
	f.mu.Unlock()
}

// callsTo returns the received calls of "METHOD path".
func (f *fakeAPI) callsTo(method, path string) []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []call
	for _, c := range f.calls {
		if c.Method == method && c.Path == path {
			out = append(out, c)
		}
	}
	return out
}

// lastCall is the only (or last) call to "METHOD path"; the test fails if
// there is none.
func (f *fakeAPI) lastCall(method, path string) call {
	f.t.Helper()
	cs := f.callsTo(method, path)
	if len(cs) == 0 {
		f.t.Fatalf("no %s %s received", method, path)
	}
	return cs[len(cs)-1]
}

// stdData fills the fake with a household: one checklist, one list of tasks
// type (ignored), three open tasks and one completion.
func (f *fakeAPI) stdData() {
	f.set("GET api/task-lists", []any{
		map[string]any{"id": 8, "title": "Projekte", "type": "tasks"},
		map[string]any{"id": 7, "title": "Einkauf", "type": "checklist"},
	})
	f.set("GET api/task-lists/7", map[string]any{"id": 7, "title": "Einkauf", "type": "checklist", "items": []any{
		map[string]any{"id": 71, "title": "Milch", "note": "fettarm", "is_completed": false},
		map[string]any{"id": 72, "title": "Brot", "note": nil, "is_completed": true},
	}})
	f.set("GET api/tasks", []any{
		taskJSON(1, "Reifen wechseln", "2026-09-14 09:00:00", nil),
		taskJSON(2, "Müll rausbringen", "2026-09-15 18:00:00", "FREQ=WEEKLY"),
		taskJSON(3, "Versicherung kündigen", "2026-09-22 00:00:00", nil),
	})
	f.set("GET api/tasks/completed", []any{
		map[string]any{"id": 90, "planned_at": "2026-09-14 09:00:00", "completed_at": "2026-09-15 09:30:00",
			"task": taskJSON(4, "Paket abholen", "2026-09-14 09:00:00", nil)},
		map[string]any{"id": 91, "planned_at": "2026-09-08 18:00:00", "completed_at": "2026-09-08 19:00:00",
			"task": taskJSON(2, "Müll rausbringen", "2026-09-15 18:00:00", "FREQ=WEEKLY")},
	})
}

func taskJSON(id int, title, due string, rule any) map[string]any {
	t := map[string]any{"id": id, "title": title, "description": nil, "due_at": nil, "recurrence_rule": rule}
	if due != "" {
		t["due_at"] = due
	}
	return t
}

// fakeSink records what the handler reports to the core.
type fakeSink struct {
	mu       sync.Mutex
	devices  []pluginsdk.Device
	states   []stateCall
	changes  []changeCall
	logs     []string
	failSend bool
}

type stateCall struct {
	ExtID    string
	Avail    pluginsdk.Availability
	Reason   string
	Reported any
}

type changeCall struct {
	Kind string
	IDs  []string
}

func (s *fakeSink) UpsertDevice(d pluginsdk.Device) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.devices = append(s.devices, d)
	return nil
}

func (s *fakeSink) StateWithReason(id string, a pluginsdk.Availability, reason string, rep any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.states = append(s.states, stateCall{id, a, reason, rep})
	return nil
}

func (s *fakeSink) ProviderChanged(kind string, ids ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.changes = append(s.changes, changeCall{kind, ids})
	return nil
}

func (s *fakeSink) Logf(level, format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs = append(s.logs, level+" "+format+" "+strings.Join(argStrings(args), " "))
}

func argStrings(args []any) []string {
	var out []string
	for _, a := range args {
		if e, ok := a.(error); ok {
			out = append(out, e.Error())
		} else if s, ok := a.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// take returns and clears the recorded state and change calls.
func (s *fakeSink) take() ([]stateCall, []changeCall) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ch := s.states, s.changes
	s.states, s.changes = nil, nil
	return st, ch
}

// lastState returns the last reported state of a capability.
func (s *fakeSink) lastState(id string) (stateCall, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.states) - 1; i >= 0; i-- {
		if s.states[i].ExtID == id {
			return s.states[i], true
		}
	}
	return stateCall{}, false
}

// newTestHandler starts a handler against the fake in manual mode (no
// polling loop): the tests call h.round themselves.
func newTestHandler(t *testing.T, f *fakeAPI, locale string) (*handler, *fakeSink) {
	t.Helper()
	sink := &fakeSink{}
	h := &handler{locale: locale, loc: testZone, manual: true, now: func() time.Time { return testNow }}
	raw, _ := json.Marshal(map[string]any{"base_url": f.srv.URL, "token": f.token})
	if err := h.start(context.Background(), sink, raw); err != nil {
		t.Fatal(err)
	}
	return h, sink
}

// codeOf returns the SDK error code of err ("" for nil, "?" for another error).
func codeOf(err error) string {
	if err == nil {
		return ""
	}
	var pe *pluginsdk.Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	return "?"
}

func ptr[T any](v T) *T { return &v }
