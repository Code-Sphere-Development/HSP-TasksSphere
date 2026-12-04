package main

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// providerError gives the core a code for a failed call. The texts hold no
// token and no response body.
func providerError(err error) error {
	var pe *pluginsdk.Error
	var se *statusError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &pe):
		return err
	case errors.Is(err, context.DeadlineExceeded):
		return pluginsdk.Errorf("timeout", "TasksSphere did not answer in time")
	case errors.Is(err, context.Canceled):
		return pluginsdk.Errorf("canceled", "request canceled")
	case errors.Is(err, errAuth):
		return pluginsdk.Errorf("auth_failed", "%v", err)
	case errors.Is(err, errInvalidReply), errors.Is(err, errTooLarge):
		return pluginsdk.Errorf("invalid_reply", "%v", err)
	case errors.As(err, &se) && se.code == 404:
		return pluginsdk.Errorf("not_found", "not found in TasksSphere")
	case errors.As(err, &se) && se.code >= 400 && se.code < 500:
		return pluginsdk.Errorf("rejected", "%v", err)
	}
	return pluginsdk.Errorf("unavailable", "%v", err)
}

// client returns the client of the running configuration.
func (h *handler) client() (*client, string, *time.Location, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cl == nil {
		return nil, "", nil, pluginsdk.ErrUnavailable
	}
	return h.cl, h.locale, h.zone(), nil
}

// TaskLists: the list of the open tasks and one list per checklist.
func (h *handler) TaskLists(ctx context.Context) ([]pluginsdk.TaskList, error) {
	cl, loc, _, err := h.client()
	if err != nil {
		return nil, err
	}
	lists, err := cl.taskLists(ctx)
	if err != nil {
		return nil, providerError(err)
	}
	return taskLists(lists, loc), nil
}

// TaskItems asks the source every time: the mirror of the core is
// reconciled against the truth.
func (h *handler) TaskItems(ctx context.Context, listID string) ([]pluginsdk.TaskItem, error) {
	cl, _, loc, err := h.client()
	if err != nil {
		return nil, err
	}
	check, n, err := parseListID(listID)
	if err != nil {
		return nil, err
	}
	if check {
		c, err := cl.checklist(ctx, n)
		if err != nil {
			return nil, providerError(err)
		}
		return checklistItems(c), nil
	}
	items, _, _, err := h.taskData(ctx, cl, loc)
	return items, providerError(err)
}

// taskData reads the open tasks and the latest completions (two requests).
func (h *handler) taskData(ctx context.Context, cl *client, loc *time.Location) ([]pluginsdk.TaskItem, []apiTask, []apiCompletion, error) {
	open, err := cl.tasks(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	done, err := cl.completed(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	// Whose token this is names the assignee of the tasks assigned to them; the
	// profile is asked once (best effort: without it tasks carry no assignee).
	if cl.owner() == nil {
		_ = cl.profile(ctx)
	}
	return taskItems(open, done, loc, cl.owner()), open, done, nil
}

// itemOf reads the task with the ID (open or one of the latest completions).
func (h *handler) itemOf(ctx context.Context, cl *client, loc *time.Location, id int) (pluginsdk.TaskItem, error) {
	items, _, _, err := h.taskData(ctx, cl, loc)
	if err != nil {
		return pluginsdk.TaskItem{}, providerError(err)
	}
	for _, it := range items {
		if it.ID == strconv.Itoa(id) {
			return it, nil
		}
	}
	return pluginsdk.TaskItem{}, pluginsdk.Errorf("not_found", "unknown item")
}

func itemID(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, pluginsdk.Errorf("not_found", "unknown item")
	}
	return n, nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (h *handler) CreateTask(ctx context.Context, req pluginsdk.CreateTaskRequest) (pluginsdk.TaskItem, error) {
	cl, _, loc, err := h.client()
	if err != nil {
		return pluginsdk.TaskItem{}, err
	}
	check, n, err := parseListID(req.ListID)
	if err != nil {
		return pluginsdk.TaskItem{}, err
	}
	return h.idem.do(pluginsdk.RequestID(ctx), func() (pluginsdk.TaskItem, error) {
		if check {
			if req.DueDate != "" || req.DueTime != "" {
				return pluginsdk.TaskItem{}, pluginsdk.Errorf("invalid_args", "checklist items have no due date")
			}
			it, err := cl.createItem(ctx, n, map[string]any{"title": req.Title, "note": nullable(req.Notes)})
			if err != nil {
				return pluginsdk.TaskItem{}, providerError(err)
			}
			if it.ID == 0 { // no item in the answer: the newest one with the title
				c, err := cl.checklist(ctx, n)
				if err != nil {
					return pluginsdk.TaskItem{}, providerError(err)
				}
				for _, x := range c.Items {
					if x.Title == req.Title && x.ID > it.ID {
						it = x
					}
				}
			}
			if it.ID == 0 {
				return pluginsdk.TaskItem{}, providerError(errInvalidReply)
			}
			return checklistItem(it), nil
		}
		due, err := apiDue(req.DueDate, req.DueTime)
		if err != nil {
			return pluginsdk.TaskItem{}, err
		}
		t, err := cl.createTask(ctx, map[string]any{"title": req.Title, "description": nullable(req.Notes), "due_at": due})
		if err != nil {
			return pluginsdk.TaskItem{}, providerError(err)
		}
		if t.ID == 0 {
			return pluginsdk.TaskItem{}, providerError(errInvalidReply)
		}
		return h.itemOr(ctx, cl, loc, taskItem(t, cl.owner())), nil
	})
}

// itemOr is the current state of the task, or fallback if it cannot be read
// (the write already happened; the next poll fixes the rest).
func (h *handler) itemOr(ctx context.Context, cl *client, loc *time.Location, fallback pluginsdk.TaskItem) pluginsdk.TaskItem {
	id, _ := strconv.Atoi(fallback.ID)
	if it, err := h.itemOf(ctx, cl, loc, id); err == nil {
		return it
	}
	return fallback
}

func (h *handler) UpdateTask(ctx context.Context, req pluginsdk.UpdateTaskRequest) (pluginsdk.TaskItem, error) {
	cl, _, loc, err := h.client()
	if err != nil {
		return pluginsdk.TaskItem{}, err
	}
	check, n, err := parseListID(req.ListID)
	if err != nil {
		return pluginsdk.TaskItem{}, err
	}
	id, err := itemID(req.ID)
	if err != nil {
		return pluginsdk.TaskItem{}, err
	}
	if check {
		return h.updateChecklistItem(ctx, cl, n, id, req)
	}
	fields := map[string]any{}
	if req.Title != nil {
		fields["title"] = *req.Title
	}
	if req.Notes != nil {
		fields["description"] = nullable(*req.Notes)
	}
	if req.DueDate != nil || req.DueTime != nil {
		cur, err := h.itemOf(ctx, cl, loc, id)
		if err != nil {
			return pluginsdk.TaskItem{}, err
		}
		date, tod := cur.DueDate, cur.DueTime
		if req.DueDate != nil {
			date = *req.DueDate
			if date == "" {
				tod = ""
			}
		}
		if req.DueTime != nil {
			tod = *req.DueTime
		}
		due, err := apiDue(date, tod)
		if err != nil {
			return pluginsdk.TaskItem{}, err
		}
		fields["due_at"] = due
	}
	if len(fields) > 0 {
		if err := cl.updateTask(ctx, id, fields); err != nil {
			return pluginsdk.TaskItem{}, providerError(err)
		}
	}
	return h.itemOf(ctx, cl, loc, id)
}

// updateChecklistItem merges the change into the current item and writes all
// of its fields, like the Home Assistant integration does.
func (h *handler) updateChecklistItem(ctx context.Context, cl *client, list, id int, req pluginsdk.UpdateTaskRequest) (pluginsdk.TaskItem, error) {
	if (req.DueDate != nil && *req.DueDate != "") || (req.DueTime != nil && *req.DueTime != "") {
		return pluginsdk.TaskItem{}, pluginsdk.Errorf("invalid_args", "checklist items have no due date")
	}
	it, err := h.checklistItemOf(ctx, cl, list, id)
	if err != nil {
		return pluginsdk.TaskItem{}, err
	}
	if req.Title != nil {
		it.Title = *req.Title
	}
	if req.Notes != nil {
		n := *req.Notes
		it.Note = &n
	}
	return h.writeChecklistItem(ctx, cl, list, it)
}

func (h *handler) checklistItemOf(ctx context.Context, cl *client, list, id int) (apiChecklistItem, error) {
	c, err := cl.checklist(ctx, list)
	if err != nil {
		return apiChecklistItem{}, providerError(err)
	}
	for _, it := range c.Items {
		if it.ID == id {
			return it, nil
		}
	}
	return apiChecklistItem{}, pluginsdk.Errorf("not_found", "unknown item")
}

func (h *handler) writeChecklistItem(ctx context.Context, cl *client, list int, it apiChecklistItem) (pluginsdk.TaskItem, error) {
	err := cl.updateItem(ctx, list, it.ID, map[string]any{"title": it.Title, "note": it.Note, "is_completed": it.IsCompleted})
	if err != nil {
		return pluginsdk.TaskItem{}, providerError(err)
	}
	return checklistItem(it), nil
}

func (h *handler) DeleteTask(ctx context.Context, listID, itemIDStr string) error {
	cl, _, _, err := h.client()
	if err != nil {
		return err
	}
	check, n, err := parseListID(listID)
	if err != nil {
		return err
	}
	id, err := itemID(itemIDStr)
	if err != nil {
		return err
	}
	if check {
		err = cl.deleteItem(ctx, n, id)
	} else {
		err = cl.deleteTask(ctx, id)
	}
	return providerError(err)
}

func (h *handler) CompleteTask(ctx context.Context, req pluginsdk.CompleteTaskRequest) (pluginsdk.TaskItem, error) {
	return h.idem.do(pluginsdk.RequestID(ctx), func() (pluginsdk.TaskItem, error) { return h.setDone(ctx, req, true) })
}

func (h *handler) UncompleteTask(ctx context.Context, req pluginsdk.CompleteTaskRequest) (pluginsdk.TaskItem, error) {
	return h.setDone(ctx, req, false)
}

// setDone completes or reopens an item. A task goes through
// POST api/tasks/{id}/complete or /uncomplete with planned_at; a checklist
// item is a PUT of is_completed.
func (h *handler) setDone(ctx context.Context, req pluginsdk.CompleteTaskRequest, done bool) (pluginsdk.TaskItem, error) {
	cl, _, loc, err := h.client()
	if err != nil {
		return pluginsdk.TaskItem{}, err
	}
	check, n, err := parseListID(req.ListID)
	if err != nil {
		return pluginsdk.TaskItem{}, err
	}
	id, err := itemID(req.ID)
	if err != nil {
		return pluginsdk.TaskItem{}, err
	}
	if check {
		it, err := h.checklistItemOf(ctx, cl, n, id)
		if err != nil {
			return pluginsdk.TaskItem{}, err
		}
		it.IsCompleted = done
		return h.writeChecklistItem(ctx, cl, n, it)
	}
	pa, err := apiPlanned(req.Planned)
	if err != nil {
		return pluginsdk.TaskItem{}, err
	}
	before, err := h.itemOf(ctx, cl, loc, id)
	if err != nil {
		return pluginsdk.TaskItem{}, err
	}
	if err := cl.completeTask(ctx, id, pa, !done); err != nil {
		return pluginsdk.TaskItem{}, providerError(err)
	}
	// The answer is the new state; if it cannot be read, the old item with
	// the flag turned (the next poll reports the rest).
	before.Done = done
	return h.itemOr(ctx, cl, loc, before), nil
}

// Calendars: one read-only calendar of all occurrences.
func (h *handler) Calendars(context.Context) ([]pluginsdk.CalendarInfo, error) {
	if _, loc, _, err := h.client(); err != nil {
		return nil, err
	} else {
		return []pluginsdk.CalendarInfo{{ID: calendarID, Name: text(loc, "calendar")}}, nil
	}
}

// Occurrences asks for the window in the wall clock of the core's zone.
func (h *handler) Occurrences(ctx context.Context, id string, start, end time.Time) ([]pluginsdk.Occurrence, error) {
	cl, _, loc, err := h.client()
	if err != nil {
		return nil, err
	}
	if id != calendarID {
		return nil, pluginsdk.Errorf("not_found", "unknown calendar")
	}
	in, err := cl.occurrences(ctx, start.In(loc), end.In(loc))
	if err != nil {
		return nil, providerError(err)
	}
	return occurrences(in), nil
}

// idempotency remembers the answers of create and complete by request ID, so
// that a repeated request (same ID) is not executed twice.
type idempotency struct {
	mu      sync.Mutex
	results map[string]idemEntry
}

type idemEntry struct {
	item pluginsdk.TaskItem
	at   time.Time
}

const (
	idemTTL = 10 * time.Minute
	idemMax = 256
)

// do runs f once per key; without a key it just runs f. Calls are
// serialized, which keeps two simultaneous repeats from both running.
func (i *idempotency) do(key string, f func() (pluginsdk.TaskItem, error)) (pluginsdk.TaskItem, error) {
	if key == "" {
		return f()
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	now := time.Now()
	if i.results == nil {
		i.results = map[string]idemEntry{}
	}
	for k, e := range i.results {
		if now.Sub(e.at) > idemTTL {
			delete(i.results, k)
		}
	}
	if e, ok := i.results[key]; ok {
		return e.item, nil
	}
	it, err := f()
	if err != nil {
		return it, err
	}
	if len(i.results) >= idemMax { // drop the oldest
		keys := make([]string, 0, len(i.results))
		for k := range i.results {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(a, b int) bool { return i.results[keys[a]].at.Before(i.results[keys[b]].at) })
		delete(i.results, keys[0])
	}
	i.results[key] = idemEntry{it, now}
	return it, nil
}
