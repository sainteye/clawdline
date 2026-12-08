# 工作系統：看板項目、Session 待辦、Backlog、GitHub Issue

Status (2026-10-06): Work system v2 is implemented and in use for Board items.

> **2026-10-06：Work v1 的 HTTP 讀取路徑已退役。** 主控台目前使用 v2 Board；`/v1/work/board`、`/v1/work/backlog` 與 `/v1/work/items/*` 不再提供路由，Cloud 也不再攜帶前兩者。v1 資料表與儲存程式仍保留，未執行 `ResetWorkV1`。提議、決策、摘要的 `/v1/work/proposals`、`/v1/work/decisions`、`/v1/work/digests` 仍可使用。下文保留 v1 設計與歷史行為作為紀錄，現行 Board 操作請見 [`work-system-v2.md`](work-system-v2.md)。

The v2 acceptance contract is [`work-system-v2-acceptance.md`](work-system-v2-acceptance.md).

> **v2 Board: an Epic is assignable behind a plan-and-review gate (2026-09-27).** Refactor and Plan
> stay in Planning. An Epic enters `implementing` only after its owner writes a `plan` document and
> records a child's `plan_review` of the latest plan, because an Epic is large and a second reader
> checks the plan before code is written. The lifecycle, commands and refusal codes are in
> [`work-system-v2.md` §6.4](work-system-v2.md).
>
> **An Epic's owner breaks it into child items (2026-09-27).** After the reviewed plan has taken an
> Epic into `implementing`, the Session the person assigned it to may create Feature and Issue items
> under it (`clawdline item child`) and assign them to other Sessions or new ones (`clawdline item
> assign`). This is the one exception to "a Session creates an item only on the person's message,
> and only a person assigns": the person's assignment of the Epic is the authority, because the
> Epic's owner plans it and is the one who knows how it divides. The limits keep the exception
> narrow — only that Epic's owner, only after its plan gate, only Feature or Issue, at most 32
> children, each recorded with its parent and its creator — and the owner stays responsible: the
> Epic cannot be moved to `done` while a child is open. Details and refusal codes are in
> [`work-system-v2.md` §6.5](work-system-v2.md).
>
> **A person-facing Epic gets an independent UX/product review (2026-09-28).** Its plan classifies
> whether the result changes a visible interface, user journey, or product policy. If it does, the
> Epic owner dispatches a read-only `ux-architect` (or the specialist matching the dominant risk)
> against the integrated candidate before merging, resolves blocking findings, and records the
> verdict and disposition. A backend-only Epic records why this is not applicable. This specialist
> pass normally happens once for the integrated outcome. The owner checks small corrections without
> redispatch; a material change outside the reviewed UX, policy, brand or security boundary gets
> one focused specialist review. It complements rather than replaces plan review and checker PASS; details are in
> [`work-system-v2.md` §6.4b](work-system-v2.md).
>
> **A Session creates a Board item unassigned unless it is told to take it (2026-09-30).**
> `clawdline item add` used to leave every Feature, Issue and Epic assigned to the Session that ran
> it, in `assigned`. The person often asks a Session to write an item up for later, so the item now
> lands unassigned where unassigned items of its kind wait on the Board, still carrying its `--step`
> rows (or the steps seeded from its description's list). `--assign-self` (`"assign": {"mode":
> "self"}`) takes it in the same write, exactly as before, and the guide reserves it for a message
> that asks this Session to do the work now. `--assign-new` and `--assign-terminal` stay
> Clawdfather's. Details are in [`work-system-v2.md` §7.1](work-system-v2.md).

> **Closing a Session that owns Board items (2026-09-30).** An unfinished v2 Board item owned by a
> Session blocks closing it, with one of two reasons. **Not started** — `board_item_unstarted` — is an
> item still in phase `assigned` (never moved to `implementing` or later) with no step marked done;
> every other unfinished item is `board_item_open` and blocks exactly as before. The one definition
> is `unstartedBoardItem` in `internal/adapters/store/session_close.go`. When unstarted items are all
> that block the close, the console's close confirmation lists them and says closing will remove this
> Session from them and they go back to unassigned; its button sends a forced close pinned to that
> reading's `expected_closeability_version`, and the daemon first unassigns each item through
> `WorkSystemV2.Unassign` — the operation behind `POST /v1/work/v2/items/{id}/unassign`, recorded in
> the person's name — and only then closes. A release that fails closes nothing and answers 409
> `close_release_failed`; 409 files no receipt, so pressing again reruns it, and an item already
> released is skipped. Any forced close or archive releases the Session's unstarted items the same
> way; a started item stays assigned. It is done inside the close rather than by the console calling
> the unassign route per item because Clawdline Cloud carries no unassign command, and because each
> unassign changes the closeability version the close is pinned to.
>
> **A deploy already put to the person does not block (2026-10-02).** An item in phase `deploying`
> with condition `waiting_user` linked to a decision that is still open — the Session has asked the
> person to deploy — is neither `board_item_open` nor `board_item_unstarted`; the one definition is
> `deployingAwaitingPerson` in the same file. Every close, forced or not, first takes the Session off
> each such item through `WorkSystemV2.ReleaseAtClose` (event `item.released_at_close`, in the
> person's name): the owner is cleared and nothing else — the item keeps `waiting_user` and its link
> to the same open decision (`work.ReleasedAtClose` is the one exception in `work.LeaveDecision`). A
> release that fails closes nothing and answers 409 `close_release_failed`; an item already released
> is skipped. When the person answers, the wait ends as usual and the item is left unassigned for the
> Epic owner or the person to reassign. Every other deploying item still blocks: the Session takes it
> to done first. No deployment policy value was added and no `user_action` is written.

> 這一份講完整套工作系統：四個物件各在什麼情況下用、怎麼開始、怎麼推進、怎麼結束、達成什麼，
> 以及哪些已經在跑、哪些只是設計。依據是本 repo `13d08ea` 的程式，加上 2026-09-19 對執行中的 daemon
> 做的唯讀查詢（§8）。實作決定的依據仍是 [`design-decisions.md`](design-decisions.md)（D30–D39、U1–U6），
> 兩份不一致時照 §10 處理。背景材料：[`board-redesign.md`](board-redesign.md)（設計與量測）、
> [`github-issues.md`](github-issues.md)（GitHub 對照）、[`board-design.md`](board-design.md)（舊卡）、
> [`limits.md`](limits.md)（上限）。

## Console pages that were retired

Two pages that once sat beside the Board are gone. The **Project Board** (`pages/board.tsx`), a
byte-for-byte copy of the retired app's per-Project columns, was removed in `a1c8c2f8`. The **Now**
page (`pages/now.tsx`: in progress, delivered but unrecorded, questions awaiting the person) was
removed on 2026-09-26 because the v2 Board answers where things stand. The daemon routes it read
remain for their other readers; `clawdline landings` still prints the landing ledger.

## 0. 這套系統在解什麼問題

舊版只有一種東西：看板卡。同一張卡同時是人要看的進度、也是 session 的備忘，結果兩邊都壞掉。
`board-redesign.md` §1 量過舊版的 787 張卡：人建立的 0 張、走到 `closed` 的 0 張、345 張在證據上已經做完
但狀態沒動、三分之二是 broker 自己的流水帳，派工只有 12.1% 綁得到卡。

這套系統只為兩個目的存在（使用者 2026-09-18 定的）：

1. **讓人看懂現在的狀況。** 你打開看板，只看到「有承諾」的事；每一件都有負責人、有時鐘、會自己結束。
2. **讓 session 不會忘記要做什麼。** session 欠的東西由事實建立、由事實關閉，不靠 session 記得呼叫任何路由。

做法：把「一件事」分給四個物件，**每個物件只有一種讀者、一套生命週期**。物件之間只靠 `work_id` 相連，
每一次搬動寫一筆只能新增的 `moves`。看板上的狀態每次讀取時從 broker 的事實推出來，不另存一份。

## 1. 全貌：一張圖，和「這件事放哪裡」

```text
  outside readers              YOU (a person)  <----(q)---- a session's decision
        |                         +---+-----------------+
      (g1)                       (p)                   (p)
        v                         v                     v
 +--------------+   (g2)   +--------------+  (b)  +-----------+
 | GITHUB ISSUE |<- - - - -| BOARD ITEM   |------>| BACKLOG   |--(x)--> dropped
 +--------------+          | committed,   |<------| planned,  |
        ^                  | owned, now   |  (a)  | no commit |
        |                  +--------------+       +-----------+
      (g3)                   |   ^   |   ^              ^
        |                   (e) (w) (u) (t)            (l)
        |                    v   |   |   |              |
  landing commit          closed |   |  +----------------------+
  "Fixes owner/repo#N"           |   |  | PROPOSAL             |
                                 |   |  | ("to confirm")       |
                                 |   |  +----------------------+
                                 |   |      ^          |
                                 |   |     (s)        (n)
                                 |   |      |          |
                                 |   v      |          v
                          +---------------------------------------+
                          | SESSION TO-DO   (one per dispatch)    |--(k)--> done / dropped
                          +---------------------------------------+
                                            ^
                                           (d)
                                            |
                                      root session
```

四個物件：BOARD ITEM＝看板項目、SESSION TO-DO＝Session 待辦、BACKLOG＝Backlog、GITHUB ISSUE。PROPOSAL
（提議）不是物件，是待辦通往看板與 Backlog 的唯一一道門。(g2)、(g3) 兩條今天只是設計（§6）。

- (d) root 派工，broker 在同一筆交易裡開一筆待辦（TD-2）。
- (s) 這條工作線值得你追（派了 child、待辦超過 24 小時、有外部效果），session 或規則提議（PT-1、PT-3）。
- (t)／(l)／(n) 你回答「追蹤」上看板、「之後」進 Backlog、「不用」留在待辦；7 天沒回答等於「不用」（PT-4）。
- (p) 你自己新增，放看板或 Backlog（BD-2、BL-2）。
- (w) 派工帶這一項的 `work_id`：那個 task 的進行、交付、落地都算這一項的事實（BD-4）。
- (a) Backlog 有了承諾：派工帶它的 `work_id`、日期進入 7 天內、你按 start（BL-6）。
- (b) 看板 3 天沒有新事實、排定的日期錯過、你按 defer（BD-13）。(u) 你按 untrack，只剩待辦（BD-13）。
- (e) 看板項目結束：落地、收下、未確認、做完但交付沒綁上、放棄（BD-9～BD-12、BD-17）。(x) Backlog 只有你能丟（BL-7）。
- (k) 待辦由落地紀錄關掉，或沒人接 24 小時後放掉（TD-9、TD-10）。
- (q) session 需要你拍板：發一個「決定」，掛在它的工作上（PT-5）。
- (g1) 外面的人開 issue（GH-2）；(g2) 本機項目連到 issue，只存連結（GH-4）；(g3) 落地 commit 寫
  `Fixes owner/repo#N`，push 到預設分支後由 GitHub 關 issue（GH-6）。

**這件事放哪裡**：由上往下問，第一個「是」就是答案。

| 先問 | 是的話放 | 你要做的 |
|---|---|---|
| 讀的人在這台機器以外？（外部回報的缺陷、開源產品對外的規劃） | GitHub Issue | 在 GitHub 開 issue（§6） |
| 只是 session 做事的一步，你不需要知道？ | Session 待辦 | 什麼都不用做：派工時 broker 自己開（§4） |
| 要你拍板才能繼續？ | 不是項目，是一個「決定」 | 等 session 發決定，在 console 回答（PT-5） |
| 你要現在看到進度？（已經派出去、你自己接了、7 天內要開始） | 看板項目 | console 的「工作」頁新增，或 `POST /v1/work/items` 帶 `"place":"board"`（§3） |
| 要做，但還沒有開始的承諾？ | Backlog | 同上，帶 `"place":"backlog"`；有日期就排 `schedule`（§5） |

**它會怎麼結束**：看板項目在 broker 記下落地時自己結束；交付了沒落地的，等你收下，問過你一次之後 7 天
沒回就以「未確認」結束；做完了而交付沒綁上這一項的，你說一聲就以「做完了、在別處交付」結束（BD-17），
不必記成放棄；3 天沒有新事實就退回 Backlog。Session 待辦由落地紀錄關掉。Backlog 只有你能丟掉，
有了承諾就自己上看板。GitHub Issue 由 GitHub 自己關，本機不以它為準。

不在這四個物件裡的：`/v1/board`（console 的「專案 · 看板」）是舊 app 的 787 張卡，唯讀、不遷移（U1），不再投資（D34）。

## 2. 怎麼讀這份文件，以及四個物件共用的規則

- **編號**：`BD` 看板項目、`TD` Session 待辦、`BL` Backlog、`GH` GitHub Issue、`PT` 物件之間的路、`CM` 共用。
  要改哪一條，說它的編號就好。
- **狀態**：每條規則後面一個標記，只有三種：已實作（寫出程式在哪，`internal/` 底下的檔名與符號，其他目錄寫全路徑）、
  部分（寫出缺什麼）、只是設計。缺口的細節在 §9。
- **誰**：「你」是人，用本機瀏覽器或已配對、能送出的裝置，`moves` 的 actor 記 `user`；「root」是持 orchestrator
  token 的 session（放在 `X-Clawdline-Orchestrator` 標頭）；「child」是持自己 task secret 的 session；
  「broker」「rule」是 daemon 自己，依事實或時鐘動作。

**CM-1** 每一個寫入都帶 `Idempotency-Key`：沒帶回 400 `idempotency_key_required`；同 key 同內容重播原回應，不同內容回 409 `idempotency_key_reused`，過了視窗回 409 `receipt_expired`，不重做（D03）。〔已實作 `transport/http/work.go` `claimOnce`〕

**CM-2** session 不能自己動你的看板：用 orchestrator token 寫 `/v1/work/*` 一律 403 `session_cannot_decide`，除非帶 `{"via":{"run":"…"}}` 代轉你說的話，actor 記 `user_via_session:<run>`。〔部分：run 已有發放者並會驗證（`app/runs.go` `Runs`、`transport/http/runs.go` `relayRun`）：人經 `POST /v1/sessions/{id}/send` 送出訊息時發，session 用 `GET /v1/orchestrator/sessions/<對話 id>/run` 取；沒發過的 403 `run_unknown`、超過一天 403 `run_expired`、拿別的 session 的 run 答提議或決定 403 `run_other_session`、比問題還早的訊息 403 `run_before_question`；直接在 terminal 打的字沒有 run。缺的是分不出哪個 session 在代轉（缺口 11）〕

**CM-3** 每一次搬動、每一個指令都寫一筆 `moves`（trigger、actor、依據的事實），資料庫 trigger 擋掉 UPDATE 與 DELETE；用 `GET /v1/work/items/{id}/moves` 讀。〔已實作 `adapters/store/work.go`〕

**CM-4** 一件工作同時只在一個地方：看板或 Backlog 二選一，資料庫 trigger 擋住兩處同時存在（409 `work_in_two_places`）；兩處都不在時只剩它的待辦。〔已實作 `adapters/store/work.go` `work_one_place_board`、`work_one_place_backlog`〕

## 3. 看板項目

讀者是你。狀態：`active`（進行中）→ `awaiting_closure`（交付了、等收尾）→ `done`（`landed`／`accepted`／
`unconfirmed`／`done_elsewhere`），或 `dropped`。看板分四區：等你決定（等收尾的交付）、進行中、本週排入、最近完成（7 天內結束的）。

| 什麼情況下用 | 怎麼開始 | 怎麼推進 | 怎麼結束 | 達成什麼 |
|---|---|---|---|---|
| **BD-1** 你要現在看到它的進度，而且它有承諾：有派工綁著、你自己接了、7 天內要開始、或交付在等你收。承諾記在 `commitment` 欄（`dispatch`／`assigned`／`scheduled`）。〔部分：`decision`、`delivered` 兩個值沒有程式會寫（缺口 8）〕 | **BD-2** 你在 console「工作」頁新增，或 `POST /v1/work/items` `{"place":"board","title":…,"project":…}`；`owner` 省略就是你自己。缺欄位回 400 `project_required`／`invalid_title`；未結束的項目滿 2,000 回 507 `work_full`。在 session 裡說「追蹤這個」走 CM-2。〔已實作 `app/board_work.go` `Create`〕<br>從 Backlog 上來見 BL-6，從提議來見下一列。 | **BD-4** root 派工時在 `POST /v1/orchestrator/tasks` 帶這一項的 `work_id`：那個 task 的進行、交付、落地就算這一項的事實。帶了就驗，每一種不合各有自己的 code，而且都在任何東西被建立之前拒絕：格式不對 422 `bad_task`、沒有這一列 422 `work_not_found`、是別的專案的 422 `work_other_project`、已經結束了 422 `work_closed`。驗過的那一列在 task 寫進資料庫之後隨即上看板（派工就是承諾，不必再 `track` 一次），`moves` 記 `dispatched`、actor 是 `root:<對話 id>`；那個 task 落地時項目照 BD-9 自己結束。〔已實作 `domain/work/board.go` `Nameable`、`DispatchChange`，`app/orchestrator/lines.go` `checkNamedWork`、`commitNamedWork`；沒帶 `work_id` 的照舊由 broker 依規則綁定（respawn 沿用原本的、同一個 graph 同一條、否則以 task id 開一條，review／test 這類步驟不綁），record 記 `work_from`，行為沒有變〕<br>**BD-5** 狀態每次讀取時推導、不存：有 task 在跑是 `active`；交付了沒落地是 `awaiting_closure`；全部落地是 `done`。〔已實作 `domain/work/board.go` `Derive`〕<br>**BD-6** sweep 每 15 秒（`CLAWDLINE_NEXT_WORK_TICK`）依序套 8 條自動規則，有變化才寫一筆 `moves`；連續 3 個 tick 沒跑完，`/v1/health` 回 `ok:false`、`reason:"work_sweep_stalled"`。〔已實作 `app/board_work.go` `Run`、`Stalled`，規則在 `SweepRules`〕<br>**BD-7** 你的指令 `POST /v1/work/items/{id}` `{"op":…}`：start、track、schedule、defer、accept、rework、drop、handover、untrack、rank。帶 `expected_version` 而項目已經變了，回 409 `version_conflict` 並附上目前的樣子；綁的 task 讀不到，回 409 `facts_unknown`；`land`、`complete`、`close` 這類字回 422 `landing_is_broker_fact`；多帶不認得的欄位回 400 `invalid_command`。〔已實作 `domain/work/board.go` `Decide`、`ParseOp`，`transport/http/work.go` `readWorkBody`〕<br>**BD-8** 有「決定」在等你時，3 天的時鐘停住；交付等收尾滿 3 天，每日摘要問你一次（寫一筆 `closure_asked`）。〔部分：摘要只存不送（缺口 3）；時鐘停住已實作 `Derive` 讀的 `DecisionSince`〕 | **BD-9** 落地：這一輪綁的 task 全部是 `landed` 或 `nothing_to_land` → `done`（`landed`），actor 是 `broker`。〔已實作 `ruleLanded`〕<br>**BD-10** 收下：等收尾時你按 accept → `done`（`accepted`，證據記 `landed:false`）；還沒交付就按，回 409 `not_awaiting_closure`。〔已實作 `Decide`〕<br>**BD-11** 沒人回：問過之後 7 天 → `done`（`unconfirmed`）。只清掉看板，不宣稱落地，未落地的交付仍在 broker 的 inventory 裡。〔已實作 `ruleUnconfirmed`〕<br>**BD-12** 放棄：只有你能 drop → `dropped`，意思是「這件事你不做了」。〔已實作 `Decide`〕<br>**BD-17** 做完了，只是交付沒綁上：只有你能下 `{"op":"done_elsewhere","reason":"…"}` → `done`（`done_elsewhere`），證據記你寫的 `reason`、當時綁著幾個 task、以及 `landed:false`。不是萬用出口：沒寫 `reason` 回 400 `reason_required`、還有 task 在跑回 409 `task_running`、已經有交付或落地綁著回 409 `delivery_bound`（那要 accept，或等落地）、已經結束回 409 `already_closed`。Backlog 上的項目下這個命令會一起上看板再結束，因為它終究是做過的工作。〔已實作 `Decide`、`adapters/store/work.go` 的 `closed_reason` CHECK 與 rebuild migration〕<br>**BD-13** 離開看板但沒結束：沒有 task 在跑、3 天沒有新事實 → 回 Backlog（`stalled_3d`）；排定日期過了一整天還沒派工 → 回 Backlog（`schedule_missed`）；你按 defer → 回 Backlog；你按 untrack → 只剩待辦。〔已實作 `ruleStalled`、`ruleScheduleMissed`、`Decide`〕<br>**BD-14** 結束之後又有新 task 綁上 → 重開成 `active`（`redispatched`）。〔已實作 `ruleRedispatched`〕<br>**BD-15** owner 那段對話不在了 → 標「無人負責」、寫進摘要。〔只是設計（缺口 7）〕<br>**BD-16** 同一件事開了兩項：以 `duplicate` 結束並帶 `duplicate_of`；每一項另有專案內唯一的短編號 `#N`。〔只是設計（G5，缺口 10）〕 | 看板上的每一項都有承諾、負責人和下一個時鐘（讀取時的 `derived.stall_at`、`derived.closure_due_at`）；做完的靠 broker 的落地紀錄自己離開，不再出現「證據上做完、看板沒動」。驗法：`GET /v1/work/board` 的每一列都有 `owner` 與 `commitment`（資料庫 CHECK 擋住空值），`derived.reason` 說得出它在這一區的理由。 |
| 你沒開，但 session 在做的一條工作線值得你追：它派了 child、它的待辦開超過 24 小時、或它有外部效果 | **BD-3** 經 PT-1 或 PT-3 提議，你在「待確認」答 `track`：項目上看板，owner 是提議的 root，這條線已經派出去的 task 都算這一輪。〔已實作 `app/proposals.go` `Answer`、`domain/work/proposals.go` `Placing`；提議的 task 若還不在線上，提議與回答後由 broker 綁上（`BindWork`），項目才跟得到它的落地〕 | 同上一列 | 同上一列 | 只在規則說值得的時候問你；問不問由伺服器決定，不由 agent 自己判斷 |

**容量**：`work.open` 上限 2,000（看板未結束的加上 Backlog 的 `planned`），到頂時新增回 507 `work_full`，
只有你能清（收下、放棄或丟掉）；登記在 `internal/domain/capacity`。

## 4. Session 待辦

讀者是 session（root，或之後接手的人），不是你。狀態：`open`、`handed_off`（還欠著，owner 確定不在）、
`done`、`dropped`。

| 什麼情況下用 | 怎麼開始 | 怎麼推進 | 怎麼結束 | 達成什麼 |
|---|---|---|---|---|
| **TD-1** 每一個有 root 的派工都有一筆，你不用做任何事。沒有 root 的 detached task 與排程不產生待辦。〔已實作 `domain/work/todos.go` `DispatchTodo`〕 | **TD-2** broker 在接受派工的同一筆交易裡開一筆 `dispatch:<task id>`，意思是 root 的「收結果、落地」。沒有任何路由能手動建立。〔已實作 `internal/app/orchestrator/brokerstate/todos.go`〕<br>**TD-3** 其他來源：`result.json` 與交付的 `remaining`、obligation。表的 CHECK 留了這幾個值。〔只是設計：沒有生產者（缺口 4）〕 | **TD-4** task 的每一個新事實，在記錄它的同一筆交易裡套到待辦上；待辦寫不進去，那個事實也一起不寫。〔已實作 `Follow`、`applyTodo`〕<br>**TD-5** broker 的 beat（`internal/app/orchestrator/beatsvc/todos.go`）讀 owner 在不在：確定不在 → `handed_off`；回來了 → `open`；讀不到 → 不動（DG-7）。〔已實作 `tendTodos`、`Tend`〕<br>**TD-6** 讀：root 用 `GET /v1/orchestrator/sessions/<conversation id>/todos?state=outstanding\|closed\|all`（給 terminal id 回 409 `session_id_is_terminal`）；你在 session 詳情的「待辦」面板讀（`GET /v1/sessions/<列 id>/todos`，對話 id 還不知道時回 409 `conversation_unknown`）。〔已實作 `internal/daemon/workv2/todos.go`、`web/console/src/session/Todos.tsx`〕<br>**TD-7** 每筆帶升級訊號 `cross_session`、`long_lived`、`repeated_failure`。〔部分：`cross_session` 看有沒有看板或 Backlog 項目接住這條線（`Escalation` 的 `held`）；`repeated_failure` 沒有人接（缺口 5）〕<br>**TD-8** 在 session 容易忘的時刻把未完成的待辦帶回去：派工簡報、handoff 的 OPEN THREADS、完成通知。〔只是設計（缺口 6）〕 | **TD-9** 落地紀錄說 `landed`／`nothing_to_land`／`abandoned`，或 task 結束時不欠落地（`nothing_owed`）→ `done`；之後又開了落地義務 → 重開。〔已實作 `owed`、`Follow`〕<br>**TD-10** `handed_off` 滿 24 小時、owner 仍確定不在 → `dropped`；task 和它欠的落地仍在 broker 的 inventory，只是不再提醒。〔部分：放掉已實作 `Tend`；沒有接手的人，`handed_to` 沒有寫入者（缺口 6）〕 | session 不用記得呼叫任何東西（舊版 43.6% 的 run 連 `deliver` 都漏了）；欠的事由事實開、由事實關；你的看板上看不到它們。驗法：`GET …/todos?state=outstanding` 的每一筆，對應的 task 都還在跑、或還欠著落地。 |

**容量**：沒有登記（缺口 9）。每個派工一列、永遠保留；熱路徑只讀還欠著的（`OutstandingTodos`）。

## 5. Backlog

讀者是做規劃時的你。狀態：`planned`、`dropped`。沒有 owner 欄，也沒有時鐘會把它刪掉。

| 什麼情況下用 | 怎麼開始 | 怎麼推進 | 怎麼結束 | 達成什麼 |
|---|---|---|---|---|
| **BL-1** 決定要做，但還沒有開始的承諾：沒有派工、沒人接、沒有 7 天內的日期。〔已實作：`backlog` 表沒有 owner，放進來就不在看板上（CM-4）〕 | **BL-2** 你新增 `POST /v1/work/items` `{"place":"backlog"}`，可以帶 `start_on`、`rank`；帶 `owner` 回 400 `owner_on_board_only`。〔已實作 `app/board_work.go` `Create`〕<br>**BL-3** 提議答 `later`。〔已實作 `Placing`〕<br>**BL-8** child 交回的「我沒做的事」經 PT-9 提出來、你答 `later`：這是 Backlog 第一個不是你自己開、也不是 root 代轉的來源，那一列的第一筆 `moves` 記 `leftover_of_task`（哪一個交付提出來的）。〔已實作 `domain/work/proposals.go` `Placing`〕<br>看板退回來的見 BD-13。 | **BL-4** 排順序 `{"op":"rank","rank":N}`（0 是不排，排在最後）；排日期 `{"op":"schedule","start_on":"YYYY-MM-DD"}`，日期在 7 天內（含已經過去的）就直接上看板。不是 `planned` 回 409 `wrong_place`。〔已實作 `Decide`〕<br>**BL-5** 每週摘要列出 30 天沒被看過的項目（rank、schedule 會重設這個鐘），問「要留嗎」；同一項 30 天內只問一次，不回答就是留。〔部分：列出已實作 `app/proposals.go` `weekly`；摘要只存不送（缺口 3）〕 | **BL-6** 上看板：有派工帶它的 `work_id` → broker 在接受那筆派工時就把它移上去（`dispatched`，owner 是那個 root），sweep 只負責補上沒寫成的那一次；`start_on` 進入 7 天內 → `start_on_within_7d`（已經過去的日期不會自己上去）；你按 start（可以指定 owner）。〔已實作 `ruleDispatched`、`ruleStartSoon`、`Decide`〕<br>**BL-7** 丟掉：只有你能 drop；機器永遠不刪 Backlog，滿了只拒絕新增。〔已實作 `Decide`、`adapters/store/work.go` `WorkOpenLimit`〕<br>**BL-9** 做完了才發現沒綁上：`done_elsewhere`（BD-17）讓它以 `done` 離開 Backlog、進看板的「最近完成」，而不是被記成你放棄了。〔已實作 `Decide`〕 | 規劃留得住，又不假裝在進行；看板與 Backlog 的界線是一個事實（有沒有承諾），不是形容詞。驗法：`GET /v1/work/backlog` 的每一項 `owner` 都是 null、`commitment` 都是 null。 |

**容量**：和看板共用 `work.open`（§3）。

## 6. GitHub Issue

讀者在這台機器以外。本機不存 issue，只在 GH-4 做了之後存「項目連到哪一個 issue」。

| 什麼情況下用 | 怎麼開始 | 怎麼推進 | 怎麼結束 | 達成什麼 |
|---|---|---|---|---|
| **GH-1** 外部回報的缺陷與需求、開源產品對外的規劃、「哪個 commit 解決了它」、發版分組。這台機器上的工作（私有 repo、沒有 repo 的目錄、待辦、提議、決定）一律不上 GitHub：公開 repo 的 issue 一律公開。〔2026-10-31 起依 D73 修改：只有你在建立或指派時勾選同步的項目，會把標題與描述送到該專案的 repo（[`issue-sync.md`](issue-sync.md)）；目前已做到 GitHub 授權，還不會開 issue〕 | **GH-2** 外面的人在 `sainteye/clawdline` 用 bug、feature 兩個 issue form 開 issue。〔只是設計：repo 沒有 `.github/ISSUE_TEMPLATE`（G1，缺口 10）〕<br>**GH-3** Clawdline 不代開 issue。〔已實作：沒有這條路（G4）〕 | **GH-4** 你對本機項目下 `link` `{"github":"owner/repo#N"}`：`owner/repo` 要和專案的 git remote 相同，否則回 409 `link_repo_mismatch`，專案沒有 GitHub remote 回 409 `no_github_remote`；寫一筆 `moves`，不呼叫 GitHub API、不讀 token；畫面顯示「GitHub 上的狀態：未查」。〔只是設計（G3，缺口 10）〕<br>**GH-5** 連結之後，本機不再維護它的 `rank`，每週摘要不再問「要留嗎」。〔只是設計（缺口 10）〕 | **GH-6** root 落地已連結的項目時，commit 訊息寫 `Fixes owner/repo#N`；push 到預設分支後 GitHub 自己關 issue；落地時沒寫只提醒、不擋。〔只是設計（缺口 10）〕<br>**GH-7** 本機項目照樣只看 broker 的落地紀錄結束；GitHub 上的 closed 只是對外的回聲，不改本機任何狀態。〔已實作：本機規則沒有讀 GitHub 的路〕 | 外面的人有公開的入口與紀錄；本機規則在離線、私有、沒有 repo 時照樣正確；沒勾選同步的項目，離開這台機器的只有 `#N`。（舊驗法「`internal`、`cmd` 底下搜不到 `api.github.com`」已不成立：release updater 本來就呼叫它，D73 之後 `githubissues` 也會呼叫。） |

使用者 2026-09-19 的拍板（編號是 `github-issues.md` §7 的 G1–G6，不是 `design-decisions.md` §5 的 G01–G35）：

| # | 內容 | 拍板 | 今天 |
|---|---|---|---|
| G1 | 對外的需求與缺陷改在 `sainteye/clawdline` 的 Issues 收，加 bug、feature 兩個 issue form | 做，併進 repo 替換的那一步 | 還沒做 |
| G2 | 開 Discussions | 不開 | 關著 |
| G3 | 連結、不同步（GH-4～GH-6） | 做，排在 T 線之後 | 還沒做 |
| G4 | 由 Clawdline 代開 issue | 不做（2026-10-31 由 D73 取代：開始實作時開 issue，見 [`issue-sync.md`](issue-sync.md)） | 第 1 步：規則已寫，尚未連外 |
| G5 | `duplicate` 關閉原因、每個專案的短編號 `#N`（BD-16） | 做 | 還沒做 |
| G6 | 雙向同步 | 不做（2026-10-31 由 D73 改為單向：只依項目階段開關 issue，tracker 不回寫） | 第 1 步：規則已寫，尚未連外 |

## 7. 物件之間的路：提議、決定、摘要

你只在三個地方被拉進來：提議、決定、摘要。其他一律不打擾你（D31、DG-10）。

**PT-1** 提議（待辦 → 看板或 Backlog）：root 用 orchestrator token `POST /v1/orchestrator/proposals`，帶 `work_id` 或 `task_id`；child 用自己的 task secret 與 `task_id`，記在 root 名下、不問人。伺服器從事實算 I1 派了 child、I2 待辦超過 24 小時、I3 外部效果（session 宣告 `deploy`／`publish`／`push_default_branch`／`spend`／`email`，或 broker 看到落地在 `main`／`master`）。拒絕時什麼都不記：422 `proposal_below_threshold`（含規則自己提的門檻，見 PT-3）、409 `proposal_duplicate`、409 `proposal_already_tracked`、409 `not_the_root`、429 `proposals_full`、400 `unknown_effect`。已 `withdrawn` 的舊提議不算重複也不算被拒絕過（PT-4），同一條線復活後還提得起來。〔已實作 `domain/work/proposals.go` `GateProposal`、`app/proposals.go` `Propose`〕

**PT-2** 在對話裡問不問，看回應的 `ask`：你 30 分鐘內透過這個 daemon 送過訊息給那個 session、它這一輪還沒問過、今天全機問不到 3 次，才是 `ask:true`，並附上要問的那一句；問完回報 `POST /v1/orchestrator/proposals/{id}/asked`。其他一律進「待確認」、不推播。daemon 重啟後當作你不在。〔已實作 `GateProposal`、`app/proposals.go` `Heard`、`ReportAsked`〕

**PT-3** 規則自己提：sweep 對「派工帶了 `work_id`、但還沒有項目」的工作線提議，只進待確認、不在對話裡問。**規則自己提的門檻比 root 高：光有 I1 不夠，要 I2 或 I3**（`RuleWorthy`）。I1「派了 child」是照「派 child 是件事」校準的；在這台機器上派 child 就是做事的方式，於是每一條線都帶著 I1，規則就變成「一次派工一個問題」——2026-09-20 一天 23 筆，長得一模一樣，沒有一筆被回答。I2（它的待辦欠了超過 24 小時）與 I3（有外部效果）才挑得出值得打擾人的線，而且兩者都會自己限流。root 自己判斷值得，仍然可以用 I1 單獨提；child 也可以——有人選擇要問的那一筆不是會淹人的那一筆。〔已實作 `app/proposals.go` `RuleProposals`、`domain/work/proposals.go` `RuleWorthy`：每個有 root 的派工都在一條線上；待辦還欠著、第一個派工滿 30 分鐘（`ProposalPolicy.RuleAfter`，先讓 root 自己提、自己在對話裡問）才提，已結束的不提。規則這一趟現在會把那條線的待辦一起讀進來算訊號——先前傳 `nil`，所以 I2 對規則而言不可能成立〕

**PT-4** 提議的四種結束方式，與誰讓它結束：

| 結束 | 誰讓它結束 | 憑什麼 | 之後 |
|---|---|---|---|
| `answered` | 你 | 你答 `track`／`later`／`no` | `track` 上看板、`later` 進 Backlog、`no` 留在待辦 |
| `expired` | 時鐘 | 7 天沒有人回答 | 安全預設成立：工作留在待辦、不上你的看板；**過期之後仍然可以回答** |
| `withdrawn` | 伺服器 | **主體變了，問題不成立了** | 離開「待確認」，紀錄留著、狀態說話；**不能再回答** |
| — | 沒有人 | — | 沒有刪除這條路：機器不刪提議 |

你 `POST /v1/work/proposals/{id}` `{"answer":"track"|"later"|"no"}` 回答。`withdrawn` 是這一版補上的那一格：提議原本只有兩個出口，而兩個都是在問「人答了沒有」——沒有一個在問「這件事還成不成立」。於是一條提出一小時後就落地的線，剩下的七天還在問「要不要追蹤」。sweep 每一趟都拿提議當初依據的那幾列重新判一次（`WithdrawProposal`），理由是事實，寫在 `withdrawn_reason`：

- `subject_tracked`——這條線現在有看板／Backlog 項目了（你自己開的，或某次派工把它帶上去）。這就是 `GateProposal` 本來就會擋掉新提議的那個事實（`proposal_already_tracked`），現在也追得上已經記下來的那一筆；
- `subject_settled`——這條線的待辦全部結束了（收回來落地了，或結束時本來就不欠）。PT-3 當初要「待辦還欠著」才提得起來，這是同一個條件再讀一次。**一條完全沒有待辦的線不算結束**：leftover 的主體就是一條還沒有人派過工的線（PT-9），「全部都結束了」對零筆成立的話，唯一真的需要你回答的那一筆會第一個消失；
- `rule_no_longer_applies`——規則自己提的，而規則現在不會再提它（PT-3 的門檻）。**只有 `source` 是 `rule` 的會這樣結束**；人或 child 選擇要問的那一筆，不因為規則改了就被收走。

已經 `withdrawn` 的那一列不擋路：規則挑「還沒有提議過」的線時會跳過它（`UnproposedLines`），`GateProposal` 也不把它算成重複或被拒絕過。所以今天因為「光是派了 child 不值得問」而退場的線，明天要是還欠著超過 24 小時，會再被問一次——那時候問的是 I2，也就是真的值得問的那個理由。

退場不是刪除。那一列留著，`GET /v1/work/proposals?state=withdrawn` 讀得到，當天的每日摘要也有一節（PT-6）。不能再回答，是因為它跟 `expired` 不同：`expired` 是「關於你」的預設，你的話當然蓋得過去；`withdrawn` 是「關於主體」的事實——主體已經被追蹤或已經結束，這時候答 `track` 等於把做完的事放上看板。之後還想追，是你自己開一個項目（`POST /v1/work/items`），拒絕的訊息就是這麼寫的（`proposal_withdrawn`）。〔已實作 `app/proposals.go` `Answer`、`WithdrawProposals`，`domain/work/proposals.go` `ExpireProposal`、`WithdrawProposal`、`SubjectFacts`；`adapters/store/proposals.go` `PendingProposals`、`SubjectOf`、`widenProposalStates`〕

**PT-5** 決定：root `POST /v1/orchestrator/decisions`，2 到 4 個選項，必填 `default`（沒有回 400 `decision_default_required`），期限 60 到 10,080 分鐘（預設 7 天），到期就採用預設（`defaulted`）。只有 `blocking:true` 的推播一次，推播的結果另記一筆（`sent`／`not_subscribed`／`over_budget`／`failed`／`unknown`）。你在 console 或 `POST /v1/work/decisions/{id}` 回答；掛在看板項目上時，它的 3 天時鐘停住。〔已實作 `NewDecision`、`OpenDecision`、`PushDecision`〕

**PT-6** 摘要：每天一則（前一天完成的、落地的、停擺的、自動搬動的、待確認的、**當天自己退場的提議與理由**、等收尾的、這次要問的收尾），每週一則（30 天沒看過的 Backlog）。存在 `digests` 表，用 `GET /v1/work/digests` 讀，console 工作頁會顯示。〔部分：只存不送（缺口 3）〕

**PT-7** 量 agent 有沒有照伺服器說的做：`/v1/diagnostics` 的 `proposals.ask_true`、`asked_inline`、`asked_inline_unprompted`。〔已實作 `transport/http/proposals.go` `proposalDiagnostics`〕

**PT-8** 訊息不再夾 workflow 信封，session 不自己開卡；舊 helper 呼叫 `POST /v1/orchestrator/sessions/<terminal>/workflow` 得到 200 與「已退役」，什麼都不記。〔已實作 `transport/http/workflow.go`（D36、U5）〕

**PT-9** child 沒做完的事變成候選（交付 → 提議 → Backlog）：child 在 `result.json` 寫 `leftovers`（每筆 `title`、`why`、`suggested_acceptance`，至多 8 筆；不是必填，沒寫照樣完成交付，寫了也不會自己發生任何事），broker 在完成通知帶出筆數與怎麼提、在 task 詳情帶出那幾筆；root 整合時用 `POST /v1/orchestrator/proposals` 帶 `task_id` 與 `leftover`（那一筆的 title）提出來。提議的主體是一條還沒有任何派工的新工作線，`task_id` 只記「哪一個交付提出來的」，不會把那個 task 綁到新線上；同一個交付的每一筆 leftover 是各自的主體（不算互為重複），同一筆提過就不再提（PT-4 的重複規則）。人答 `later` 就是一列 Backlog、`track` 上看板、`no` 什麼都不留，7 天沒人答 `expired`，一樣什麼都不留——session 不自己往你的看板上放東西（CM-2）。〔已實作 `domain/work/leftovers.go` `ParseLeftovers`、`PriorLeftovers`、`SignalLeftover`，`app/proposals.go` `leftoverSubject`，`transport/http/proposals.go` 的 `leftover`，`app/orchestrator/notice.go` `FinishedLine`；child 那一段寫在 `app/orchestrator/brief.go`〕

**容量**：`proposals.open` 500、`decisions.open` 256，到頂拒絕新的（429）；`work.digests` 800，淘汰最舊的。
一筆交付最多 8 筆 leftover，每筆 title 200 字、why 與 suggested_acceptance 各 500 字，超過的 `result.json` 由 child 自己的驗證整份退回；登記在 `internal/domain/capacity` 的 baseline。

### 2026-09-20 的 26 筆，與這一版之後會怎樣

那天「待確認」堆到 26 筆，使用者的原話是「我不知道他們為何存在也不知道他們的目的」。實際量到的是
（唯讀 `GET /v1/work/proposals`、`/v1/orchestrator/tasks/{id}` 與 store 的唯讀快照）：

| 來源 | 筆數 | 訊號 | 主體現在的狀態 | 這一版之後 |
|---|---|---|---|---|
| `rule` | 6 | `cross_session` | 待辦 `done/landed` | `withdrawn` / `subject_settled` |
| `rule` | 17 | `cross_session` | 待辦還 `open`，task 都已結束、landing 還沒記 | `withdrawn` / `rule_no_longer_applies`（I1 單獨已經不夠了）；其中還欠著超過 24 小時的，會以 I2 再被問一次 |
| `session` | 3 | `leftover` | 主體是沒有任何派工的新線 | 仍然 `pending`——這三筆才是真的在問你 |

26 → 3。沒有一筆被刪除，沒有一筆是靠「關掉提議」換來的：CM-2 的保護原封不動，session 還是不能自己
往看板上放東西，退場的線仍然留在那個 session 的待辦裡。**使用者抽驗的第一筆正好是 leftover**：它的
`task_id`（`6202bff8`）已經落地也已經被 `accept` 收掉，看起來像「問題早就不成立」，但那個 task 對
leftover 而言只是出處，不是主體（PT-9）。卡片上只印了標題與理由、沒有印這件事，所以看不出差別——這是
第 3 個問題（呈現）造成第 2 個問題（誤判）的實例，兩邊都改了。

## 8. 今天真的長怎樣（2026-09-19，執行中的 daemon，只做唯讀 GET）

| 路由 | 看到的 |
|---|---|
| `/v1/health` | `ok:true` |
| `/v1/work/board` | 四區都是 0；`sweep` 每 15 秒一次、已跑 132 次、`stalled:false` |
| `/v1/work/backlog` | `planned` 10、`dropped` 0；10 項全部由 root 代轉建立（actor `user_via_session:<run>`），沒有 rank、沒有 start_on、綁定的 task 0 |
| `/v1/work/proposals`（pending／answered／expired） | 全部 0 |
| `/v1/work/decisions`（open／answered） | 全部 0 |
| `/v1/work/digests` | 2 則（daily、weekly），每一欄都是 0 |
| `/v1/orchestrator/sessions/<root>/todos?state=all`（派這份文件的 root） | 14 筆：`open` 7（都是 `dispatched`、都帶 `cross_session`），`done` 7（`landed` 3、`nothing_owed` 4）；帶 `work_id` 的 0 筆 |
| `/v1/diagnostics` | `work.open` 10／2,000、`proposals.open` 0／500、`decisions.open` 0／256、`work.digests` 2／800；沒有待辦的容量列；`proposals.ask_true` 0、`ask_false` 0 |

**怎麼讀**：規則都在跑（sweep 活著、摘要照時寫），但**看板到今天沒有接到任何一筆派工**。派工不帶 `work_id`，
看板就收不到它的事實；規則提議只看帶 `work_id` 的工作線；也沒有 session 主動提議過。所以「session 做的事 →
提議 → 看板」這條路今天是斷的（缺口 1），而 Backlog 目前唯一的來源是 root 代轉（缺口 2）。

## 9. 缺口

每一條寫：缺什麼、影響哪幾條、下一步誰決定。補上的那一個 commit 把它從這裡刪掉（§10）。

1. **派工可以不說它在服務哪一列，伺服器不會攔**（BD-4、BL-6、PT-3）。2026-09-20 這一天量到：派了 **52 件
   task**、Backlog 登記 **14 列**，而 52 件裡綁到項目的是 **0 件**；看板整天 **0 列**、提議 **0 筆**。
   現在帶了 `work_id` 就會驗、就會上板，但「要帶」仍然只靠 root 自己記得：一件說不出它在服務哪一列的派工
   照樣被接受。要不要對沒帶 `work_id` 的派工回一個 warning、或乾脆拒絕，由使用者決定。
3. **摘要只存不送**（BD-8、BL-5、PT-6）。「問你一次」只寫進 `digests` 表；你沒打開 console 工作頁就等於沒被問，
   7 天後照樣以 `unconfirmed` 結束。`board-redesign.md` §8 設計的是每天一則訊息。
4. **待辦只有派工一種來源**（TD-3）。`result.json` 沒有 `remaining`，交付收據只有一句話，obligation 表正在退役（D07）。
   PT-9 給了 `result.json` 一個 `leftovers`，但那一條接的是提議與 Backlog，不是待辦：沒有人回答時它不留下任何東西。
5. **`repeated_failure` 沒有人接**（TD-7）。`board-redesign.md` §6 要它變成「卡住：重試／換方法／放棄」的決定或提議。
6. **待辦移交沒有接手的人，也不會被帶回 session**（TD-8、TD-10）。`handed_to` 沒有寫入者；`/v1/orchestrator/handoffs`
   存在但不移動待辦；`app/orchestrator/brief.go` 與完成通知都不帶待辦。
7. **看板項目沒有「無人負責」**（BD-15）。owner 的對話消失之後，項目照舊顯示那個 owner。
8. **`commitment` 有兩個值沒有人寫**（BD-1）。`decision`、`delivered` 在 CHECK 裡，程式只寫 `dispatch`、`assigned`、`scheduled`。
9. **待辦沒有容量登記**（DG-2）。`internal/domain/capacity` 沒有 `todos` 的列，而它每個派工多一列、永遠保留。
10. **GitHub 這一側都還沒做**（GH-2、GH-4～GH-6、BD-16）：issue form（G1，repo 替換那一步）、`link`／`unlink` 與
    `Fixes` 提醒（G3，T 線之後）、`duplicate` 與短編號（G5）。
12. **被誤記成 `dropped` 的三列救不回來**（BD-12、BD-17）。`done_elsewhere` 從現在起把「做完」跟「丟掉」分開，
    但 2026-09-20 已經有三列（標題含「⌘Tab」「網址不帶 session」「via.run」）以 `dropped` 結束：`moves` 只能
    新增，已結束的項目也不接受第二個結束理由（409 `already_closed`）。要更正得新增一個只允許
    `dropped → done_elsewhere` 的更正命令，那會改變「結束就是結束」的意思，由使用者拍板。
11. **run 證明人說過話，證明不了是哪個 session 在代轉**（CM-2）。orchestrator token 是整台機器共用的（`local-token` 同一個使用者的程序也都讀得到），
    伺服器分不出呼叫的是哪個 session：任何 session 都能讀別的 session 的 run 並拿來代轉看板指令；`run_other_session` 只擋得住誤用。
    要分得出來得給每個 session 自己的憑證，由使用者決定要不要做。
12. **登記的時機只有「child 交回」這一個**（PT-9）。今天 backlog 的 14 列全部在兩個瞬間進來，兩次都是「使用者剛抱怨完」那一刻；
    PT-9 補上的是另一個瞬間——child 交回、root 整合的那一刻。root 自己學到的事仍然沒有觸發器：他診斷出來的缺陷、
    發現某個功能只做到一半，只有在他剛好在寫總結時才會被記下來，流程裡沒有一刻會問他「你剛剛學到一件事，它該不該進 backlog？」。
    下一步由使用者決定要不要給 root 一個同樣形狀的動作。

## 10. 怎麼修改這份文件

**誰可以改**

- 改規則（新增、刪除、改門檻、改誰有資格做）：使用者拍板。任何 session 都可以提案，在 report 的 finding 或 PR 裡
  寫「BD-n 改成……，理由……」。使用者不在時預設不改，提案留在 report。
- 改狀態標記：程式落地的那一個 commit 裡，由落地的 root 改，不用拍板；同一個 commit 把 §9 對應的缺口刪掉。
  發現標錯了也一樣，寫進 report，由 root 改。
- §8 是 2026-09-19 的量測，只在重新量過時整段換掉，並寫上新的日期。
- 這份和 `design-decisions.md` 不一致時，先照 `design-decisions.md` 做，由 root 在同一個 commit 修正這份，
  或在那份加一列新的裁決。

**改了之後同一個 commit 要一起改的**

| 改的是 | 一起改 |
|---|---|
| 任何規則 | `design-decisions.md` 加一列裁決，或改它現有的 D、U 列：它仍是實作依據 |
| BD、BL、CM | `internal/domain/work/board.go`（`SweepRules`、`Decide`）與 `board_test.go` 裡一個先紅後綠的 fixture（DG-8）；`internal/app/board_work.go`；`internal/transport/http/work.go` 檔頭的路由與權限；`internal/adapters/store/work.go` 的 CHECK 與 trigger |
| TD | `internal/domain/work/todos.go`、`internal/app/orchestrator/brokerstate/todos.go`、`internal/app/orchestrator/beatsvc/todos.go`、`internal/adapters/workstore/todos.go` 的 CHECK，各自的測試 |
| PT | `internal/domain/work/proposals.go`、`internal/app/proposals.go`、`internal/daemon/workv2/proposals.go` 檔頭 |
| 時鐘與門檻（3 天、7 天、24 小時、30 天、30 分鐘） | `DefaultPolicy`、`DefaultProposalPolicy`、`DefaultDecisionPolicy`、`DefaultDigestPolicy`、`DefaultStall`、`UnownedGrace`、`LongLived` |
| 上限 | `internal/domain/capacity` 的登記列、`internal/adapters/store` 的常數、`limits.md` |
| session 能做什麼 | `skills/clawdline/guide.md` 與 `guide.zh-TW.md` 的 §10 |
| 畫面上的字 | `web/console/src/pages/work/words.ts` |
| GH | `github-issues.md` §7 的拍板列 |

**上限**（照 `design-guidelines.md` §1：有上限、滿了要說淘汰哪一條、由使用者決定）

- 全文最多 400 行。
- 物件固定四個。要加第五個，先說它取代或併入哪一個，由使用者拍板。
- 每個物件最多 18 條規則，CM 與 PT 各最多 10 條，§9 最多 12 個缺口。
- 到頂時，新增一條的同一個修改要指名淘汰或合併哪一條；說不出來就不加。
- 缺口補上就從 §9 刪掉，不留「已修好」的歷史，歷史在 git 裡。
- 檢查：第一行印行數；第二行在「規則數」和「狀態標記數」不相等的列印出列號，什麼都不印才算過。

```sh
f=docs/work-system.md; wc -l < "$f"
awk '{ r = gsub(/\*\*(BD|TD|BL|GH|PT|CM)-[0-9]+\*\*/, "&"); s = gsub(/〔(已實作|部分|只是設計)/, "&"); if (r != s) print NR ": " r " rules, " s " tags" }' "$f"
```
