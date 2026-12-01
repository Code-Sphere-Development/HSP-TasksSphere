package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
)

// config is the plugin configuration (plugin/schema.json), with defaults
// applied.
type config struct {
	BaseURL     string
	Token       string
	PollMinutes int
}

const (
	defaultPollMinutes = 5
	minPollMinutes     = 1
	maxPollMinutes     = 120
)

// parseConfig validates the configuration. The errors never contain the
// token.
func parseConfig(raw json.RawMessage) (config, error) {
	var in struct {
		BaseURL     string `json:"base_url"`
		Token       string `json:"token"`
		PollMinutes *int   `json:"poll_minutes"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return config{}, errors.New("configuration is not a JSON object of the expected shape")
		}
	}
	c := config{BaseURL: strings.TrimRight(strings.TrimSpace(in.BaseURL), "/"),
		Token: strings.TrimSpace(in.Token), PollMinutes: defaultPollMinutes}
	if c.BaseURL == "" || c.Token == "" {
		return config{}, errors.New("configuration: base_url and token are required")
	}
	u, err := url.Parse(c.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return config{}, errors.New("configuration: base_url must be an http or https URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return config{}, errors.New("configuration: base_url must not contain credentials, a query or a fragment")
	}
	if p := in.PollMinutes; p != nil {
		if *p < minPollMinutes || *p > maxPollMinutes {
			return config{}, errors.New("configuration: poll_minutes must be between 1 and 120")
		}
		c.PollMinutes = *p
	}
	return c, nil
}

func (c config) pollEvery() time.Duration { return time.Duration(c.PollMinutes) * time.Minute }
