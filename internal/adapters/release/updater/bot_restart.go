package updater

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
)

// BotRestartWaitSecondsLimit bounds the wait at the point of replacement.
const BotRestartWaitSecondsLimit = 15

func (e Env) openBotRestartDB() (*sql.DB, error) {
	path := filepath.Join(e.StateDir, StoreFile)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil // a first installation has no Bot state
	} else if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=ro"}
	return sql.Open("sqlite", u.String())
}

func restartReady(work []projectassistantstore.RestartTurn, err error) bool {
	return err == nil && !slices.ContainsFunc(work, func(t projectassistantstore.RestartTurn) bool { return !t.CanResume })
}

func (e Env) botRestartReady(ctx context.Context) bool {
	db, err := e.openBotRestartDB()
	if err != nil || db == nil {
		return err == nil
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, BotRestartWaitSecondsLimit*time.Second)
	defer cancel()
	return restartReady(projectassistantstore.New(db).ActiveRestartTurns(ctx))
}

// WaitForBotRestart reports whether an automatic update can proceed.
// Manual updates still report the result of the bounded wait.
func (e Env) WaitForBotRestart(ctx context.Context) bool {
	db, err := e.openBotRestartDB()
	if err != nil {
		e.reportBotRestart(nil, false, err)
	}
	if db == nil || err != nil {
		return err == nil
	}
	defer db.Close()
	read := projectassistantstore.New(db).ActiveRestartTurns
	interval := e.Poll
	if interval <= 0 {
		interval = time.Second
	}
	return e.waitForBotRestart(ctx, read, BotRestartWaitSecondsLimit*time.Second, interval)
}

func (e Env) waitForBotRestart(ctx context.Context, read func(context.Context) ([]projectassistantstore.RestartTurn, error), wait, interval time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	tick := time.NewTicker(interval)
	defer tick.Stop()
	var last []projectassistantstore.RestartTurn
	var lastErr error
	reported := false
	for {
		work, err := read(ctx)
		if restartReady(work, err) {
			if reported || len(work) > 0 {
				e.reportBotRestart(work, false, nil)
			}
			return true
		}
		if !reported {
			e.reportBotRestart(work, true, err)
			reported = true
		}
		if err == nil {
			last = work
		}
		lastErr = err
		select {
		case <-ctx.Done():
			e.reportBotRestart(last, false, lastErr)
			return false
		case <-tick.C:
		}
	}
}

func (e Env) reportBotRestart(work []projectassistantstore.RestartTurn, waiting bool, err error) {
	print := e.BotRestartReport
	if print == nil {
		print = func(line string) { fmt.Fprintln(os.Stderr, line) }
	}
	if err != nil {
		print("Bot restart readiness could not be read. / 無法確認 Bot 回合的重啟準備狀態。")
	}
	if waiting {
		print("Waiting for running Bot turns to finish or save a native session. / 正在等待 Bot 回合完成或保存原生工作階段。")
	} else if len(work) == 0 && err == nil {
		print("Bot turns are idle. / Bot 回合目前閒置。")
	}
	for _, t := range work {
		state := "restart may interrupt this turn / 重啟可能使此回合中斷"
		if t.CanResume {
			state = "native session saved for recovery / 已保存原生工作階段供接續"
		}
		print(fmt.Sprintf("%q (%q, %q) — %s", t.BotName, t.BotID, t.TurnID, state))
	}
}
