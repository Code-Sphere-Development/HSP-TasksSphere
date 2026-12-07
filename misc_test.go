package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestParseConfig(t *testing.T) {
	c, err := parseConfig([]byte(`{"base_url":" https://tasks.example.org/ ","token":" abc "}`))
	if err != nil || c.BaseURL != "https://tasks.example.org" || c.Token != "abc" || c.PollMinutes != 5 {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	if c, err = parseConfig([]byte(`{"base_url":"http://10.0.0.5:8080/app","token":"x","poll_minutes":120}`)); err != nil || c.PollMinutes != 120 || c.BaseURL != "http://10.0.0.5:8080/app" {
		t.Fatalf("http with port and path: %+v %v", c, err)
	}
	bad := []string{
		``, `{}`, `[]`, `{"base_url":"https://x"}`, `{"token":"x"}`,
		`{"base_url":"ftp://x","token":"x"}`, `{"base_url":"file:///etc/passwd","token":"x"}`,
		`{"base_url":"javascript:alert(1)","token":"x"}`, `{"base_url":"//x","token":"x"}`, `{"base_url":"https://","token":"x"}`,
		`{"base_url":"https://u:p@x","token":"x"}`, `{"base_url":"https://x?a=b","token":"x"}`,
		`{"base_url":"https://x","token":"x","poll_minutes":0}`, `{"base_url":"https://x","token":"x","poll_minutes":121}`,
	}
	for _, in := range bad {
		if _, err := parseConfig([]byte(in)); err == nil {
			t.Errorf("accepted %q", in)
		} else if strings.Contains(err.Error(), `"x"`) {
			t.Errorf("error repeats the config: %v", err)
		}
	}
}

func TestNames(t *testing.T) {
	for _, tc := range []struct{ in, key, want string }{
		{"", "overdue", "Überfällig"}, {"de", "due_today", "Heute fällig"}, {"de-DE", "completed_today", "Heute erledigt"},
		{"en", "overdue", "Overdue"}, {"EN_us", "due_today", "Due today"}, {"fr", "completed_today", "Heute erledigt"},
		{"en", "list_tasks", "Tasks"}, {"de", "calendar", "Termine"},
	} {
		if got := text(tc.in, tc.key); got != tc.want {
			t.Errorf("text(%q,%q) = %q, want %q", tc.in, tc.key, got, tc.want)
		}
	}
	var de, en []string
	for k := range textDE {
		de = append(de, k)
	}
	for k := range textEN {
		en = append(en, k)
	}
	sort.Strings(de)
	sort.Strings(en)
	if !reflect.DeepEqual(de, en) {
		t.Fatalf("de and en names differ: %v %v", de, en)
	}
}

// Neither the token nor a response body reaches an error or a log line.
func TestNoSecretsInErrorsOrLogs(t *testing.T) {
	f := newFakeAPI(t)
	f.stdData()
	h, sink := newTestHandler(t, f, "de")
	f.setStatus("GET api/tasks", 500)
	f.setRaw("GET api/task-lists/7", "{broken SECRET-BODY")
	ctx := context.Background()
	var errs []error
	_, err := h.TaskItems(ctx, "tasks")
	errs = append(errs, err)
	_, err = h.TaskItems(ctx, "checklist-7")
	errs = append(errs, err)
	h.round(ctx, h.sess)
	h.round(ctx, h.sess)
	for _, e := range errs {
		if e == nil || strings.Contains(e.Error(), "SECRET-BODY") || strings.Contains(e.Error(), testToken) {
			t.Fatalf("error: %v", e)
		}
	}
	raw, _ := h.Action(ctx, "status", nil)
	all := string(raw) + strings.Join(sink.logs, "\n")
	if len(sink.logs) == 0 || strings.Contains(all, "SECRET-BODY") || strings.Contains(all, testToken) {
		t.Fatalf("logs/status: %s", all)
	}
}

func TestResponseLimitAndRedirect(t *testing.T) {
	f := newFakeAPI(t)
	h, _ := newTestHandler(t, f, "de")
	f.setRaw("GET api/task-lists", "["+strings.Repeat(" ", maxResponse)+"]")
	if _, err := h.TaskLists(context.Background()); codeOf(err) != "invalid_reply" {
		t.Fatalf("oversized reply: %v", err)
	}
	// A redirect is not followed (the token must not travel on).
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("redirect followed with auth %q", r.Header.Get("Authorization"))
	}))
	defer other.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer redir.Close()
	cl := newClient(redir.URL, testToken)
	if err := cl.profile(context.Background()); err == nil {
		t.Fatal("redirect accepted")
	}
}

func TestMapping(t *testing.T) {
	for _, tc := range []struct{ in, date, tod, planned string }{
		{"2026-09-15 08:00:00", "2026-09-15", "08:00", "2026-09-15T08:00"},
		{"2026-09-15T08:00:00", "2026-09-15", "08:00", "2026-09-15T08:00"},
		{"2026-09-15 00:00:00", "2026-09-15", "", "2026-09-15"},
		{"kaputt", "", "", ""},
	} {
		d, tm := dueFields(&tc.in)
		if d != tc.date || tm != tc.tod || planned(&tc.in) != tc.planned {
			t.Errorf("%q: %q %q %q", tc.in, d, tm, planned(&tc.in))
		}
	}
	if d, tm := dueFields(nil); d != "" || tm != "" || planned(nil) != "" {
		t.Error("nil due")
	}
	for _, rule := range []any{nil, "", "  ", map[string]any{}} {
		if (apiTask{RecurrenceRule: rule}).recurring() {
			t.Errorf("rule %v is not recurring", rule)
		}
	}
	for _, rule := range []any{"FREQ=DAILY", map[string]any{"freq": "daily"}, float64(1)} {
		if !(apiTask{RecurrenceRule: rule}).recurring() {
			t.Errorf("rule %v is recurring", rule)
		}
	}
}

func TestPluginFiles(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("plugin", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		ID         string   `yaml:"id"`
		Version    string   `yaml:"version"`
		Protocol   int      `yaml:"protocol"`
		Provides   []string `yaml:"provides"`
		Executable string   `yaml:"executable"`
		UI         struct {
			Actions []struct{ ID, Min string } `yaml:"actions"`
		} `yaml:"ui"`
	}
	if err := yaml.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.ID != "taskssphere" || !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(m.Version) || m.Protocol != 1 || !reflect.DeepEqual(m.Provides, []string{"tasks", "calendar"}) {
		t.Fatalf("manifest: %+v", m)
	}
	for _, a := range m.UI.Actions {
		if a.Min != "admin" {
			t.Errorf("action %s is not admin-only", a.ID)
		}
	}

	var schema struct {
		Required   []string                  `json:"required"`
		Properties map[string]map[string]any `json:"properties"`
	}
	b, _ := os.ReadFile(filepath.Join("plugin", "schema.json"))
	if err := json.Unmarshal(b, &schema); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(schema.Required, []string{"base_url", "token"}) || schema.Properties["token"]["format"] != "password" ||
		schema.Properties["poll_minutes"]["minimum"] != float64(1) || schema.Properties["poll_minutes"]["maximum"] != float64(120) ||
		schema.Properties["poll_minutes"]["default"] != float64(5) {
		t.Fatalf("schema: %+v", schema)
	}
	for _, lang := range []string{"de", "en"} {
		var tx map[string]string
		b, _ := os.ReadFile(filepath.Join("plugin", "i18n", lang+".json"))
		if err := json.Unmarshal(b, &tx); err != nil {
			t.Fatal(err)
		}
		for name, p := range schema.Properties {
			if tx[p["title"].(string)] == "" {
				t.Errorf("%s: no text for %s", lang, name)
			}
		}
	}
}
