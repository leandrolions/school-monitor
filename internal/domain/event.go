package domain

import (
	"fmt"
	"time"
)

type Message struct {
	ID     string `json:"id"`
	At     string `json:"at"`
	Sender string `json:"sender"`
	Text   string `json:"text"`
}
type Event struct {
	Key    string `json:"key"`
	Title  string `json:"title"`
	Date   string `json:"date"`
	Action string `json:"action"`
	Status string `json:"status"`
	Source string `json:"source"`
	Urgent bool   `json:"urgent"`
}
type Analysis struct {
	Events []Event `json:"events"`
}

func ShouldAlert(ev Event, now time.Time, loc *time.Location) bool {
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
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	return !d.Before(today) && !d.After(today.AddDate(0, 0, 14))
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

type Notification struct{ ID, Body string }
type AnalysisInput struct {
	Now         string    `json:"now"`
	Previous    []Message `json:"previous"`
	NewMessages []Message `json:"new_messages"`
	KnownEvents []Event   `json:"known_events"`
}
