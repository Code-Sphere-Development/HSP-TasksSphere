package main

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

func sensorValues(t *testing.T, s *fakeSink) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, k := range sensors {
		st, ok := s.lastState(sensorID(k.key))
		if !ok || st.Avail != pluginsdk.Available {
			t.Fatalf("%s: %+v %v", k.key, st, ok)
		}
		out[k.key] = st.Reported.(map[string]any)["value"].(int)
	}
	return out
}

func TestSensorsAndDevice(t *testing.T) {
	f := newFakeAPI(t)
	f.stdData()
	h, sink := newTestHandler(t, f, "de")
	h.round(context.Background(), h.sess)

	// overdue: task 1 (yesterday); due today: task 2 (18:00); done today: task 4.
	want := map[string]int{"overdue": 1, "due_today": 1, "completed_today": 1}
	if got := sensorValues(t, sink); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if len(sink.devices) != 1 || sink.devices[0].Name != "TasksSphere" || len(sink.devices[0].Capabilities) != 3 {
		t.Fatalf("device: %+v", sink.devices)
	}
	var de, en []string
	for _, c := range sink.devices[0].Capabilities {
		de = append(de, c.Name)
		if c.Type != pluginsdk.TypeSensor {
			t.Fatalf("type %s", c.Type)
		}
	}
	h2, sink2 := newTestHandler(t, f, "en-GB")
	_ = h2
	for _, c := range sink2.devices[0].Capabilities {
		en = append(en, c.Name)
	}
	if !reflect.DeepEqual(de, []string{"Überfällig", "Heute fällig", "Heute erledigt"}) ||
		!reflect.DeepEqual(en, []string{"Overdue", "Due today", "Completed today"}) {
		t.Fatalf("names: %v %v", de, en)
	}

	// Unchanged counters are not reported again.
	sink.take()
	h.round(context.Background(), h.sess)
	if st, _ := sink.take(); len(st) != 0 {
		t.Fatalf("re-reported: %+v", st)
	}
	// Time moves on: tomorrow the task of today is overdue.
	h.now = func() time.Time { return testNow.Add(24 * time.Hour) }
	h.round(context.Background(), h.sess)
	if got := sensorValues(t, sink); got["overdue"] != 2 || got["due_today"] != 0 || got["completed_today"] != 0 {
		t.Fatalf("next day: %v", got)
	}
}

func TestChangesAreAnnouncedOnlyWhenReal(t *testing.T) {
	f := newFakeAPI(t)
	f.stdData()
	h, sink := newTestHandler(t, f, "de")
	ctx := context.Background()
	changes := func() []changeCall { _, ch := sink.take(); return ch }

	h.round(ctx, h.sess)
	if ch := changes(); len(ch) != 0 {
		t.Fatalf("first poll is the baseline: %+v", ch)
	}
	h.round(ctx, h.sess)
	if ch := changes(); len(ch) != 0 {
		t.Fatalf("nothing changed: %+v", ch)
	}

	// A checklist item changes: only that list.
	f.set("GET api/task-lists/7", map[string]any{"id": 7, "type": "checklist", "items": []any{
		map[string]any{"id": 71, "title": "Milch", "note": "fettarm", "is_completed": true},
		map[string]any{"id": 72, "title": "Brot", "note": nil, "is_completed": true},
	}})
	h.round(ctx, h.sess)
	if ch := changes(); !reflect.DeepEqual(ch, []changeCall{{pluginsdk.ProvideTasks, []string{"checklist-7"}}}) {
		t.Fatalf("checklist: %+v", ch)
	}

	// A task changes: the task list and the calendar.
	f.set("GET api/tasks", []any{taskJSON(1, "Reifen wechseln", "2026-09-30 09:00:00", nil)})
	h.round(ctx, h.sess)
	want := []changeCall{{pluginsdk.ProvideTasks, []string{"tasks"}}, {pluginsdk.ProvideCalendar, nil}}
	if ch := changes(); !reflect.DeepEqual(ch, want) {
		t.Fatalf("tasks: %+v", ch)
	}

	// A new completion changes the task list too.
	f.set("GET api/tasks/completed", []any{})
	h.round(ctx, h.sess)
	if ch := changes(); len(ch) != 2 {
		t.Fatalf("completion: %+v", ch)
	}

	// A new checklist: the set of lists changed, all lists are meant.
	f.set("GET api/task-lists", []any{map[string]any{"id": 7, "title": "Einkauf", "type": "checklist"},
		map[string]any{"id": 9, "title": "Reise", "type": "checklist"}})
	f.set("GET api/task-lists/9", map[string]any{"id": 9, "type": "checklist", "items": []any{}})
	h.round(ctx, h.sess)
	if ch := changes(); !reflect.DeepEqual(ch, []changeCall{{pluginsdk.ProvideTasks, nil}}) {
		t.Fatalf("new list: %+v", ch)
	}

	// A failed poll announces nothing and keeps the baseline.
	f.setStatus("GET api/tasks", 500)
	h.round(ctx, h.sess)
	if ch := changes(); len(ch) != 0 {
		t.Fatalf("failed poll: %+v", ch)
	}
}

func TestAuthFailureShowsInStatus(t *testing.T) {
	for _, code := range []int{401, 403} {
		f := newFakeAPI(t)
		f.stdData()
		f.setStatus("GET api/profile", code)
		h, sink := newTestHandler(t, f, "de")
		h.round(context.Background(), h.sess)

		var st struct {
			Configured, Connected  bool
			LastError, LastSuccess string
		}
		raw, err := h.Action(context.Background(), "status", nil)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]any{}
		_ = json.Unmarshal(raw, &m)
		st.Configured, st.Connected, st.LastError = m["configured"].(bool), m["connected"].(bool), m["last_error"].(string)
		if !st.Configured || st.Connected || !strings.Contains(st.LastError, "authentication failed") {
			t.Fatalf("HTTP %d status: %v", code, m)
		}
		// No data was fetched with a rejected token, and the counters say why.
		if n := len(f.callsTo("GET", "api/tasks")); n != 0 {
			t.Fatalf("polled %d times after a failed check", n)
		}
		for _, k := range sensors {
			s, _ := sink.lastState(sensorID(k.key))
			if s.Avail != pluginsdk.Unavailable || s.Reason != "auth_failed" {
				t.Fatalf("%s: %+v", k.key, s)
			}
		}
	}
}

func TestProfileValidatedOnStartAndRecovers(t *testing.T) {
	f := newFakeAPI(t)
	f.stdData()
	f.setStatus("GET api/profile", 401)
	h, sink := newTestHandler(t, f, "de")
	h.round(context.Background(), h.sess)
	f.set("GET api/profile", map[string]any{"id": 1})
	h.round(context.Background(), h.sess)
	raw, _ := h.Action(context.Background(), "status", nil)
	m := map[string]any{}
	_ = json.Unmarshal(raw, &m)
	if m["connected"] != true || m["last_error"] != "" || m["last_success"] == "" {
		t.Fatalf("status: %v", m)
	}
	if got := sensorValues(t, sink); got["overdue"] != 1 {
		t.Fatalf("counters after recovery: %v", got)
	}
	// The token is checked once, not on every poll.
	h.round(context.Background(), h.sess)
	if n := len(f.callsTo("GET", "api/profile")); n != 2 {
		t.Fatalf("profile calls: %d", n)
	}
}

func TestTransientFailuresKeepCounters(t *testing.T) {
	f := newFakeAPI(t)
	f.stdData()
	h, sink := newTestHandler(t, f, "de")
	ctx := context.Background()
	h.round(ctx, h.sess)
	f.setStatus("GET api/tasks", 502)
	for i := 1; i < failuresBeforeUnavailable; i++ {
		h.round(ctx, h.sess)
		if s, _ := sink.lastState(sensorID("overdue")); s.Avail != pluginsdk.Available {
			t.Fatalf("unavailable after %d failures", i)
		}
	}
	h.round(ctx, h.sess)
	if s, _ := sink.lastState(sensorID("overdue")); s.Avail != pluginsdk.Unavailable || s.Reason != pluginsdk.ReasonNoResponse {
		t.Fatalf("after %d failures: %+v", failuresBeforeUnavailable, s)
	}
}

func TestStatusActionAndRefresh(t *testing.T) {
	f := newFakeAPI(t)
	f.stdData()
	h, _ := newTestHandler(t, f, "de")
	raw, err := h.Action(context.Background(), "refresh", nil)
	if err != nil || string(raw) != `{"requested":true}` {
		t.Fatalf("refresh: %s %v", raw, err)
	}
	if _, err := h.Action(context.Background(), "nope", nil); codeOf(err) != "unknown_action" {
		t.Fatalf("unknown action: %v", err)
	}
	h.unconfigure()
	raw, _ = h.Action(context.Background(), "refresh", nil)
	if string(raw) != `{"requested":false}` {
		t.Fatalf("refresh unconfigured: %s", raw)
	}
}

// The polling loop itself: it polls at start and again when asked.
func TestRunLoop(t *testing.T) {
	f := newFakeAPI(t)
	f.stdData()
	sink := &fakeSink{}
	h := &handler{loc: testZone, pollEvery: time.Hour}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	raw, _ := json.Marshal(map[string]any{"base_url": f.srv.URL, "token": testToken})
	if err := h.start(ctx, sink, raw); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(f.callsTo("GET", "api/tasks")) == 1 })
	h.requestRefresh()
	waitFor(t, func() bool { return len(f.callsTo("GET", "api/tasks")) == 2 })
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met")
}

func TestConfigChangedRestartsWithNewToken(t *testing.T) {
	f := newFakeAPI(t)
	f.stdData()
	h, _ := newTestHandler(t, f, "de")
	f.mu.Lock()
	f.token = "other-token-1234567890"
	f.mu.Unlock()
	raw, _ := json.Marshal(map[string]any{"base_url": f.srv.URL, "token": "other-token-1234567890"})
	if err := h.ConfigChanged(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
	h.round(context.Background(), h.sess)
	if c := f.lastCall("GET", "api/profile"); c.Auth != "Bearer other-token-1234567890" {
		t.Fatalf("auth header: %q", c.Auth)
	}
	if err := h.ConfigChanged(context.Background(), []byte(`{"base_url":"ftp://x","token":"t"}`)); err == nil {
		t.Fatal("invalid configuration accepted")
	}
	if _, err := h.TaskLists(context.Background()); codeOf(err) != "unavailable" {
		t.Fatalf("after invalid config: %v", err)
	}
}
