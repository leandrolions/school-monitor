package application

import (
	"context"
	"fmt"
	"strings"
	"time"

	"school-monitor/internal/domain"
)

func (a *Monitor) Summary(ctx context.Context, now time.Time) error {
	now = now.In(a.loc)
	if !a.settings.SummaryEnabled || now.Format("15:04") < a.settings.SummaryTime {
		return nil
	}
	day := now.Format("2006-01-02")
	last, err := a.repo.SummaryDay(ctx)
	if err != nil {
		return err
	}
	if last == day {
		return nil
	}
	if reader, ok := a.repo.(interface {
		SummaryExists(context.Context, string) (bool, error)
	}); ok {
		exists, e := reader.SummaryExists(ctx, day)
		if e != nil {
			return e
		}
		if exists {
			return nil
		}
	}
	body, err := SummaryBody(ctx, a.repo, a.settings, now)
	if err != nil {
		return err
	}
	if err = a.repo.CommitSummary(ctx, day, domain.Notification{ID: "summary-" + day, Body: body}); err != nil {
		return err
	}
	return nil
}

func summaryEligible(ev domain.Event, now time.Time, s domain.Settings) bool {
	loc := s.Location()
	now = now.In(loc)
	if ev.Date == "" {
		return true
	}
	if !domain.ShouldAlertWithin(ev, now, loc, s.AlertWindowDays) {
		return false
	}
	d, err := time.ParseInLocation("2006-01-02", ev.Date, loc)
	if err != nil {
		return false
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	return !d.Before(today) && !d.After(today.AddDate(0, 0, s.AlertWindowDays))
}

func SummaryBody(ctx context.Context, repo Repository, s domain.Settings, now time.Time) (string, error) {
	now = now.In(s.Location())
	day := now.Format("2006-01-02")
	known, err := repo.Known(ctx)
	if err != nil {
		return "", err
	}
	var count int
	if counter, ok := repo.(interface {
		MessageCountBetween(context.Context, time.Time, time.Time) (int, error)
	}); ok {
		start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, s.Location())
		count, err = counter.MessageCountBetween(ctx, start, start.AddDate(0, 0, 1))
	} else {
		count, err = repo.MessageCount(ctx, day)
	}
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "📋 RESUMO ESCOLAR — %s\nAtividade total do monitor\nMensagens recebidas hoje: %d\n\nPróximos %d dias / pendências:\n", now.Format("02/01/2006"), count, s.AlertWindowDays)
	n := 0
	for _, ev := range known {
		if summaryEligible(ev, now, s) {
			n++
			fmt.Fprintf(&b, "\n• %s — %s\n%s\n", ev.Date, ev.Title, ev.Action)
			if s.MonitorAllGroups {
				label, err := repo.GroupLabel(ctx, ev.GroupJID)
				if err != nil {
					return "", err
				}
				fmt.Fprintf(&b, "Grupo: %s\n", label)
			} else if ev.GroupJID != "" {
				fmt.Fprintf(&b, "Grupo: %s\n", ev.GroupJID)
			} else {
				b.WriteString("Grupo de origem desconhecido\n")
			}
		}
	}
	if n == 0 {
		b.WriteString("Nenhum compromisso identificado na janela.\n")
	}
	b.WriteString("\nFotos, PDFs e áudios não são interpretados; consulte o grupo para esses conteúdos.")
	return b.String(), nil
}
