package report

import (
	"context"
	"fmt"
	"strings"

	"github.com/grok345/new-api-logs-checker/internal/query"
	"github.com/grok345/new-api-logs-checker/internal/settings"
	"github.com/grok345/new-api-logs-checker/internal/snapshot"
	"github.com/grok345/new-api-logs-checker/internal/store"
	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

// snapshotLogID keeps snapshot deliveries apart from email reports in report_log.
func snapshotLogID(id string) string { return "tg:" + id }

func (s *Scheduler) snapshotTree(ctx context.Context, sn settings.Snapshot) (*query.TreeResult, snapshot.Options, error) {
	cfg := s.d.Settings()
	tree, err := s.d.Engine.Tree(ctx, sn.Range, sn.Groups, true, query.TreeOptions{Mode: query.ModeModel, Idle: query.IdleNone})
	return tree, snapshot.Options{
		Name: sn.Name, Highlight: cfg.Metrics.Highlight, SmallTok: cfg.Metrics.SmallTokThreshold,
		MaxModels: sn.MaxModels, HideGroups: sn.HideGroups, Now: s.d.Now(),
	}, err
}

// RenderSnapshot draws snapshot sn (by-model view, no channel names or costs).
func (s *Scheduler) RenderSnapshot(ctx context.Context, sn settings.Snapshot) (*snapshot.Result, error) {
	tree, o, err := s.snapshotTree(ctx, sn)
	if err != nil {
		return nil, err
	}
	return snapshot.Render(tree, o)
}

// RenderSnapshotText formats snapshot sn as a Telegram HTML message.
func (s *Scheduler) RenderSnapshotText(ctx context.Context, sn settings.Snapshot) (string, error) {
	tree, o, err := s.snapshotTree(ctx, sn)
	if err != nil {
		return "", err
	}
	return snapshot.RenderText(tree, o), nil
}

// SendSnapshotNow sends snapshot id immediately (manual trigger from the UI).
func (s *Scheduler) SendSnapshotNow(ctx context.Context, id string) error {
	for _, sn := range s.d.Settings().Snapshots {
		if sn.ID == id {
			return s.sendSnapshot(ctx, sn, "manual "+s.d.Now().In(timeutil.Loc).Format("2006-01-02 15:04:05"))
		}
	}
	return fmt.Errorf("截图任务不存在: %s", id)
}

func (s *Scheduler) sendSnapshot(ctx context.Context, sn settings.Snapshot, slot string) error {
	var err error
	pages := 0
	if sn.Format == settings.SnapshotText {
		var text string
		if text, err = s.RenderSnapshotText(ctx, sn); err == nil {
			if s.d.SendText == nil {
				err = fmt.Errorf("Telegram 未配置")
			} else {
				err = s.d.SendText(sn.ChatIDs, text)
			}
		}
	} else {
		var res *snapshot.Result
		if res, err = s.RenderSnapshot(ctx, sn); err == nil {
			pages = len(res.Pages)
			if s.d.SendPhotos == nil {
				err = fmt.Errorf("Telegram 未配置")
			} else {
				err = s.d.SendPhotos(sn.ChatIDs, res.Pages, res.Caption)
			}
		}
	}
	to := "Telegram（告警 Chat）"
	if len(sn.ChatIDs) > 0 {
		to = "Telegram " + strings.Join(sn.ChatIDs, ",")
	}
	l := store.ReportLog{Ts: s.d.Now().Unix(), ReportID: snapshotLogID(sn.ID), Name: sn.Name, Slot: slot, OK: err == nil, Recipients: to}
	if err != nil {
		l.Error = err.Error()
		s.d.Log.Warn("snapshot delivery failed", "snapshot", sn.Name, "err", err)
	} else {
		s.d.Log.Info("snapshot sent", "snapshot", sn.Name, "slot", slot, "format", sn.Format, "pages", pages)
	}
	_ = s.d.Store.AddReportLog(ctx, l)
	return err
}
