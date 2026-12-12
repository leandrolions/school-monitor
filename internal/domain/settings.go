package domain

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

type Settings struct {
	MonitorAllGroups   bool   `json:"monitor_all_groups"`
	Revision           int64  `json:"revision"`
	GroupDisplayName   string `json:"group_display_name"`
	AlertWindowDays    int    `json:"alert_window_days"`
	SummaryTime        string `json:"summary_time"`
	Timezone           string `json:"timezone"`
	AnalysisEnabled    bool   `json:"analysis_enabled"`
	EventAlertsEnabled bool   `json:"event_alerts_enabled"`
	SummaryEnabled     bool   `json:"summary_enabled"`
	DeliveryEnabled    bool   `json:"delivery_enabled"`
}

func ValidGroupJID(jid string) bool {
	user, server, ok := strings.Cut(jid, "@")
	return ok && user != "" && !strings.ContainsAny(user, " /\t\r\n") && server == "g.us"
}
func DefaultSettings(name, timezone string) Settings {
	return Settings{Revision: 1, GroupDisplayName: name, Timezone: timezone, AlertWindowDays: 14, SummaryTime: "21:00", AnalysisEnabled: true, EventAlertsEnabled: true, SummaryEnabled: true, DeliveryEnabled: true}
}

func (s Settings) Validate() error {
	if strings.TrimSpace(s.GroupDisplayName) == "" || utf8.RuneCountInString(s.GroupDisplayName) > 100 {
		return fmt.Errorf("group display name must contain 1 to 100 characters")
	}
	if s.AlertWindowDays < 1 || s.AlertWindowDays > 90 {
		return fmt.Errorf("alert window must be between 1 and 90 days")
	}
	if parsed, err := time.Parse("15:04", s.SummaryTime); err != nil || len(s.SummaryTime) != 5 || parsed.Format("15:04") != s.SummaryTime {
		return fmt.Errorf("summary time must use HH:MM format")
	}
	if s.Timezone == "" || s.Timezone == "Local" {
		return fmt.Errorf("timezone must be an explicit IANA timezone")
	}
	if _, err := time.LoadLocation(s.Timezone); err != nil {
		return fmt.Errorf("invalid timezone")
	}
	return nil
}

func (s Settings) Location() *time.Location {
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return time.UTC
	}
	return loc
}

type AnalysisDecision struct {
	Event   Event  `json:"event"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason"`
}

type AnalysisRecord struct {
	ID               int64              `json:"id"`
	StartedAt        string             `json:"started_at"`
	FinishedAt       string             `json:"finished_at,omitempty"`
	State            string             `json:"state"`
	Error            string             `json:"error,omitempty"`
	Model            string             `json:"model"`
	Prompt           string             `json:"prompt"`
	PromptVersion    string             `json:"prompt_version"`
	SettingsRevision int64              `json:"settings_revision"`
	Input            AnalysisInput      `json:"input"`
	Decisions        []AnalysisDecision `json:"decisions"`
}
