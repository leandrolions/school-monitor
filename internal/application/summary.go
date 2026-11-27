package application

import (
	"context"
	"fmt"
	"strings"
	"time"

	"school-monitor/internal/domain"
)

func (a *Monitor) Summary(ctx context.Context, now time.Time) error {
	if now.Hour() < 21 {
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
	known, err := a.repo.Known(ctx)
	if err != nil {
		return err
	}
	count, err := a.repo.MessageCount(ctx, day)
	if err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "📋 RESUMO ESCOLAR — %s\nGrupo: %s\nMensagens recebidas hoje: %d\n\nPróximos 14 dias / pendências:\n", now.Format("02/01/2006"), a.groupName, count)
	n := 0
	for _, ev := range known {
		if domain.ShouldAlert(ev, now, a.loc) {
			if ev.Date != "" {
				d, _ := time.ParseInLocation("2006-01-02", ev.Date, a.loc)
				today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, a.loc)
				if d.Before(today) || d.After(today.AddDate(0, 0, 14)) {
					continue
				}
			}
			n++
			fmt.Fprintf(&b, "\n• %s — %s [%s]\n%s\n%s\n", ev.Date, ev.Title, ev.Status, ev.Action, ev.Source)
		}
	}
	if n == 0 {
		b.WriteString("Nenhum compromisso identificado na janela.\n")
	}
	b.WriteString("\nFotos, PDFs e áudios não são interpretados; consulte o grupo para esses conteúdos.")
	return a.repo.CommitSummary(ctx, day, domain.Notification{ID: "summary-" + day, Body: b.String()})
}
