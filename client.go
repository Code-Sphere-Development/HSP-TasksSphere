package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// requestTimeout bounds every call, on top of the deadline of its context.
	requestTimeout = 20 * time.Second
	// maxResponse caps what is read of an answer.
	maxResponse = 4 << 20
)

var (
	// errAuth: the token was rejected (401 or 403).
	errAuth = errors.New("authentication failed: the token was rejected, create a new API token in TasksSphere (Profile)")
	// errInvalidReply: the answer is empty, "null" or not what the endpoint
	// promises. A list endpoint must answer [], never nothing.
	errInvalidReply = errors.New("invalid reply from TasksSphere")
	errTooLarge     = errors.New("reply from TasksSphere is larger than 4 MiB")
)

// statusError is an unexpected HTTP status. It carries the number only: a
// response body can hold anything and is never kept.
type statusError struct{ code int }

func (e *statusError) Error() string { return "TasksSphere answered with HTTP " + strconv.Itoa(e.code) }

// client talks to one TasksSphere instance with a bearer token. The token
// appears only in the Authorization header, never in an error or a log line.
type client struct {
	base  string // without trailing slash
	token string
	http  *http.Client

	mu sync.Mutex
	me *apiUser // the owner of the token (api/profile), once known
}

func newClient(base, token string) *client {
	return &client{base: base, token: token, http: &http.Client{
		Timeout: requestTimeout,
		// A redirect would send the token on to wherever it points.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// do sends a request and decodes the JSON answer into out (nil: ignore it).
// With body != nil it is sent as JSON. An empty or null answer is an
// errInvalidReply unless emptyOK.
func (c *client) do(ctx context.Context, method, path string, query url.Values, body, out any, emptyOK bool) error {
	u := c.base + "/" + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return errors.New("invalid request URL")
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// The *url.Error repeats the URL; the cause is enough.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("request to TasksSphere failed: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return errAuth
	case resp.StatusCode >= 300:
		return &statusError{resp.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return fmt.Errorf("reading the reply from TasksSphere failed: %w", err)
	}
	if len(data) > maxResponse {
		return errTooLarge
	}
	data = bytes.TrimSpace(data)
	if resp.StatusCode == http.StatusNoContent || len(data) == 0 || string(data) == "null" {
		if emptyOK {
			return nil
		}
		return errInvalidReply
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return errInvalidReply
	}
	return nil
}

// apiTask is a task as TasksSphere serializes it. DueAt and PlannedAt are
// "2006-01-02 15:04:05" without zone.
type apiTask struct {
	ID             int     `json:"id"`
	Title          string  `json:"title"`
	Description    *string `json:"description"`
	DueAt          *string `json:"due_at"`
	RecurrenceRule any     `json:"recurrence_rule"`
	// AssignedTo is the id of the user responsible for the task (the API gives
	// the id only, not the name or e-mail of anybody else).
	AssignedTo *int `json:"assigned_to"`
}

// apiUser is the owner of the token as api/profile answers.
type apiUser struct {
	ID        int     `json:"id"`
	Name      string  `json:"name"`
	FirstName *string `json:"first_name"`
	LastName  *string `json:"last_name"`
	Email     string  `json:"email"`
}

// displayName is the full name, else the name the API gives.
func (u apiUser) displayName() string {
	full := strings.TrimSpace(strings.TrimSpace(str(u.FirstName)) + " " + strings.TrimSpace(str(u.LastName)))
	if full != "" {
		return full
	}
	return strings.TrimSpace(u.Name)
}

// recurring: the rule is set (null, empty string or empty object mean none).
func (t apiTask) recurring() bool {
	switch v := t.RecurrenceRule.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(v) != ""
	case map[string]any:
		return len(v) > 0
	}
	return true
}

type apiTaskList struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
	Type  string `json:"type"`
}

type apiChecklistItem struct {
	ID          int     `json:"id"`
	Title       string  `json:"title"`
	Note        *string `json:"note"`
	IsCompleted bool    `json:"is_completed"`
}

type apiChecklist struct {
	apiTaskList
	Items []apiChecklistItem `json:"items"`
}

// apiCompletion is an entry of api/tasks/completed.
type apiCompletion struct {
	PlannedAt   *string  `json:"planned_at"`
	CompletedAt string   `json:"completed_at"`
	Task        *apiTask `json:"task"`
}

// apiOccurrence is an entry of api/tasks/occurrences.
type apiOccurrence struct {
	PlannedAt   *string  `json:"planned_at"`
	IsCompleted bool     `json:"is_completed"`
	Task        *apiTask `json:"task"`
}

// profile checks the token and remembers whose it is (owner).
func (c *client) profile(ctx context.Context) error {
	var u apiUser
	if err := c.do(ctx, http.MethodGet, "api/profile", nil, nil, &u, false); err != nil {
		return err
	}
	if u.ID > 0 {
		c.mu.Lock()
		c.me = &u
		c.mu.Unlock()
	}
	return nil
}

// owner returns the owner of the token as the last profile call saw them
// (nil if unknown).
func (c *client) owner() *apiUser {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.me
}

func (c *client) taskLists(ctx context.Context) ([]apiTaskList, error) {
	var out []apiTaskList
	err := c.do(ctx, http.MethodGet, "api/task-lists", nil, nil, &out, false)
	return out, err
}

func (c *client) checklist(ctx context.Context, id int) (apiChecklist, error) {
	var out apiChecklist
	err := c.do(ctx, http.MethodGet, "api/task-lists/"+strconv.Itoa(id), nil, nil, &out, false)
	return out, err
}

// tasks returns the open tasks.
func (c *client) tasks(ctx context.Context) ([]apiTask, error) {
	var out []apiTask
	err := c.do(ctx, http.MethodGet, "api/tasks", nil, nil, &out, false)
	return out, err
}

// completed returns the latest completions: the server answers at most 10.
func (c *client) completed(ctx context.Context) ([]apiCompletion, error) {
	var out []apiCompletion
	err := c.do(ctx, http.MethodGet, "api/tasks/completed", nil, nil, &out, false)
	return out, err
}

// occurrences returns the occurrences in [start, end), recurrences resolved.
func (c *client) occurrences(ctx context.Context, start, end time.Time) ([]apiOccurrence, error) {
	q := url.Values{"start": {start.Format(apiTime)}, "end": {end.Format(apiTime)}}
	var out []apiOccurrence
	err := c.do(ctx, http.MethodGet, "api/tasks/occurrences", q, nil, &out, false)
	return out, err
}

// createItem returns the new item; the zero item if the answer has none.
func (c *client) createItem(ctx context.Context, listID int, fields map[string]any) (apiChecklistItem, error) {
	var out apiChecklistItem
	err := c.do(ctx, http.MethodPost, "api/task-lists/"+strconv.Itoa(listID)+"/items", nil, fields, &out, true)
	return out, err
}

func (c *client) updateItem(ctx context.Context, listID, itemID int, fields map[string]any) error {
	return c.do(ctx, http.MethodPut, "api/task-lists/"+strconv.Itoa(listID)+"/items/"+strconv.Itoa(itemID), nil, fields, nil, true)
}

func (c *client) deleteItem(ctx context.Context, listID, itemID int) error {
	return c.do(ctx, http.MethodDelete, "api/task-lists/"+strconv.Itoa(listID)+"/items/"+strconv.Itoa(itemID), nil, nil, nil, true)
}

func (c *client) createTask(ctx context.Context, fields map[string]any) (apiTask, error) {
	var out apiTask
	err := c.do(ctx, http.MethodPost, "api/tasks", nil, fields, &out, false)
	return out, err
}

func (c *client) updateTask(ctx context.Context, id int, fields map[string]any) error {
	return c.do(ctx, http.MethodPut, "api/tasks/"+strconv.Itoa(id), nil, fields, nil, true)
}

func (c *client) deleteTask(ctx context.Context, id int) error {
	return c.do(ctx, http.MethodDelete, "api/tasks/"+strconv.Itoa(id), nil, nil, nil, true)
}

// completeTask completes (or with undo reopens) the occurrence planned at
// plannedAt ("" for a task without due date: JSON null).
func (c *client) completeTask(ctx context.Context, id int, plannedAt string, undo bool) error {
	op := "complete"
	if undo {
		op = "uncomplete"
	}
	var planned any
	if plannedAt != "" {
		planned = plannedAt
	}
	return c.do(ctx, http.MethodPost, "api/tasks/"+strconv.Itoa(id)+"/"+op, nil, map[string]any{"planned_at": planned}, nil, true)
}
