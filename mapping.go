package main

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	// apiTime is how TasksSphere writes times: wall clock without zone.
	apiTime = "2006-01-02 15:04:05"

	tasksListID     = "tasks"
	checklistPrefix = "checklist-"
	calendarID      = "occurrences"
	// eventDuration is the length of a task in the calendar: tasks have none,
	// an event needs an end.
	eventDuration = 30 * time.Minute
	listTypeCheck = "checklist"
)

// wallZone is the zone wall clock values are read in: TasksSphere writes
// most times as wall clock without zone, but some (planned_at of
// api/tasks/occurrences) as an absolute time ("2026-12-02T08:00:00.000000Z"),
// which is turned into the wall clock of this zone. Tests may replace it.
var wallZone = time.Local

// parseWall reads a time of the API as wall clock: "2006-01-02 15:04:05",
// its "T" variants, a date, or an RFC 3339 time with zone (converted to
// wallZone). The result carries no zone meaning: it is only split into
// fields or anchored with at().
func parseWall(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		l := t.In(wallZone)
		return time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), l.Minute(), l.Second(), 0, time.UTC), true
	}
	for _, layout := range []string{apiTime, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// at anchors a wall clock value in a zone.
func at(w time.Time, loc *time.Location) time.Time {
	return time.Date(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), w.Second(), 0, loc)
}

// midnight: a time of 00:00:00 means "no time of day" (a due date only);
// TasksSphere cannot tell the two apart, and a date-only task is written as
// "<date> 00:00:00".
func midnight(w time.Time) bool { return w.Hour() == 0 && w.Minute() == 0 && w.Second() == 0 }

// dueFields splits a due_at into the SDK's due_date and due_time.
func dueFields(s *string) (date, tod string) {
	if s == nil {
		return "", ""
	}
	w, ok := parseWall(*s)
	if !ok {
		return "", ""
	}
	date = w.Format(time.DateOnly)
	if !midnight(w) {
		tod = w.Format("15:04")
	}
	return date, tod
}

// planned is the SDK's name of a planned_at: "YYYY-MM-DD" or
// "YYYY-MM-DDTHH:MM", "" without one.
func planned(s *string) string {
	date, tod := dueFields(s)
	if tod != "" {
		return date + "T" + tod
	}
	return date
}

// apiPlanned turns the SDK's planned back into a planned_at ("" stays "").
func apiPlanned(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	w, ok := parseWall(p)
	if !ok {
		return "", pluginsdk.Errorf("invalid_args", "planned must be YYYY-MM-DD or YYYY-MM-DDTHH:MM")
	}
	return w.Format(apiTime), nil
}

// apiDue builds a due_at from the SDK's due_date and due_time ("" date: none).
func apiDue(date, tod string) (*string, error) {
	if date == "" {
		if tod != "" {
			return nil, pluginsdk.Errorf("invalid_args", "due_time needs due_date")
		}
		return nil, nil
	}
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return nil, pluginsdk.Errorf("invalid_args", "due_date must be YYYY-MM-DD")
	}
	if tod != "" {
		t, err := time.Parse("15:04", tod)
		if err != nil {
			return nil, pluginsdk.Errorf("invalid_args", "due_time must be HH:MM")
		}
		d = d.Add(time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute)
	}
	s := d.Format(apiTime)
	return &s, nil
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func checklistListID(id int) string { return checklistPrefix + strconv.Itoa(id) }

// parseListID reads a list ID of this plugin: tasksListID (checklist false,
// n 0) or "checklist-<n>".
func parseListID(id string) (checklist bool, n int, err error) {
	if id == tasksListID {
		return false, 0, nil
	}
	if s, ok := strings.CutPrefix(id, checklistPrefix); ok {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			return true, n, nil
		}
	}
	return false, 0, pluginsdk.Errorf("not_found", "unknown list")
}

// taskLists reports one list per checklist, in order of their ID, and the
// list of the open tasks first.
func taskLists(lists []apiTaskList, loc string) []pluginsdk.TaskList {
	out := []pluginsdk.TaskList{{ID: tasksListID, Name: text(loc, "list_tasks"), HasDueDates: true}}
	var checks []apiTaskList
	for _, l := range lists {
		if l.Type == listTypeCheck {
			checks = append(checks, l)
		}
	}
	sort.Slice(checks, func(i, j int) bool { return checks[i].ID < checks[j].ID })
	for _, l := range checks {
		out = append(out, pluginsdk.TaskList{ID: checklistListID(l.ID), Name: l.Title})
	}
	return out
}

// checklistItems maps the items of a checklist. They carry no completions:
// TasksSphere has no history for them, so the core may guess.
func checklistItems(c apiChecklist) []pluginsdk.TaskItem {
	out := make([]pluginsdk.TaskItem, 0, len(c.Items))
	for _, it := range c.Items {
		out = append(out, checklistItem(it))
	}
	return out
}

func checklistItem(it apiChecklistItem) pluginsdk.TaskItem {
	return pluginsdk.TaskItem{ID: strconv.Itoa(it.ID), Title: it.Title, Notes: str(it.Note), Done: it.IsCompleted}
}

// taskItem maps an open task; the completions are filled by the caller. The
// API names the responsible user by id only: when that is the owner of the
// token, their name and e-mail (api/profile) go to the core as the assignee,
// which matches them against its users. Tasks assigned to anybody else carry
// no assignee.
func taskItem(t apiTask, me *apiUser) pluginsdk.TaskItem {
	date, tod := dueFields(t.DueAt)
	it := pluginsdk.TaskItem{ID: strconv.Itoa(t.ID), Title: t.Title, Notes: str(t.Description),
		DueDate: date, DueTime: tod, Recurring: t.recurring(), Completions: []pluginsdk.TaskCompletion{}}
	if me != nil && t.AssignedTo != nil && *t.AssignedTo == me.ID {
		if name, email := me.displayName(), strings.TrimSpace(me.Email); name != "" || email != "" {
			it.Assignee = &pluginsdk.TaskAssignee{Name: name, Email: email}
		}
	}
	return it
}

// taskItems maps the open tasks and the latest completions (at most the 10
// the server gives) to the items of the list "Aufgaben". The completions of a
// task go to its item; a task that is not open any more (done once) comes
// back as a done item, so the core can show it and reopen it. Completions
// is never nil: the endpoint answered.
func taskItems(open []apiTask, done []apiCompletion, loc *time.Location, me *apiUser) []pluginsdk.TaskItem {
	byTask := map[int][]apiCompletion{}
	for _, c := range done {
		if c.Task != nil {
			byTask[c.Task.ID] = append(byTask[c.Task.ID], c)
		}
	}
	items := make([]pluginsdk.TaskItem, 0, len(open)+len(byTask))
	seen := map[int]bool{}
	for _, t := range open {
		it := taskItem(t, me)
		it.Completions = completions(byTask[t.ID], loc)
		items = append(items, it)
		seen[t.ID] = true
	}
	for id, cs := range byTask {
		if seen[id] {
			continue
		}
		latest := cs[0]
		for _, c := range cs[1:] {
			if c.CompletedAt > latest.CompletedAt {
				latest = c
			}
		}
		it := taskItem(*latest.Task, me)
		// The completed occurrence is the due date a reopen must name.
		it.DueDate, it.DueTime = dueFields(latest.PlannedAt)
		it.Done = true
		it.Completions = completions(cs, loc)
		if w, ok := parseWall(latest.CompletedAt); ok {
			d := at(w, loc)
			it.DoneAt = &d
		}
		items = append(items, it)
	}
	sort.Slice(items, func(i, j int) bool { return numLess(items[i].ID, items[j].ID) })
	return items
}

func numLess(a, b string) bool {
	x, _ := strconv.Atoi(a)
	y, _ := strconv.Atoi(b)
	return x < y
}

// completions maps entries of api/tasks/completed; an entry whose time cannot
// be read is left out. Never nil.
func completions(cs []apiCompletion, loc *time.Location) []pluginsdk.TaskCompletion {
	out := make([]pluginsdk.TaskCompletion, 0, len(cs))
	for _, c := range cs {
		w, ok := parseWall(c.CompletedAt)
		if !ok {
			continue
		}
		out = append(out, pluginsdk.TaskCompletion{Planned: planned(c.PlannedAt), DoneAt: at(w, loc)})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].DoneAt.Equal(out[j].DoneAt) {
			return out[i].DoneAt.Before(out[j].DoneAt)
		}
		return out[i].Planned < out[j].Planned
	})
	return out
}

// occurrences maps the entries of api/tasks/occurrences to events. Completed
// occurrences are left out. A time of 00:00:00 is an all-day event.
func occurrences(in []apiOccurrence) []pluginsdk.Occurrence {
	out := make([]pluginsdk.Occurrence, 0, len(in))
	seen := map[string]bool{}
	for _, o := range in {
		if o.IsCompleted || o.Task == nil || o.PlannedAt == nil {
			continue
		}
		w, ok := parseWall(*o.PlannedAt)
		if !ok {
			continue
		}
		key := strconv.Itoa(o.Task.ID) + "@" + w.Format(apiTime)
		if seen[key] {
			continue
		}
		seen[key] = true
		ev := pluginsdk.Occurrence{Key: key, UID: strconv.Itoa(o.Task.ID), Title: o.Task.Title,
			Description: str(o.Task.Description), Recurring: o.Task.recurring()}
		if midnight(w) {
			ev.Start, ev.AllDay = w.Format(time.DateOnly), true
		} else {
			ev.Start, ev.End = w.Format("2006-01-02T15:04:05"), w.Add(eventDuration).Format("2006-01-02T15:04:05")
		}
		out = append(out, ev)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// counts are the three sensor values at the time now (in loc).
type counts struct{ Overdue, DueToday, CompletedToday int }

func countTasks(open []apiTask, done []apiCompletion, now time.Time, loc *time.Location) counts {
	var c counts
	today := now.In(loc).Format(time.DateOnly)
	for _, t := range open {
		if t.DueAt == nil {
			continue
		}
		w, ok := parseWall(*t.DueAt)
		if !ok {
			continue
		}
		if at(w, loc).Before(now) {
			c.Overdue++
		}
		if w.Format(time.DateOnly) == today {
			c.DueToday++
		}
	}
	for _, d := range done {
		if w, ok := parseWall(d.CompletedAt); ok && w.Format(time.DateOnly) == today {
			c.CompletedToday++
		}
	}
	return c
}
