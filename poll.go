package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	deviceID = "taskssphere"
	// failuresBeforeUnavailable: a failed poll keeps the last counters until
	// this many in a row have failed (an auth error counts at once).
	failuresBeforeUnavailable = 3
	// roundTimeout bounds one poll (several requests).
	roundTimeout = 2 * time.Minute
)

// The counters: key and the value of a poll's counts.
var sensors = []struct {
	key   string
	value func(counts) int
}{
	{"overdue", func(c counts) int { return c.Overdue }},
	{"due_today", func(c counts) int { return c.DueToday }},
	{"completed_today", func(c counts) int { return c.CompletedToday }},
}

func sensorID(key string) string { return deviceID + "-" + key }

// health is what the status action tells.
type health struct {
	mu       sync.Mutex
	lastErr  string
	lastOK   time.Time
	connects bool
}

func (h *health) reset() {
	h.mu.Lock()
	h.lastErr, h.lastOK, h.connects = "", time.Time{}, false
	h.mu.Unlock()
}

func (h *health) ok(now time.Time) {
	h.mu.Lock()
	h.lastErr, h.lastOK, h.connects = "", now, true
	h.mu.Unlock()
}

func (h *health) fail(err error) {
	h.mu.Lock()
	h.lastErr, h.connects = err.Error(), false
	h.mu.Unlock()
}

func (h *health) get() (lastErr string, lastOK time.Time, connected bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lastErr, h.lastOK, h.connects
}

// session is the state of one polling loop (one client). Only the loop (or a
// test) calls round; the mutex covers the rest.
type session struct {
	cl     *client
	out    sink
	locale string
	report func(err error, now time.Time) // tells the status of a round

	validated bool              // the token passed GET api/profile
	prev      map[string]string // hashes of the last poll by list ("" = the set of lists); nil before the first
	prevCal   string
	fails     int
	sent      map[string]int // last reported counter by key
	down      bool           // counters reported unavailable
	mu        sync.Mutex     // sent and down: markUnavailable runs on other goroutines
}

func newSession(cl *client, out sink, locale string) *session {
	return &session{cl: cl, out: out, locale: locale, sent: map[string]int{}}
}

// device is the device "TasksSphere" with its three counters.
func (s *session) device() pluginsdk.Device {
	d := pluginsdk.Device{ExternalID: deviceID, Name: "TasksSphere", Manufacturer: "TasksSphere",
		Identifiers: []pluginsdk.Identifier{{Kind: "name", Value: deviceID}}}
	for _, k := range sensors {
		d.Capabilities = append(d.Capabilities, pluginsdk.Capability{ExternalID: sensorID(k.key), Key: k.key,
			Name: text(s.locale, k.key), Type: pluginsdk.TypeSensor})
	}
	return d
}

func hash(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return string(sum[:])
}

// round validates the token (until it passed) and polls everything once:
// the lists and items as the core will ask for them, and the counters. It
// tells the core about changes since the last successful poll.
func (h *handler) round(ctx context.Context, s *session) {
	ctx, cancel := context.WithTimeout(ctx, roundTimeout)
	defer cancel()
	err := h.poll(ctx, s)
	now := h.clock()
	if err != nil {
		if ctx.Err() == nil || errors.Is(err, errAuth) {
			s.out.Logf("warn", "polling TasksSphere failed: %v", err)
		}
		s.fails++
		if errors.Is(err, errAuth) {
			s.validated = false
		}
		if errors.Is(err, errAuth) || s.fails >= failuresBeforeUnavailable {
			reason := pluginsdk.ReasonNoResponse
			if errors.Is(err, errAuth) {
				reason = "auth_failed"
			}
			s.markUnavailable(reason)
		}
	} else {
		s.fails = 0
	}
	s.report(err, now)
}

// report records the outcome of a round in the status.
func (h *handler) report(err error, now time.Time) {
	if err != nil {
		h.health.fail(err)
		return
	}
	h.health.ok(now)
}

func (h *handler) poll(ctx context.Context, s *session) error {
	if !s.validated {
		if err := s.cl.profile(ctx); err != nil {
			return err
		}
		s.validated = true
	}
	loc := h.zone()
	apiLists, err := s.cl.taskLists(ctx)
	if err != nil {
		return err
	}
	lists := taskLists(apiLists, s.locale)
	hashes := map[string]string{"": hash(lists)}
	for _, l := range lists {
		check, n, _ := parseListID(l.ID)
		if !check {
			continue
		}
		c, err := s.cl.checklist(ctx, n)
		if err != nil {
			return err
		}
		hashes[l.ID] = hash(checklistItems(c))
	}
	items, open, done, err := h.taskData(ctx, s.cl, loc)
	if err != nil {
		return err
	}
	hashes[tasksListID] = hash(items)

	h.notifyChanges(s, hashes)
	s.reportCounts(countTasks(open, done, h.clock(), loc))
	return nil
}

// notifyChanges calls ProviderChanged for what differs from the previous poll.
// The first successful poll only sets the baseline (the core reads everything
// at start). A change of the set of lists asks for all lists. The calendar
// follows the tasks: its events are the due dates of the open tasks.
func (h *handler) notifyChanges(s *session, hashes map[string]string) {
	prev := s.prev
	s.prev = hashes
	if prev == nil {
		return
	}
	if prev[""] != hashes[""] {
		h.changed(s, pluginsdk.ProvideTasks)
	} else {
		var ids []string
		for id, hsh := range hashes {
			if p, ok := prev[id]; !ok || p != hsh {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		if len(ids) > 0 {
			h.changed(s, pluginsdk.ProvideTasks, ids...)
		}
	}
	if prev[tasksListID] != hashes[tasksListID] {
		h.changed(s, pluginsdk.ProvideCalendar)
	}
}

func (h *handler) changed(s *session, kind string, ids ...string) {
	if err := s.out.ProviderChanged(kind, ids...); err != nil {
		s.out.Logf("warn", "ProviderChanged(%s) failed: %v", kind, err)
	}
}

// reportCounts sends the counters that changed (or are reported again after
// they were unavailable).
func (s *session) reportCounts(c counts) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range sensors {
		v := k.value(c)
		if old, ok := s.sent[k.key]; ok && old == v && !s.down {
			continue
		}
		if err := s.out.StateWithReason(sensorID(k.key), pluginsdk.Available, "", map[string]any{"value": v}); err != nil {
			s.out.Logf("warn", "reporting %s failed: %v", k.key, err)
			continue
		}
		s.sent[k.key] = v
	}
	s.down = false
}

func (s *session) markUnavailable(reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		return
	}
	for _, k := range sensors {
		_ = s.out.StateWithReason(sensorID(k.key), pluginsdk.Unavailable, reason, nil)
	}
	s.down = true
}

// run polls until ctx ends, every `every` or when asked.
func (h *handler) run(ctx context.Context, s *session, refresh <-chan struct{}, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		h.round(ctx, s)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-refresh:
		}
	}
}

// requestRefresh asks the polling loop to poll now; false if not configured.
func (h *handler) requestRefresh() bool {
	h.mu.Lock()
	ch, configured := h.refresh, h.configured
	h.mu.Unlock()
	if !configured {
		return false
	}
	select {
	case ch <- struct{}{}:
	default: // a poll is already requested
	}
	return true
}

func (h *handler) Action(_ context.Context, action string, _ json.RawMessage) (json.RawMessage, error) {
	switch action {
	case "status":
		return json.Marshal(h.status())
	case "refresh":
		return json.Marshal(map[string]any{"requested": h.requestRefresh()})
	}
	return nil, pluginsdk.Errorf("unknown_action", "unknown action %q", action)
}

// status is {configured, connected, last_error, last_success}. last_error is
// the plain-text message of the last failure (an authentication failure says
// so), never a response body.
func (h *handler) status() map[string]any {
	h.mu.Lock()
	configured := h.configured
	h.mu.Unlock()
	lastErr, lastOK, connected := h.health.get()
	st := map[string]any{"configured": configured, "connected": connected, "last_error": lastErr, "last_success": ""}
	if !lastOK.IsZero() {
		st["last_success"] = lastOK.UTC().Format(time.RFC3339)
	}
	return st
}
