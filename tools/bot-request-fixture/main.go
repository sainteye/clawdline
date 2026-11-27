// bot-request-fixture installs acceptance data into two dedicated dev Bots.
package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	br "github.com/sainteye/clawdline/internal/domain/botrequest"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

const (
	fixturePrefix       = "held-card-fixture-"
	fixtureStateDirName = "clawdline-next-fixture"
	holderName          = "【驗收測試】交辦卡主要持有者"
	otherName           = "【驗收測試】交辦卡另一位持有者"
)

type fixtureTarget struct {
	machine, holder, other, project string
}

func (f fixtureTarget) prefix() string {
	key, _ := json.Marshal([]string{f.machine, f.holder, f.other})
	return fmt.Sprintf("%s%x-", fixturePrefix, sha256.Sum256(key))
}

type sample struct {
	slug, title, description string
	other                    bool
}

var samples = []sample{
	{slug: "work-failed", title: "最近一次派工失敗（work_failed）", description: "交接回合正常結束，之後最近一次派工失敗。"},
	{slug: "turn-unsettled", title: "交接回合未正常結束（turn_unsettled）", description: "交接喚醒的回合失敗，期間沒有派工。"},
	{slug: "turn-and-work", title: "交接回合與派工都失敗（turn_and_work）", description: "交接喚醒的回合被重啟中斷，同一回合派出的工作失敗。"},
	{slug: "holder-running", title: "對照組：持有者回合執行中", description: "切換至執行中情境時，即使有派工失敗紀錄，持有者整組卡也會暫停判定停住。"},
	{slug: "work-running", title: "對照組：這張卡仍有派工執行中", description: "最近一次派工失敗，但另一個派工仍在執行。"},
	{slug: "waiting-person", title: "對照組：等待你回覆", description: "卡片等待回覆，即使有派工失敗紀錄，也會計入「等你」。"},
	{slug: "restart-queue", title: "對照組：排隊等待中斷回合放行", description: "排隊的交接回合要等你送出訊息才會放行。這張卡沒有失敗證據，其他有失敗證據的卡仍會顯示停住。"},
	{slug: "other-holder", title: "對照組：由另一位測試 Bot 持有", description: "這張交辦卡只會出現在另一位測試 Bot 的持有清單。", other: true},
}

func main() {
	var target fixtureTarget
	flag.StringVar(&target.machine, "machine", "", "Bot source machine ID")
	flag.StringVar(&target.holder, "holder", "", "ID of "+holderName)
	flag.StringVar(&target.other, "other", "", "ID of "+otherName)
	stateDir := flag.String("state-dir", "", "absolute CLAWDLINE_NEXT_DIR of the isolated test source")
	running := flag.Bool("running-holder", false, "seed the running-holder control")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "Usage: go run ./tools/bot-request-fixture [flags] seed|clear")
		flag.PrintDefaults()
	}
	flag.Parse()
	mode := flag.Arg(0)
	if flag.NArg() != 1 || mode != "seed" && mode != "clear" || *running && mode != "seed" ||
		!filepath.IsAbs(*stateDir) || target.machine == "" || target.holder == "" || target.other == "" || target.holder == target.other {
		flag.Usage()
		os.Exit(2)
	}
	if err := runFixture(context.Background(), *stateDir, target, mode == "seed", *running); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("%s OK (%s)\n", mode, target.prefix())
}

func runFixture(ctx context.Context, stateDir string, f fixtureTarget, seed, running bool) error {
	stateDir, err := filepath.EvalSymlinks(stateDir)
	if err != nil {
		return err
	}
	if filepath.Base(stateDir) != fixtureStateDirName {
		return fmt.Errorf("state directory must resolve to an isolated test directory named %q", fixtureStateDirName)
	}
	path := filepath.Join(stateDir, store.DBFile)
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("dev database must be a regular file")
	}
	// Match the daemon's immediate SQLite writer without creating the database
	// or running any unrelated migrations.
	location := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=rw&_txlock=immediate&_pragma=busy_timeout(1000)&_pragma=foreign_keys(1)"}
	db, err := sql.Open("sqlite", location.String())
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRowContext(ctx, "SELECT version FROM project_assistant_schema WHERE id=1").Scan(&version); err != nil {
		return err
	}
	if version != pa.SchemaVersion {
		return fmt.Errorf("Bot schema %d, expected %d; use the matching dev checkout", version, pa.SchemaVersion)
	}
	holder, err := fixtureBot(ctx, tx, f.machine, f.holder, holderName)
	if err != nil {
		return err
	}
	other, err := fixtureBot(ctx, tx, f.machine, f.other, otherName)
	if err != nil {
		return err
	}
	if holder.Project != other.Project || holder.Project.ProjectID == "" {
		return errors.New("the two dedicated test Bots must belong to the same Project")
	}
	f.project = holder.Project.ProjectID
	if err = clearFixture(ctx, tx, f); err != nil {
		return err
	}
	if seed {
		if err = seedFixture(ctx, tx, f, holder, other, running); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func fixtureBot(ctx context.Context, tx *sql.Tx, machine, id, name string) (pa.Bot, error) {
	var raw []byte
	var bot pa.Bot
	err := tx.QueryRowContext(ctx, "SELECT json_extract(CAST(data AS TEXT), '$.Bot') FROM project_assistant_bots WHERE machine=? AND bot=?", machine, id).Scan(&raw)
	if err != nil {
		return bot, fmt.Errorf("read dedicated test Bot %q: %w", id, err)
	}
	if err = json.Unmarshal(raw, &bot); err != nil {
		return bot, err
	}
	if bot.Key != (pa.BotKey{MachineID: machine, BotID: id}) || bot.Name != name || bot.ConversationID == "" {
		return bot, fmt.Errorf("Bot %q must be the dedicated test Bot named %q", id, name)
	}
	return bot, nil
}

func clearFixture(ctx context.Context, tx *sql.Tx, f fixtureTarget) error {
	prefix := f.prefix()
	for _, sample := range samples {
		id := prefix + sample.slug
		creator := f.holder
		if sample.other {
			creator = f.other
		}
		var owned bool
		err := tx.QueryRowContext(ctx, `SELECT project_id=? AND created_by=? AND coalesce(json_extract(authorities, '$[0].message_id')=?,0)
			FROM bot_request_cards WHERE id=?`, f.project, creator, id+"-origin", id).Scan(&owned)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if !owned {
			return fmt.Errorf("refusing to replace or clear card %q without its fixture ownership marker", id)
		}
		// Checklist, events and verdicts have foreign keys with ON DELETE CASCADE.
		if _, err = tx.ExecContext(ctx, "DELETE FROM bot_request_cards WHERE id=?", id); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM bot_request_receipts WHERE card_id=?", id); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM outbox WHERE kind IN (?,?,?) AND json_extract(CAST(payload AS TEXT), '$.card_id')=?`,
			store.EffectBotRequestDone, store.EffectBotRequestDoneNotice, store.EffectBotRequestHandoff, id); err != nil {
			return err
		}
	}
	// Preserve turns and receipts created by real interactions in the test chat.
	if _, err := tx.ExecContext(ctx, `DELETE FROM project_assistant_bot_facts
		WHERE machine=? AND bot=? AND collection IN ('Messages','Turns','WorkLinks') AND substr(member,1,?)=?`,
		f.machine, f.holder, len(prefix), prefix); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM project_assistant_receipts
		WHERE machine=? AND bot=? AND operation=? AND substr(receipt_id,1,?)=?`,
		f.machine, f.holder, pa.SendOperation, len(prefix), prefix)
	return err
}

func seedFixture(ctx context.Context, tx *sql.Tx, f fixtureTarget, holder, other pa.Bot, running bool) error {
	at := time.Now().UTC().Truncate(time.Millisecond)
	prefix := f.prefix()
	for i, sample := range samples {
		bot := holder
		if sample.other {
			bot = other
		}
		if err := insertCard(ctx, tx, prefix+sample.slug, sample, bot, at.Add(-time.Duration(i)*time.Millisecond)); err != nil {
			return err
		}
	}

	fence := pa.Fence{Key: holder.Key, Project: holder.Project, ConversationID: holder.ConversationID}
	var seq int64
	if err := tx.QueryRowContext(ctx, `SELECT json_extract(CAST(data AS TEXT), '$.Conversation.last_message_seq')
		FROM project_assistant_bots WHERE machine=? AND bot=?`, f.machine, f.holder).Scan(&seq); err != nil {
		return err
	}
	interrupted := &pa.Failure{Code: pa.ExecutionEffectUnknown, Field: app.RestartField}
	for i, turn := range []struct {
		card    string
		state   pa.TurnState
		failure *pa.Failure
	}{
		{card: "work-failed", state: pa.TurnSucceeded},
		{card: "turn-unsettled", state: pa.TurnFailed},
		{card: "turn-and-work", state: pa.TurnUnknown, failure: interrupted},
		{card: "restart-queue", state: pa.TurnQueued},
	} {
		id := prefix + turn.card
		notice := pa.BotRequestHandoffKey(id, 1)
		fact := pa.Turn{ID: id + "-turn", Fence: fence, Origin: pa.HostNoticeOrigin, State: turn.state, Failure: turn.failure, IdempotencyKey: notice}
		seq++
		if err := insertTurn(ctx, tx, fact, seq, int64(i), at); err != nil {
			return err
		}
		receipt := pa.Receipt{ID: id + "-receipt", State: pa.EffectAccepted, ResourceID: fact.ID,
			Command: pa.Command{Key: holder.Key, Operation: pa.SendOperation, IdempotencyKey: notice}}
		raw, err := json.Marshal(receipt)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO project_assistant_receipts(machine,bot,operation,command_key,receipt_id,data)
			VALUES(?,?,?,?,?,?)`, f.machine, f.holder, pa.SendOperation, notice, receipt.ID, raw); err != nil {
			return err
		}
	}
	if running {
		id := prefix + "holder-running-turn"
		turn := pa.Turn{ID: id, Fence: fence, Origin: pa.HostNoticeOrigin, State: pa.TurnRunning, StartedAt: &at}
		seq++
		if err := insertTurn(ctx, tx, turn, seq, 4, at); err != nil {
			return err
		}
	}
	// The chat snapshot requires a message and a valid sequence for each
	// pending turn. Advance the dedicated chat's allocator without reusing a
	// sequence on reseed, and let normal Bot writers see the new revision.
	if _, err := tx.ExecContext(ctx, `UPDATE project_assistant_bots SET version=version+1,data=CAST(json_set(CAST(data AS TEXT),
		'$.Bot.version',version+1,'$.Conversation.last_message_seq',?,'$.Conversation.version',
		json_extract(CAST(data AS TEXT),'$.Conversation.version')+1) AS BLOB) WHERE machine=? AND bot=?`, seq, f.machine, f.holder); err != nil {
		return err
	}

	type workSample struct {
		card, turn string
		state      pa.WorkState
	}
	work := []workSample{
		{"work-failed", "work-failed", pa.WorkCompleted},
		{"work-failed", "work-failed", pa.WorkFailed},
		{"turn-and-work", "turn-and-work", pa.WorkFailed},
		{"work-running", "work-failed", pa.WorkExecuting},
		{"work-running", "work-failed", pa.WorkFailed},
		{"waiting-person", "work-failed", pa.WorkFailed},
	}
	if running {
		work = append(work, workSample{"holder-running", "holder-running", pa.WorkFailed})
	}
	// The stall query compares timestamp text. Whole UTC seconds keep the
	// fixture's dispatch order when JSON would omit trailing fractional zeros.
	workAt := at.Truncate(time.Second)
	for i, item := range work {
		id := prefix + item.card + "-work-" + strconv.Itoa(i)
		stamp := workAt.Add(time.Duration(i-len(work)) * time.Second)
		link := pa.WorkLink{ID: id, TaskID: id, Fence: fence, BotRequestID: prefix + item.card,
			TurnID: prefix + item.turn + "-turn", State: item.state, Title: "驗收測試派工", StartedAt: stamp}
		if item.state != pa.WorkExecuting {
			link.FinishedAt = stamp
		}
		if err := insertFact(ctx, tx, holder.Key, "WorkLinks", id, int64(i), link); err != nil {
			return err
		}
	}
	return nil
}

func insertCard(ctx context.Context, tx *sql.Tx, id string, sample sample, bot pa.Bot, at time.Time) error {
	authority := br.Authority{Bot: bot.Key.BotID, ConversationID: bot.ConversationID, TurnID: id + "-origin-turn", MessageID: id + "-origin"}
	card, err := br.NewCard(id, bot.Project.ProjectID, "", bot.Key.BotID, authority, br.CreateInput{
		Title: "【驗收測試】" + sample.title, Description: sample.description,
		Checklist: []string{"準備驗收資料", "檢查交辦卡顯示", "記錄操作結果"},
	}, at)
	if err != nil {
		return err
	}
	actor := br.Actor{Bot: bot.Key.BotID}
	if sample.slug == "work-failed" {
		if _, err := card.Check(actor, []br.Mark{{Label: card.Checklist[0].Label, State: br.EntryDone}}, at); err != nil {
			return err
		}
	}
	if sample.slug == "waiting-person" {
		if _, err := card.SetWaiting(actor, id+"-question"); err != nil {
			return err
		}
	}
	authorities, err := json.Marshal(card.Authorities)
	if err != nil {
		return err
	}
	chain, err := json.Marshal(card.Chain)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO bot_request_cards
		(id,project_id,project_path,kind,title,description,authorities,created_by,baton_role,baton_bot,chain,state,waiting,cycle,version,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, card.ID, card.ProjectID, card.ProjectPath, card.Kind, card.Title,
		card.Description, string(authorities), card.CreatedBy, card.Baton.Role, card.Baton.Bot, string(chain),
		card.State, card.Waiting, card.Cycle, card.Version, at.UnixMilli(), at.UnixMilli()); err != nil {
		return err
	}
	for i, entry := range card.Checklist {
		var reportedAt int64
		if !entry.ReportedAt.IsZero() {
			reportedAt = entry.ReportedAt.UnixMilli()
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO bot_request_checklist
			(card_id,key,label,state,note,reported_by,reported_at,position) VALUES(?,?,?,?,?,?,?,?)`,
			card.ID, entry.Key, entry.Label, entry.State, entry.Note, entry.ReportedBy, reportedAt, i); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO bot_request_events (card_id,kind,actor,detail,version,at) VALUES(?,?,?,?,?,?)`,
		card.ID, br.EventCreated, actor.Name(), "", card.Version, at.UnixMilli())
	return err
}

func insertTurn(ctx context.Context, tx *sql.Tx, turn pa.Turn, seq, order int64, at time.Time) error {
	turn.MessageID = turn.ID + "-notice"
	if err := insertFact(ctx, tx, turn.Fence.Key, "Turns", turn.ID, order, turn); err != nil {
		return err
	}
	message := pa.Message{ID: turn.MessageID, Fence: turn.Fence, Seq: seq, TurnID: turn.ID,
		Kind: pa.NoticeMessage, Text: "驗收測試的交接事件", At: at}
	return insertFact(ctx, tx, turn.Fence.Key, "Messages", message.ID, seq, message)
}

func insertFact(ctx context.Context, tx *sql.Tx, key pa.BotKey, collection, member string, order int64, fact any) error {
	raw, err := json.Marshal(fact)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO project_assistant_bot_facts(machine,bot,collection,member,ord,data) VALUES(?,?,?,?,?,?)",
		key.MachineID, key.BotID, collection, member, order, raw)
	return err
}
