package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
	"reflect"
)

func TestTaskListsMapping(t *testing.T) {
	f := newFakeAPI(t)
	f.stdData()
	h, _ := newTestHandler(t, f, "de")
	got, err := h.TaskLists(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []pluginsdk.TaskList{{ID: "tasks", Name: "Aufgaben", HasDueDates: true}, {ID: "checklist-7", Name: "Einkauf"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	h2, _ := newTestHandler(t, f, "en")
	got, _ = h2.TaskLists(context.Background())
	if got[0].Name != "Tasks" {
		t.Fatalf("english name: %q", got[0].Name)
	}
}

func TestChecklistItems(t *testing.T) {
	f := newFakeAPI(t)
	f.stdData()
	h, _ := newTestHandler(t, f, "de")
	got, err := h.TaskItems(context.Background(), "checklist-7")
	if err != nil {
		t.Fatal(err)
	}
	want := []pluginsdk.TaskItem{
		{ID: "71", Title: "Milch", Notes: "fettarm"},
		{ID: "72", Title: "Brot", Done: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if _, err := h.TaskItems(context.Background(), "checklist-x"); codeOf(err) != "not_found" {
		t.Fatalf("unknown list: %v", err)
	}
}

func TestTaskItemsAndCompletions(t *testing.T) {
	f := newFakeAPI(t)
	f.stdData()
	h, _ := newTestHandler(t, f, "de")
	items, err := h.TaskItems(context.Background(), "tasks")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 {
		t.Fatalf("want 3 open + 1 done item, got %+v", items)
	}
	byID := map[string]pluginsdk.TaskItem{}
	for _, it := range items {
		byID[it.ID] = it
	}
	one := byID["1"]
	if one.DueDate != "2026-09-14" || one.DueTime != "09:00" || one.Recurring || one.Done || one.Completions == nil || len(one.Completions) != 0 {
		t.Fatalf("task 1: %+v", one)
	}
	rec := byID["2"]
	if !rec.Recurring || rec.DueTime != "18:00" || len(rec.Completions) != 1 ||
		rec.Completions[0].Planned != "2026-09-08T18:00" || !rec.Completions[0].DoneAt.Equal(time.Date(2026, 9, 8, 19, 0, 0, 0, testZone)) {
		t.Fatalf("recurring task: %+v", rec)
	}
	if d := byID["3"]; d.DueDate != "2026-09-22" || d.DueTime != "" {
		t.Fatalf("date-only task: %+v", d)
	}
	done := byID["4"]
	if !done.Done || done.DoneAt == nil || !done.DoneAt.Equal(time.Date(2026, 9, 15, 9, 30, 0, 0, testZone)) ||
		done.DueDate != "2026-09-14" || len(done.Completions) != 1 || done.Completions[0].Planned != "2026-09-14T09:00" {
		t.Fatalf("done task: %+v", done)
	}
}

// With an empty completed list every item still reports "completions": [].
func TestCompletionsNeverNil(t *testing.T) {
	f := newFakeAPI(t)
	f.stdData()
	f.set("GET api/tasks/completed", []any{})
	h, _ := newTestHandler(t, f, "de")
	items, err := h.TaskItems(context.Background(), "tasks")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(items)
	if strings.Contains(string(b), `"completions":null`) || strings.Count(string(b), `"completions":[]`) != 3 {
		t.Fatalf("completions: %s", b)
	}
}

// The empty/null rule: [] is a valid answer, null or nothing is not (the
// mirror of the core must stay unchanged).
func TestEmptyAndNullReplies(t *testing.T) {
	f := newFakeAPI(t)
	f.stdData()
	h, _ := newTestHandler(t, f, "de")
	ctx := context.Background()

	f.set("GET api/tasks", []any{})
	f.set("GET api/tasks/completed", []any{})
	items, err := h.TaskItems(ctx, "tasks")
	if err != nil || items == nil || len(items) != 0 {
		t.Fatalf("empty answer: %v %v", items, err)
	}
	f.set("GET api/tasks", nil) // 204 without a body
	if _, err := h.TaskItems(ctx, "tasks"); codeOf(err) != "invalid_reply" {
		t.Fatalf("tasks 204: %v", err)
	}
	for _, body := range []string{"null", "  "} {
		f.setRaw("GET api/tasks", body)
		if _, err := h.TaskItems(ctx, "tasks"); codeOf(err) != "invalid_reply" {
			t.Fatalf("tasks body %q: %v", body, err)
		}
	}
	f.set("GET api/tasks", []any{})
	f.setRaw("GET api/tasks/completed", "null")
	if _, err := h.TaskItems(ctx, "tasks"); codeOf(err) != "invalid_reply" {
		t.Fatalf("completed null: %v", err)
	}
	f.setRaw("GET api/task-lists/7", "null")
	if _, err := h.TaskItems(ctx, "checklist-7"); codeOf(err) != "invalid_reply" {
		t.Fatalf("checklist null: %v", err)
	}
	f.setRaw("GET api/task-lists", "null")
	if _, err := h.TaskLists(ctx); codeOf(err) != "invalid_reply" {
		t.Fatalf("lists null: %v", err)
	}
	f.setRaw("GET api/tasks/occurrences", "null")
	if _, err := h.Occurrences(ctx, "occurrences", testNow, testNow.Add(time.Hour)); codeOf(err) != "invalid_reply" {
		t.Fatalf("occurrences null: %v", err)
	}
	f.set("GET api/tasks/occurrences", []any{})
	if occ, err := h.Occurrences(ctx, "occurrences", testNow, testNow.Add(time.Hour)); err != nil || occ == nil || len(occ) != 0 {
		t.Fatalf("occurrences []: %v %v", occ, err)
	}
}

func TestCreate(t *testing.T) {
	f := newFakeAPI(t)
	f.stdData()
	h, _ := newTestHandler(t, f, "de")
	ctx := context.Background()

	f.set("POST api/tasks", taskJSON(5, "Neu", "2026-12-05 08:30:00", nil))
	f.set("GET api/tasks", []any{taskJSON(5, "Neu", "2026-12-05 08:30:00", nil)})
	it, err := h.CreateTask(ctx, pluginsdk.CreateTaskRequest{ListID: "tasks", Title: "Neu", Notes: "n", DueDate: "2026-12-05", DueTime: "08:30"})
	if err != nil || it.ID != "5" || it.DueTime != "08:30" {
		t.Fatalf("create task: %+v %v", it, err)
	}
	b := f.lastCall("POST", "api/tasks").Body
	if b["title"] != "Neu" || b["description"] != "n" || b["due_at"] != "2026-12-05 08:30:00" {
		t.Fatalf("body: %v", b)
	}
	// Date only: midnight; no due date: null.
	_, _ = h.CreateTask(ctx, pluginsdk.CreateTaskRequest{ListID: "tasks", Title: "A", DueDate: "2026-12-06"})
	if b := f.lastCall("POST", "api/tasks").Body; b["due_at"] != "2026-12-06 00:00:00" || b["description"] != nil {
		t.Fatalf("date only: %v", b)
	}
	_, _ = h.CreateTask(ctx, pluginsdk.CreateTaskRequest{ListID: "tasks", Title: "B"})
	if b := f.lastCall("POST", "api/tasks").Body; b["due_at"] != nil {
		t.Fatalf("no due: %v", b)
	}
	if _, err := h.CreateTask(ctx, pluginsdk.CreateTaskRequest{ListID: "tasks", Title: "C", DueTime: "08:00"}); codeOf(err) != "invalid_args" {
		t.Fatalf("time without date: %v", err)
	}

	f.set("POST api/task-lists/7/items", map[string]any{"id": 73, "title": "Eier", "note": "6", "is_completed": false})
	it, err = h.CreateTask(ctx, pluginsdk.CreateTaskRequest{ListID: "checklist-7", Title: "Eier", Notes: "6"})
	if err != nil || it.ID != "73" || it.Notes != "6" {
		t.Fatalf("create item: %+v %v", it, err)
	}
	if b := f.lastCall("POST", "api/task-lists/7/items").Body; b["title"] != "Eier" || b["note"] != "6" {
		t.Fatalf("item body: %v", b)
	}
	if _, err := h.CreateTask(ctx, pluginsdk.CreateTaskRequest{ListID: "checklist-7", Title: "x", DueDate: "2026-12-05"}); codeOf(err) != "invalid_args" {
		t.Fatalf("due date on checklist: %v", err)
	}
	// No item in the answer: the newest item with the title is found in the list.
	f.set("POST api/task-lists/7/items", nil)
	f.set("GET api/task-lists/7", map[string]any{"id": 7, "type": "checklist", "items": []any{
		map[string]any{"id": 74, "title": "Eier", "is_completed": false}, map[string]any{"id": 75, "title": "Eier", "is_completed": false}}})
	if it, err = h.CreateTask(ctx, pluginsdk.CreateTaskRequest{ListID: "checklist-7", Title: "Eier"}); err != nil || it.ID != "75" {
		t.Fatalf("fallback: %+v %v", it, err)
	}
}

func TestUpdate(t *testing.T) {
	f := newFakeAPI(t)
	f.stdData()
	h, _ := newTestHandler(t, f, "de")
	ctx := context.Background()

	// Only the title: nothing else is sent.
	if _, err := h.UpdateTask(ctx, pluginsdk.UpdateTaskRequest{ListID: "tasks", ID: "1", Title: ptr("Reifen")}); err != nil {
		t.Fatal(err)
	}
	if b := f.lastCall("PUT", "api/tasks/1").Body; len(b) != 1 || b["title"] != "Reifen" {
		t.Fatalf("title only: %v", b)
	}
	// Only the time: the current date stays.
	if _, err := h.UpdateTask(ctx, pluginsdk.UpdateTaskRequest{ListID: "tasks", ID: "1", DueTime: ptr("10:15")}); err != nil {
		t.Fatal(err)
	}
	if b := f.lastCall("PUT", "api/tasks/1").Body; b["due_at"] != "2026-09-14 10:15:00" {
		t.Fatalf("time only: %v", b)
	}
	// Only the date: the time stays.
	_, _ = h.UpdateTask(ctx, pluginsdk.UpdateTaskRequest{ListID: "tasks", ID: "1", DueDate: ptr("2026-10-01")})
	if b := f.lastCall("PUT", "api/tasks/1").Body; b["due_at"] != "2026-10-01 09:00:00" {
		t.Fatalf("date only: %v", b)
	}
	// An empty date clears the due date; notes "" clear the description.
	_, _ = h.UpdateTask(ctx, pluginsdk.UpdateTaskRequest{ListID: "tasks", ID: "1", DueDate: ptr(""), Notes: ptr("")})
	if b := f.lastCall("PUT", "api/tasks/1").Body; b["due_at"] != nil || b["description"] != nil || len(b) != 2 {
		t.Fatalf("clear: %v", b)
	}
	if _, err := h.UpdateTask(ctx, pluginsdk.UpdateTaskRequest{ListID: "tasks", ID: "999", DueDate: ptr("2026-10-01")}); codeOf(err) != "not_found" {
		t.Fatalf("unknown task: %v", err)
	}

	// A checklist item: merged with the current one, all fields written.
	it, err := h.UpdateTask(ctx, pluginsdk.UpdateTaskRequest{ListID: "checklist-7", ID: "71", Title: ptr("Hafermilch")})
	if err != nil || it.Title != "Hafermilch" || it.Notes != "fettarm" {
		t.Fatalf("item: %+v %v", it, err)
	}
	if b := f.lastCall("PUT", "api/task-lists/7/items/71").Body; b["title"] != "Hafermilch" || b["note"] != "fettarm" || b["is_completed"] != false {
		t.Fatalf("item body: %v", b)
	}
	if _, err := h.UpdateTask(ctx, pluginsdk.UpdateTaskRequest{ListID: "checklist-7", ID: "99", Title: ptr("x")}); codeOf(err) != "not_found" {
		t.Fatalf("unknown item: %v", err)
	}
}

func TestDelete(t *testing.T) {
	f := newFakeAPI(t)
	f.stdData()
	h, _ := newTestHandler(t, f, "de")
	if err := h.DeleteTask(context.Background(), "tasks", "2"); err != nil {
		t.Fatal(err)
	}
	f.lastCall("DELETE", "api/tasks/2")
	if err := h.DeleteTask(context.Background(), "checklist-7", "71"); err != nil {
		t.Fatal(err)
	}
	f.lastCall("DELETE", "api/task-lists/7/items/71")
	f.setStatus("DELETE api/tasks/3", 404)
	if err := h.DeleteTask(context.Background(), "tasks", "3"); codeOf(err) != "not_found" {
		t.Fatalf("404: %v", err)
	}
}

func TestCompleteAndUncomplete(t *testing.T) {
	f := newFakeAPI(t)
	f.stdData()
	h, _ := newTestHandler(t, f, "de")
	ctx := context.Background()

	// A recurring task: planned_at names the occurrence, in the API's format.
	it, err := h.CompleteTask(ctx, pluginsdk.CompleteTaskRequest{ListID: "tasks", ID: "2", Planned: "2026-09-15T18:00"})
	if err != nil || it.ID != "2" {
		t.Fatalf("complete: %+v %v", it, err)
	}
	if b := f.lastCall("POST", "api/tasks/2/complete").Body; b["planned_at"] != "2026-09-15 18:00:00" {
		t.Fatalf("complete body: %v", b)
	}
	if _, err := h.UncompleteTask(ctx, pluginsdk.CompleteTaskRequest{ListID: "tasks", ID: "4", Planned: "2026-09-14T09:00"}); err != nil {
		t.Fatal(err)
	}
	if b := f.lastCall("POST", "api/tasks/4/uncomplete").Body; b["planned_at"] != "2026-09-14 09:00:00" {
		t.Fatalf("uncomplete body: %v", b)
	}
	// Date only: midnight. Without due date: null.
	_, _ = h.CompleteTask(ctx, pluginsdk.CompleteTaskRequest{ListID: "tasks", ID: "3", Planned: "2026-09-22"})
	if b := f.lastCall("POST", "api/tasks/3/complete").Body; b["planned_at"] != "2026-09-22 00:00:00" {
		t.Fatalf("date only: %v", b)
	}
	f.set("GET api/tasks", []any{taskJSON(6, "Ohne Termin", "", nil)})
	_, _ = h.CompleteTask(ctx, pluginsdk.CompleteTaskRequest{ListID: "tasks", ID: "6"})
	if b := f.lastCall("POST", "api/tasks/6/complete").Body; b["planned_at"] != nil {
		t.Fatalf("no due: %v", b)
	}
	if _, err := h.CompleteTask(ctx, pluginsdk.CompleteTaskRequest{ListID: "tasks", ID: "6", Planned: "morgen"}); codeOf(err) != "invalid_args" {
		t.Fatalf("bad planned: %v", err)
	}
	if _, err := h.CompleteTask(ctx, pluginsdk.CompleteTaskRequest{ListID: "tasks", ID: "999"}); codeOf(err) != "not_found" {
		t.Fatalf("unknown: %v", err)
	}

	// A checklist item is a PUT of is_completed.
	it, err = h.CompleteTask(ctx, pluginsdk.CompleteTaskRequest{ListID: "checklist-7", ID: "71"})
	if err != nil || !it.Done {
		t.Fatalf("check: %+v %v", it, err)
	}
	if b := f.lastCall("PUT", "api/task-lists/7/items/71").Body; b["is_completed"] != true || b["title"] != "Milch" {
		t.Fatalf("check body: %v", b)
	}
	it, _ = h.UncompleteTask(ctx, pluginsdk.CompleteTaskRequest{ListID: "checklist-7", ID: "72"})
	if it.Done {
		t.Fatalf("uncheck: %+v", it)
	}
	if b := f.lastCall("PUT", "api/task-lists/7/items/72").Body; b["is_completed"] != false {
		t.Fatalf("uncheck body: %v", b)
	}
}

func TestIdempotency(t *testing.T) {
	var i idempotency
	n := 0
	f := func() (pluginsdk.TaskItem, error) { n++; return pluginsdk.TaskItem{ID: "x"}, nil }
	for range 3 {
		if _, err := i.do("req-1", f); err != nil {
			t.Fatal(err)
		}
	}
	if n != 1 {
		t.Fatalf("ran %d times for one request ID", n)
	}
	_, _ = i.do("req-2", f)
	_, _ = i.do("", f)
	_, _ = i.do("", f)
	if n != 4 {
		t.Fatalf("runs: %d", n)
	}
	// A failure is not remembered.
	_, _ = i.do("req-3", func() (pluginsdk.TaskItem, error) { return pluginsdk.TaskItem{}, errAuth })
	if _, err := i.do("req-3", f); err != nil || n != 5 {
		t.Fatalf("retry after failure: %v %d", err, n)
	}
}

func TestCalendarWindowAndMapping(t *testing.T) {
	f := newFakeAPI(t)
	h, _ := newTestHandler(t, f, "en")
	ctx := context.Background()
	cals, err := h.Calendars(ctx)
	if err != nil || len(cals) != 1 || cals[0].ID != "occurrences" || cals[0].Name != "Appointments" {
		t.Fatalf("calendars: %+v %v", cals, err)
	}
	f.set("GET api/tasks/occurrences", []any{
		map[string]any{"planned_at": "2026-09-15 18:00:00", "is_completed": false, "task": taskJSON(2, "Müll", "", "FREQ=WEEKLY")},
		map[string]any{"planned_at": "2026-09-22 18:00:00", "is_completed": false, "task": taskJSON(2, "Müll", "", "FREQ=WEEKLY")},
		map[string]any{"planned_at": "2026-09-16 00:00:00", "is_completed": false, "task": taskJSON(3, "Versicherung", "", nil)},
		map[string]any{"planned_at": "2026-09-14 09:00:00", "is_completed": true, "task": taskJSON(1, "Reifen", "", nil)},
		map[string]any{"planned_at": nil, "is_completed": false, "task": taskJSON(5, "Ohne", "", nil)},
	})
	// The core's window is in UTC; TasksSphere gets it as wall clock of the zone.
	start := time.Date(2026, 8, 16, 10, 0, 0, 0, time.UTC)
	end := time.Date(2027, 10, 20, 10, 0, 0, 0, time.UTC)
	occ, err := h.Occurrences(ctx, "occurrences", start, end)
	if err != nil {
		t.Fatal(err)
	}
	q := f.lastCall("GET", "api/tasks/occurrences").Query
	if q["start"] != "2026-08-16 11:00:00" || q["end"] != "2027-10-20 11:00:00" {
		t.Fatalf("window: %v", q)
	}
	want := []pluginsdk.Occurrence{
		{Key: "2@2026-09-15 18:00:00", UID: "2", Title: "Müll", Start: "2026-09-15T18:00:00", End: "2026-09-15T18:30:00", Recurring: true},
		{Key: "2@2026-09-22 18:00:00", UID: "2", Title: "Müll", Start: "2026-09-22T18:00:00", End: "2026-09-22T18:30:00", Recurring: true},
		{Key: "3@2026-09-16 00:00:00", UID: "3", Title: "Versicherung", Start: "2026-09-16", AllDay: true},
	}
	if !reflect.DeepEqual(occ, want) {
		t.Fatalf("occurrences:\n got %+v\nwant %+v", occ, want)
	}
	if _, err := h.Occurrences(ctx, "other", start, end); codeOf(err) != "not_found" {
		t.Fatalf("unknown calendar: %v", err)
	}
}

func TestAuthFailureOnProviderCalls(t *testing.T) {
	for _, code := range []int{401, 403} {
		f := newFakeAPI(t)
		f.stdData()
		h, _ := newTestHandler(t, f, "de")
		f.setStatus("GET api/tasks", code)
		if _, err := h.TaskItems(context.Background(), "tasks"); codeOf(err) != "auth_failed" {
			t.Fatalf("HTTP %d: %v", code, err)
		}
	}
}

func TestNotConfigured(t *testing.T) {
	h := &handler{}
	if _, err := h.TaskLists(context.Background()); codeOf(err) != "unavailable" {
		t.Fatalf("not configured: %v", err)
	}
	if _, err := h.Calendars(context.Background()); codeOf(err) != "unavailable" {
		t.Fatalf("calendars not configured: %v", err)
	}
}

// The SDK deadline of a request ends the call to TasksSphere at once.
func TestDeadlineIsHonoured(t *testing.T) {
	f := newFakeAPI(t)
	f.block = make(chan struct{})
	t.Cleanup(func() { close(f.block) })
	h, _ := newTestHandler(t, f, "de")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	begin := time.Now()
	_, err := h.TaskLists(ctx)
	if codeOf(err) != "timeout" {
		t.Fatalf("want timeout, got %v", err)
	}
	if d := time.Since(begin); d > 3*time.Second {
		t.Fatalf("took %v", d)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if _, err := h.TaskLists(ctx2); codeOf(err) != "canceled" {
		t.Fatalf("want canceled, got %v", err)
	}
}
