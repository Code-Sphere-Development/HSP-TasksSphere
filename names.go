package main

import "strings"

// defaultLocale is used when the core sends no or an unknown language.
const defaultLocale = "de"

// normalizeLocale reduces the system language sent by the core ("de", "en",
// perhaps "de-DE") to a supported one; anything else becomes "de".
func normalizeLocale(locale string) string {
	l := strings.ToLower(strings.TrimSpace(locale))
	if i := strings.IndexAny(l, "-_"); i > 0 {
		l = l[:i]
	}
	if l == "de" || l == "en" {
		return l
	}
	return defaultLocale
}

var textDE = map[string]string{
	"list_tasks": "Aufgaben", "calendar": "Termine",
	"overdue": "Überfällig", "due_today": "Heute fällig", "completed_today": "Heute erledigt",
}

var textEN = map[string]string{
	"list_tasks": "Tasks", "calendar": "Appointments",
	"overdue": "Overdue", "due_today": "Due today", "completed_today": "Completed today",
}

// text returns the name with the given key in the locale (normalized here).
func text(locale, key string) string {
	if normalizeLocale(locale) == "en" {
		return textEN[key]
	}
	return textDE[key]
}
