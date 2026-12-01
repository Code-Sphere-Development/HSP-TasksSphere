// Command plugin-taskssphere brings a TasksSphere instance into HomeSphere:
// to-do lists and a calendar (provides: [tasks, calendar]) and a device with
// three counters (see plugin/plugin.yaml).
package main

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// sink is what the handler reports to (the SDK client).
type sink interface {
	UpsertDevice(pluginsdk.Device) error
	StateWithReason(extCapID string, avail pluginsdk.Availability, reason string, reported any) error
	ProviderChanged(kind string, ids ...string) error
	Logf(level, format string, args ...any)
}

type handler struct {
	mu         sync.Mutex
	out        sink
	ctx        context.Context
	cfg        config
	configured bool
	cl         *client
	sess       *session
	stop       context.CancelFunc // of the polling loop
	refresh    chan struct{}      // asks the loop to poll now
	locale     string             // system language from Welcome ("" means German)
	health     health
	idem       idempotency

	// Seams (zero values select the real ones).
	loc       *time.Location // zone of the core's wall clock instead of time.Local
	pollEvery time.Duration  // instead of poll_minutes
	manual    bool           // no polling loop: tests call round themselves
	now       func() time.Time
}

func main() { pluginsdk.Run("taskssphere", &handler{}) }

// zone is the time zone TasksSphere's wall-clock times are read in. The
// plugin protocol does not hand the core's zone over; the plugin process
// runs on the same host, so time.Local (the TZ environment variable, else
// the system zone) is the core's zone.
func (h *handler) zone() *time.Location {
	if h.loc != nil {
		return h.loc
	}
	return time.Local
}

func (h *handler) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

func (h *handler) Start(ctx context.Context, c *pluginsdk.Client, raw json.RawMessage) error {
	h.mu.Lock()
	h.locale = c.Locale()
	h.mu.Unlock()
	return h.start(ctx, c, raw)
}

// start returns at once: the token is checked and the first poll happens in
// the background, so the plugin is Ready even while TasksSphere is
// unreachable. Without a valid configuration nothing is called.
func (h *handler) start(ctx context.Context, out sink, raw json.RawMessage) error {
	h.mu.Lock()
	h.out, h.ctx = out, ctx
	h.mu.Unlock()
	cfg, err := parseConfig(raw)
	if err != nil {
		out.Logf("warn", "TasksSphere plugin not configured: %v", err)
		return nil
	}
	h.begin(cfg)
	return nil
}

// begin (re)starts polling with a new client.
func (h *handler) begin(cfg config) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stop != nil {
		h.stop()
	}
	h.cfg, h.configured = cfg, true
	h.health.reset()
	h.cl = newClient(cfg.BaseURL, cfg.Token)
	h.sess = newSession(h.cl, h.out, h.locale)
	h.sess.report = h.report
	if err := h.out.UpsertDevice(h.sess.device()); err != nil {
		h.out.Logf("warn", "reporting the device failed: %v", err)
	}
	h.refresh = make(chan struct{}, 1)
	if h.manual {
		return
	}
	rctx, cancel := context.WithCancel(h.ctx)
	h.stop = cancel
	every := h.pollEvery
	if every == 0 {
		every = cfg.pollEvery()
	}
	go h.run(rctx, h.sess, h.refresh, every)
}

// unconfigure stops polling; the counters become unavailable.
func (h *handler) unconfigure() {
	h.mu.Lock()
	if h.stop != nil {
		h.stop()
		h.stop = nil
	}
	s := h.sess
	h.cl, h.sess, h.configured = nil, nil, false
	h.health.reset()
	h.mu.Unlock()
	if s != nil {
		s.markUnavailable("not_configured")
	}
}

// ConfigChanged applies a new configuration: polling restarts with a new
// client (and so a new token).
func (h *handler) ConfigChanged(_ context.Context, raw json.RawMessage) error {
	cfg, err := parseConfig(raw)
	if err != nil {
		h.unconfigure()
		return err
	}
	h.mu.Lock()
	same := h.configured && h.cfg == cfg
	h.mu.Unlock()
	if !same {
		h.begin(cfg)
	}
	return nil
}

func (h *handler) Command(_ context.Context, extCapID, _ string, _ map[string]any) error {
	return pluginsdk.Errorf("invalid_args", "capability %q takes no commands", extCapID)
}

func (h *handler) Snapshot(context.Context, string) ([]byte, string, error) {
	return nil, "", pluginsdk.Errorf("unsupported", "the TasksSphere plugin has no snapshots")
}
