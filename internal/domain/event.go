package domain

import (
	"fmt"
	"time"
)

type Message struct {
	GroupJID string `json:"group_jid,omitempty"`
	ID       string `json:"id"`
	At       string `json:"at"`
	Sender   string `json:"sender"`
	Text     string `json:"text"`
}
type Event struct {
	GroupJID string `json:"group_jid,omitempty"`
	Key      string `json:"key"`
	Title    string `json:"title"`
	Date     string `json:"date"`
	Action   string `json:"action"`
	Status   string `json:"status"`
	Source   string `json:"source"`
	Urgent   bool   `json:"urgent"`
}
type Analysis struct {
	Events []Event `json:"events"`
}

func ShouldAlert(ev Event, now time.Time, loc *time.Location) bool {
	return ShouldAlertWithin(ev, now, loc, 14)
}

func ShouldAlertWithin(ev Event, now time.Time, loc *time.Location, days int) bool {
	if ev.Urgent || ev.Status == "cancelled" {
		return true
	}
	if ev.Date == "" {
		return false
	}
	d, e := time.ParseInLocation("2006-01-02", ev.Date, loc)
	if e != nil {
		return false
	}
	now = now.In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	return !d.Before(today) && !d.After(today.AddDate(0, 0, days))
}

func (e Event) Validate(loc *time.Location) error {
	if e.Key == "" || e.Title == "" {
		return fmt.Errorf("event is missing a key or title")
	}
	if e.Status != "confirmed" && e.Status != "uncertain" && e.Status != "cancelled" {
		return fmt.Errorf("invalid event status")
	}
	if e.Date != "" {
		if _, err := time.ParseInLocation("2006-01-02", e.Date, loc); err != nil {
			return fmt.Errorf("invalid event date in analysis")
		}
	}
	return nil
}

type Notification struct {
	ID, Body string
	EventKey string `json:"event_key,omitempty"`
}
type AnalysisInput struct {
	Timezone    string    `json:"timezone,omitempty"`
	Now         string    `json:"now"`
	Previous    []Message `json:"previous"`
	NewMessages []Message `json:"new_messages"`
	KnownEvents []Event   `json:"known_events"`
}
