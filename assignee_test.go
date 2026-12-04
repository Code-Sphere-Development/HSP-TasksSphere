package main

import (
	"context"
	"reflect"
	"testing"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// The API names the responsible user by id only. A task assigned to the owner
// of the token carries their name and e-mail (api/profile) as assignee for the
// core to match; everybody else's tasks carry none.
func TestTaskItemsCarryTheOwnersAssignee(t *testing.T) {
	f := newFakeAPI(t)
	f.set("GET api/profile", map[string]any{"id": 5, "name": "Zuhause", "first_name": "Anna", "last_name": "Müller", "email": "anna@example.org"})
	f.set("GET api/tasks", []any{
		map[string]any{"id": 1, "title": "Eigene", "assigned_to": 5},
		map[string]any{"id": 2, "title": "Fremde", "assigned_to": 9},
		map[string]any{"id": 3, "title": "Niemand", "assigned_to": nil},
	})
	h, _ := newTestHandler(t, f, "de")
	items, err := h.TaskItems(context.Background(), "tasks")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*pluginsdk.TaskAssignee{}
	for _, it := range items {
		got[it.ID] = it.Assignee
	}
	want := map[string]*pluginsdk.TaskAssignee{"1": {Name: "Anna Müller", Email: "anna@example.org"}, "2": nil, "3": nil}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("assignees %+v, want %+v", got, want)
	}
}

// Without a usable profile the tasks come without assignee instead of failing.
func TestTaskItemsWithoutProfileHaveNoAssignee(t *testing.T) {
	f := newFakeAPI(t)
	f.set("GET api/tasks", []any{map[string]any{"id": 1, "title": "Eigene", "assigned_to": 5}})
	f.set("GET api/profile", map[string]any{"name": "ohne id"})
	h, _ := newTestHandler(t, f, "de")
	items, err := h.TaskItems(context.Background(), "tasks")
	if err != nil || len(items) != 1 || items[0].Assignee != nil {
		t.Fatalf("items %+v, err %v", items, err)
	}
}
