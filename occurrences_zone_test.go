package main

import (
	"testing"
	"time"
)

// TasksSphere writes planned_at of api/tasks/occurrences as an absolute
// time ("…Z", Laravel's default for a raw Carbon); such entries must not be
// dropped, and they show in the wall clock of wallZone.
func TestOccurrencesAcceptAbsoluteTimes(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no zone data")
	}
	old := wallZone
	wallZone = berlin
	defer func() { wallZone = old }()
	s := func(v string) *string { return &v }
	in := []apiOccurrence{
		{PlannedAt: s("2026-12-02T08:00:00.000000Z"), Task: &apiTask{ID: 1, Title: "Müll"}},
		{PlannedAt: s("2026-12-03T23:00:00.000000Z"), Task: &apiTask{ID: 2, Title: "Ganztägig"}}, // 00:00 in Berlin
		{PlannedAt: s("2026-12-05 18:30:00"), Task: &apiTask{ID: 3, Title: "Wanduhr"}},
		{PlannedAt: s("kaputt"), Task: &apiTask{ID: 4, Title: "Unlesbar"}},
	}
	out := occurrences(in)
	if len(out) != 3 {
		t.Fatalf("got %d events: %+v", len(out), out)
	}
	by := map[string]string{}
	allDay := map[string]bool{}
	for _, ev := range out {
		by[ev.Title], allDay[ev.Title] = ev.Start, ev.AllDay
	}
	if by["Müll"] != "2026-12-02T09:00:00" || allDay["Müll"] {
		t.Errorf("Müll: %q allDay=%v", by["Müll"], allDay["Müll"])
	}
	if by["Ganztägig"] != "2026-12-04" || !allDay["Ganztägig"] {
		t.Errorf("Ganztägig: %q allDay=%v", by["Ganztägig"], allDay["Ganztägig"])
	}
	if by["Wanduhr"] != "2026-12-05T18:30:00" {
		t.Errorf("Wanduhr: %q", by["Wanduhr"])
	}
}
