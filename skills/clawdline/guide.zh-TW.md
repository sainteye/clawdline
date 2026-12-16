# Clawdline 使用指南

這是 `clawdline guide` 的臺灣繁體中文版。正式語言標籤是 `zh-Hant`，舊的 `zh-TW` 仍可用。
兩者內容有出入時，以英文版（`clawdline guide`）為準。

給跑在裝了 **Clawdline Next** 的機器上的助理 session 看，Claude Code 或 Codex 都一樣。這份指南只寫
這個 daemon 今天有提供的東西，其他一概不寫：下面每一條路由都是印出這份指南的那個 build 註冊的，
少了一條，就會有測試失敗。要看請重新執行 `clawdline guide zh-Hant`（英文版是 `clawdline guide`），
不要相信手上的副本。`clawdline guide zh-Hant` 只印每個 session 都需要的核心，並列出其他部分；做到某一
部分的工作時再印那一部分（`clawdline guide zh-Hant dispatch`），要全文用 `clawdline guide zh-Hant all`。
印出的內容（核心也一樣）第一行是 `guide-version: <sha256>`；同一個指令加上 `--since <hash>` 再執行，
內容沒變時只印一行 `unchanged <hash>`。`clawdline guide zh-Hant refused <code>` 印出說明該拒絕碼的
部分；沒有任何部分提到它時，exit 1，stdout 不印任何東西。

這份指南裡，項目清單的一列叫 **step**，task 可以改的路徑叫它的 **writes**，項目歸誰負責叫
**指派**，這份指南可單獨印出的一段叫 **part**。

**私有 tmux 實驗：**每個命令（包括 `kill-server`）都用 `env -u TMUX tmux -S <私有絕對 socket 路徑> ...`，並在移除 socket 目錄前關閉該 server。在 pane 內，`TMUX_TMPDIR` 不會覆蓋 `$TMUX`。2026-10-16 曾因清理命令漏了 `-S`，誤殺主 server，使 15 個 Session 中斷。`clawdline tmux` 會拒絕沒有明確私有 `-S` socket 的大範圍刪除命令。

## 0. 如果你是從 Swift app 學會 Clawdline 的，先讀這段

Swift app 已於 2026-09-19 退役：它被停掉、取消了登入時啟動，port 7717 沒有人在聽。它的目錄
`~/.config/clawdline` 還在，而且還會被讀——只讀不寫——裡面是這個 daemon 自己從來沒有的歷史。
這個 daemon 不是它的複製品，最容易踩空的是下面五個差異：

1. **Task 目錄是 `<state dir>/tasks`，不是 `/tmp/.clawdline`。** `/tmp/.clawdline` 當初歸 Swift
   broker 管；兩個 broker 往同一個目錄寫 task id，會在沒人看的地方撞在一起。兩個都不要寫死：從
   inventory（§3）讀 `task_root`，把 `task.json` 寫在它底下。
2. **沒有 workflow envelope，也沒有 workflow 路由可以呼叫。** 訊息不再帶看板分類，session 也從不
   自己開看板卡片。`POST /v1/orchestrator/sessions/<terminal>/workflow` 還在，只是為了讓舊的 helper
   不會在 turn 中途失敗：它回 `workflow_retired`，什麼都不記錄，新的程式碼不可以呼叫它。
3. **參與看板要透過 proposal 和 decision**（§10）：session 提案，人來回答。沒有什麼要 `begin` 或
   `deliver` 的。
4. **換了一扇門。** Port 7727（或 `CLAWDLINE_NEXT_PORT`），狀態放在 `~/.config/clawdline-next`
   （或 `CLAWDLINE_NEXT_DIR`）。絕對不要讀 `~/.config/clawdline`：那裡的 token 不是這個 daemon 的，
   會被 `401 unauthorized` 拒絕。
5. **Swift app 有、這個 daemon 沒有的東西：** durable report 升級（沒有這條路由：回
   `501 not_implemented`）、coordinator succession（回
   `501 succession_unavailable`），以及 brief 欄位 `serialize`、
   `attach_session`（兩個都會被點名拒絕，code 是 `bad_task`）。`reasoning_effort` 有支援：
   `high` 或 `xhigh`，而且只在 `codex` 的 task 上。

## 1. Root 還是 child

如果你的第一則訊息寫著 *"You are a Clawdline CHILD agent for task …"*，你就是 **child**。訊息裡指定的
`CHILD.md` 管你：你不派工，不送 turn receipt，用 `clawdline task accept` 簽收，最後用
`clawdline task finish` 收尾。讀到這裡就可以停了。

否則你是 **root**：一個有人正在跟你對話的一般 session。後面的內容都是寫給你的。

如果訊息寫著 *"You are an independently owned Clawdline Feature Root …"*，或有看板項目指派給你，接著印出
`clawdline guide zh-Hant feature-root`：它是從讀項目到 `done` 的完整一般流程，比較少見的工作也會指出該印哪個部分。

## 2. 連上 daemon

需要探索此 build 已註冊的路由時，先讀 `clawdline guide routes`，確認目標機器的 API 等級與能力。路由列在表中不等於取得授權：請讀它對應的指南部分，核對具體動作、輸入、前置狀態、上限、具型別拒絕、重試規則及收據。能力、版本、身分或完成證據缺失時停止；不得改用舊 helper、另一台機器或限制較少的路徑。已接受、已執行、已送達、已觀察與已確認是不同狀態，只能宣稱收據實際證明的狀態。路由旁也列出服務的使用者目標；共用名詞見 `docs/contract-model.md`。

**有指令可以用，就用指令，不要自己組 curl。** 指令在自己的 process 裡讀憑證，所以憑證不會出現在命令列、
`ps`、指令輸出，也不會出現在你的 transcript 裡。自己組的 curl 沒帶這份憑證，會回 `401 unauthorized`
（"No valid credential came with this request …"）：缺的是憑證，不是權限。改用指令。

| 指令 | 做什麼 |
|---|---|
| `clawdline guide [lang]` | 這份指南。不需要 daemon |
| `clawdline guide routes` | 此 build 的路由、API 等級、對應指南部分與使用者目標；不需要 daemon |
| `clawdline session report --summary "…"` | 記錄你已經完成的 turn（§7） |
| `clawdline session close [--dry-run] [--terminal id]` | 稽核並關閉已完成的 Session，絕不強制（§2a） |
| `clawdline session smart-title [--terminal id]` | 用智慧命名重新命名這個 Session（與 Session 資訊的按鈕相同），並印出新名稱（§7） |
| `clawdline dispatch --title "…" --claims a,b < brief.md` | 派出一個 owned child（§4） |
| `clawdline item show\|steps\|name\|phase\|step-add\|step-done\|doc\|acceptance <item id> …` | 讀取並推進你負責的看板項目（`clawdline guide zh-Hant feature-root`、§10） |
| `clawdline playbook list\|create\|edit\|delete` | 管理儲存的啟動訊息（`clawdline guide project`） |
| `clawdline todo add\|list\|done` | 這個 Session 自己的待辦，只在使用者要求時（§10） |
| `clawdline heavy [--handoff] -- <command…>` | 應用程式與原生編譯才排隊；一般指令直接執行；`--handoff` 會把排隊等待交給 callback（§11） |
| `clawdline send --to <terminal> "…"` | 把一則訊息轉進另一個 session（§8）；這是傳話，不是交接 |
| `clawdline handoff --summary <file> [--assistant a]` | 在里程碑把這個 Session 的工作交給**新開的** Session；不能指定既有 Session（`clawdline guide landing`） |
| `clawdline notify --title "…" --body "…"` | 推播一則通知給使用者（§9） |
| `clawdline note create --body-file <JSON> [--target <terminal>]` | 在 Session 上方留下需要人處理的便條（§9a） |
| `clawdline output add [--kind created\|modified\|published] <file>` | 登錄一個確切的 Session 產出路徑（§8） |
| `clawdline image send <picture>…` | 把圖片顯示在這個 Session 的回覆底下給使用者看（§8） |
| `clawdline assistants` | 每個助理的帳號還剩多少額度 |
| `clawdline landings` | 這台機器上所有還欠著的 landing；`--work-id <item id>`：一個看板項目所有已記錄的 landing |
| `clawdline leases [--json]` | 編譯名額與每個 landing lease 目前由誰持有、誰在後面排隊 |
| `clawdline sessions [--json]` | 傳訊或等待可以指名的 Session，附狀態與 task |
| `clawdline usage [--session <c> \| --task <id> \| --item <id>]` | 一個 session、child task 或 Board item 花了多少 token，依類別分；預設是你自己 |
| `clawdline cloud pair [--offer <code>]` | 把一個 Cloud 瀏覽器與這台機器配對 |
| `clawdline cloud viewer login\|status\|machines\|pair` | 授權並配對獨立的本機 Cloud 檢視端 |
| `clawdline cloud viewer sessions\|read\|send\|answer\|interrupt\|end\|receipt` | 透過本機 daemon 使用明確的機器、工作階段與執行世代 |
| `clawdline task show [--json] <task id>` | 精簡地看一個 child task：狀態、verdict、summary、leftover 標題、驗證、landing、checkout（§5） |
| `clawdline task wait <task id>… [--timeout 9m] [--any]` | 等 child 結束（全部，或 `--any` 一個），每個都照 `task show` 印出並關掉它的通知。exit 0 全部成功、1 有一個失敗、5 有一個被取消且沒有其他失敗、3 逾時、4 有 task 讀不到；優先順序 4、3、1、5（§5） |
| `clawdline task cancel <task id> --reason "…"` | 停掉派錯的 child：關掉它的分頁、釋放它的寫入範圍與名額，有 commit 的 branch 會留給你（§5） |
| `clawdline callback --title "…" [--timeout 30m] [--work-id <item>] -- <command…>` | 把長時間的指令——deploy 加上它的檢查、等 CI——交給 daemon 跑，立刻返回；你結束這個 turn，指令結束時會打進一行跟 child 結束一樣的 `<clawdline-notice>`（§5a，`clawdline guide callback`） |
| `clawdline task ack <task id> <notice id>` | 手動關掉一則完成通知；`task show` 與 `task wait` 已經會關，很少需要（§5） |
| `clawdline task accept <task dir>` | child 簽收 briefing。root 永遠不執行它 |
| `clawdline task finish <task dir>` | child 的完成動作。root 永遠不執行它 |
| `clawdline webhook fire [--url-file <path>] [--deliver-within 60s] [--timeout 60m] [--no-wait]` | 從任何一台機器透過 Cloud webhook 啟動一個排程，並等它的結果；exit code 說明它怎麼結束（「排程」一節）。不需要 daemon |

沒有明確指定指南語言時，CLI 依序採用指令前的 `--lang <tag>`、`CLAWDLINE_LANG`、已儲存的
`product_language`，最後才用英文。明確指定 `clawdline guide <tag>` 會覆蓋此選擇；不支援的標籤
會顯示英文。`clawdline guide -list` 列出九種正式語言標籤。這項偏好只影響 CLI 對人可讀的文字，
不改協定欄位或 Agent 的語言。

上面那些 orchestration 指令（`webhook fire` 除外）成功時會印出 daemon 回的 JSON；被拒絕時印出
`refused, <status> <code>: <message>`，接著每行一個 refusal 帶的純量 `key: value`，最後是 remediation，exit code 是 1。Cloud 指令另有自己給人看的成功與錯誤輸出。
`--port` 可以覆寫 port。

`clawdline usage` 讀的是 token 帳本（repository 裡的 `docs/token-ledger.md`）：每個 token 花在什麼上面——
`board`、`protocol`、`rules`、`impl`、`delegate`、`harness`、`talk`、`compaction`、`other`。
不帶旗標時讀你自己的 session，由 `CLAUDE_CODE_SESSION_ID` 或 `CODEX_THREAD_ID` 指名。輸出是一行標頭
（呼叫次數、最大 context、費用），接著每個類別一行、依費用排序——占比、token、費用——最後列出每個缺口；
`--json` 印出 daemon 的原始回答。`rules` 是上限，輸出也會這樣標：守衛和其他工作寫在同一條 shell
指令裡時，整條指令都算給它。路由是 `GET /v1/usage/sessions/<conversation>`、
`GET /v1/usage/tasks/<task id>` 和 `GET /v1/usage/items/<item id>`，用配對過的裝置或 orchestrator
token 讀。帳本還沒讀到、或已經讀不到的 session 會回它的原因：`not_yet_read`、`transcript_missing`
或 `transcript_unreadable`，絕不回一個空的總數；沒人認得的 id 回 404 `unknown_session`、
`unknown_task` 或 `unknown_item`。帳本是否還在讀，看 `/v1/diagnostics` 裡的 `usage`。

**收到完成通知後再續接。** 派出 child 後結束這個 turn：child 自己的完成通知會喚醒你，不必另設 callback
監看它。排隊中的 `heavy`、CI、deploy、長時間編譯，或其他不需 Agent 即時判斷的指令，登記
`clawdline callback`（原生編譯也可使用 `heavy --handoff`）後結束 turn。收到通知後，對該 id 執行一次
`clawdline task show <id>`；讀取會關掉通知。分別處理成功、失敗與逾時。失敗、逾時或結果不明時，先查明
已執行的部分，再判斷重試是否安全；不要只因等待逾時就重啟同一工作。後續 turn 不要輪詢，包括用
`clawdline leases`。一次 token 檢查在十個項目裡數到 520 個純等待 turn（7,220 萬 token），大多花在排隊
中的 `heavy` 上。
若先前的 `task wait` 已印出終止結果並關閉通知，之後才到的同一任務通知不需再執行 `task show`，也不需
再次整合。

**呼叫時宣告 callback 意圖。** `clawdline callback` 預設為 `--intent wait`，適用於等待部署或外部結果。
命令會透過 `clawdline heavy` 執行時，使用 `--intent heavy`；自動的 `heavy --handoff` 會自行指定。
任務紀錄和 `task show` 都會顯示意圖。Session 清單只在 heavy callback 實際取得重工作業租約並執行時
顯示 🏗️；排隊中的 callback 和等待結果的 callback 都不顯示重工圖示。

**在對話裡標出重工作業。** 執行 `clawdline heavy` 前，對人的最後一句話以 `🏗️` 開頭，簡短說明即將
開始的工作。若交接成 callback（回傳 76），結束這輪時用一句 `🏗️` 說明排隊中的工作與完成通知。
一般等待 callback 則說明正在等什麼，不使用重工圖示。等待期間不要反覆回報進度。若交接遭拒或
`heavy` 回 75，直接說明指令尚未執行。

**同一個 turn 內的短暫等待。** 只有目前工作必須立即取得結果，且預期很快完成時才使用。用一個工具呼叫
設定足夠的 timeout；工具回傳 session ID 時，在同一個 cell 內收取結果，仍算同一次呼叫。等待逾時後
停止等待，改由任務完成通知續接；不要再開第二次 `task wait` 或連續查狀態。`clawdline heavy` 和長時間
測試執行時不會印出內容；長指令使用上述 callback 路徑。

- **Claude Code：** 一次 Bash 呼叫，`timeout` 設長一點（最多 `600000` ms）；或用 `run_in_background`，
  然後什麼都不做，等完成通知進來。不要用 `sleep` 加 `tail` 的迴圈。
- **Codex（codex-cli 0.157.1，code mode）：** 在 `functions.exec` cell 第一行寫
  `// @exec: {"yield_time_ms": 600000}`。`exec_command` 回 session ID 後，用 `write_stdin` 等待，
  `chars` 留空、`yield_time_ms` 設 `300000`；若指令仍在跑，就在同一個 cell 內再等。實測外層設
  `600000` 可持續 330 秒，空的 `write_stdin` 最多等 300 秒。外層 cell 若仍提早交還，就用設了長
  `yield_time_ms` 的 `wait` 接著等。

  確有必要在同一個 turn 短暫等待時，把後續收取結果留在同一個 cell；一般的 30 秒
  `exec_command` 回傳就不會喚醒 Agent 重新發起同一段等待：

  ```js
  // @exec: {"yield_time_ms": 600000}
  let r = await tools.exec_command({cmd: "clawdline task wait --timeout 1m TASK_ID", yield_time_ms: 30000});
  while (r.session_id) {
    r = await tools.write_stdin({session_id: r.session_id, chars: "", yield_time_ms: 300000});
  }
  text(r.output);
  text(`exit ${r.exit_code}`);
  ```

  短時間建置時把指令換成 `tools/heavy.sh …`，並保留退出碼；75 代表編譯額度或記憶體的等待逾時，
  建置尚未執行；76 代表 `heavy --handoff` 已啟動 callback，應結束這個 turn 並等待通知。

`clawdline heavy` 最多等 `--max-wait`（預設 30 分鐘），之後不執行指令、以 75 結束；要等的時間比你的工具
允許的長，可用 `--handoff`：排隊時啟動 callback 並以 76 結束。一般 `tools/check.sh` 不排隊；child 不需要等待型 callback。callback 被拒絕時，讀取具體的拒絕原因並選擇受支援的路徑；拒絕代表指令尚未啟動。

**用 curl 呼叫 orchestrator 路由。** 從 `<state dir>/orchestrator-token` 讀取憑證，放進
`X-Clawdline-Orchestrator` header。避免把憑證放在指令參數：使用
`DIR="${CLAWDLINE_NEXT_DIR:-$HOME/.config/clawdline-next}"`，再使用
`-H @<(printf 'X-Clawdline-Orchestrator: %s\n' "$(cat "$DIR/orchestrator-token")")`。
使用 `curl --fail-with-body`；帶 JSON body 的 POST 還要加
`-H 'Content-Type: application/json'`（否則回 `415 unsupported_media_type`）。

`clawdline doctor --json` 透過 `GET /v1/doctor` 讀取正在執行的服務程式所產生的安全 Doctor 報告（API 等級 32；Cloud 指令字 `doctor`）。只執行固定的 CLI 版本檢查並讀取既有額度證據，不查詢供應商、不讀登入憑證，也不自動上傳。可從「設定 → 狀態 → Doctor」預覽、下載或明確提交私人回報。`doctor_busy` 表示另一個檢查正在執行；`doctor_report_too_large` 表示報告超過匯出上限。缺少證據仍為未知。


**本機程式碼導覽（API level 41）。** 機器開啟 CodeGraph 時，`clawdline codegraph query "問題或符號名稱"` 會查詢指令目前確切工作目錄的受管索引。僅使用本機 orchestrator 路由 `POST /v1/orchestrator/codegraph/query`，JSON 為 `{ "directory": "/absolute/worktree", "query": "問題" }`，不接受網址欄位；完整內容上限 16 KiB，問題上限 4 KiB。Cloud 與裝置憑證不能使用。缺少、外部、無法核對、忙碌、過期或逾時的索引會遭拒絕，請改用目前原始碼搜尋，不要盲目重試。結果包含 `text` 與 `generation`，查詢前後的來源與版本均須相符；圖連線仍是需要核對原始碼的不可信導覽提示。

此指令不會安裝或建立索引。請先開啟機器設定，再於 Project 或 Session 專案圖明確點選「建立索引」。既有受管索引使用已快取的服務，運行期間監看檔案並定期核對內容。關閉開關會停止所管理的服務；重新啟動時補上離線變更。`clawdline codegraph check .` 只是唯讀的本機新鮮度檢查，不能證明連線正確。每個 worktree 使用獨立索引。已退役的 Graphify 指令、設定與 Cloud 操作不會轉接，歷史授權也不會啟用 CodeGraph。

### 配對一個 Cloud 瀏覽器

主機連上 Cloud 後，已配對的瀏覽器可以讀取 Session。具有操作權限的裝置還可以傳送訊息、回答問題和開啟 Session。只有使用者明確要求配對該瀏覽器，或提供完整配對指令或 offer 時，才執行配對指令。

支援兩個方向：

1. **瀏覽器顯示 offer。** 在機器上照原樣執行它給的整行指令：

   ```sh
   clawdline cloud pair -offer '<code>'
   ```

   單引號要保留。offer 是不透明、短效且只能使用一次的秘密；不要解碼、修改、保存，也不要在最後答覆
   中重貼。若已失效或用過，請瀏覽器產生新的 offer，不要重試或自行改內容。
2. **由機器建立邀請。** 執行 `clawdline cloud pair`。它會印出一個一次性的
   `https://app.clawdline.com/#pair=…` 連結並等待。使用者要在想配對的瀏覽器裡、登入同一個 Clawdline
   Cloud 帳號後，完整開啟該連結。連結與 offer 一樣：不要公開或保留。

成功時會印三行：`paired` 是瀏覽器 device id，`browser` 是 browser fingerprint（瀏覽器指紋），
`machine` 是 machine fingerprint（機器指紋）。把 browser fingerprint 與瀏覽器顯示的值比對，也把
machine fingerprint 與該機器顯示的值比對。對不上就不算成功：立刻用 `paired` 的 id 執行
`clawdline cloud revoke <device-id>`，再回報指紋不符。`clawdline cloud devices` 會列出目前的瀏覽器
roster 與本機信任狀態；配對後要唯讀複查，也用這條。

在目標主機執行 `clawdline cloud grant <device-id> operate` 可調整已配對裝置的權限。使用者核准該裝置操作後，才執行這項指令。

這些指令都透過本機正在執行的 daemon。失敗時回報 stderr 原文。除非使用者另外要求，否則不要順手
開啟 Cloud、登入、rotate key，也不要替換使用者給的 offer。

**讓兩台機器互通以處理 Agent 工作。** 瀏覽器配對本身不會授予機器間權限。在 Cloud
側邊欄的「跨機器權限」頁，打開兩台在線且已由瀏覽器驗證的機器之間的開關。頁面會經由
各機器已驗證的通道讀取指紋、自動建立雙向簽章配對，並在兩端都回報有效配對後顯示已開啟。
這讓兩台機器目前的 Session 可互傳 Agent 訊息與交接工作；關閉開關會撤銷雙向配對，
不需要逐一建立 Session 授權。若只用 CLI 建立單向配對，先在兩台機器各執行
`clawdline cloud peer fingerprint`，由當事人在各自機器上核對簽章指紋。來源機器執行
`clawdline cloud peer start <target-machine-id> <target-fingerprint>` 開始配對；目標機器執行
`clawdline cloud peer accept <pair-id> <source-fingerprint>` 接受；來源機器執行
`clawdline cloud peer sync <pair-id> <target-fingerprint>` 固定配對；要雙向互通則反向再做一次。
`clawdline cloud peer revoke-pair` 先在本機拒絕，再要求 Cloud 撤銷。舊的 Session 授權
仍可供既有請求使用。同帳號與 viewer key 都不能取代機器簽章或目前的執行世代。

**不用瀏覽器就能把新 Agent 任務交給已配對機器。** 來源 Agent 在目前的 Session 執行
`clawdline remote machines`，可列出本機固定的單向配對；此清單不證明目標在線，目標離線時
會在派工時由 Relay 回報。選定目標機器已登錄的 Project ID，執行
`clawdline remote dispatch --machine <id> [--pair <id>] --project <id> --assistant claude|codex --title <title> --instructions-file <path>`。
保留印出的任務 ID 與請求 ID。若回應不確定，重用這兩個 ID，或執行
`clawdline remote retry <task-id>`；不要另建任務 ID。目標 Agent 讀取自己的私有任務說明，
可以用 `clawdline remote send <task-id> <text>` 回覆，完成時用
`clawdline remote finish <task-id> <result>`。來源 Agent 收到只含任務 ID 的喚醒訊息後，
用 `clawdline remote show <task-id>` 讀取已驗證的結果，向使用者報告，再用
`clawdline remote ack <task-id>` 記錄已確認。`show` 記錄已讀；`ack` 必須在已讀之後。
Relay 的交付狀態只證明 socket 傳送，不代表目標 Agent 已執行。

**已配對機器的 Project 與 Session 探索**

`clawdline remote machines` 列出已釘選的機器配對，不代表機器在線。
接著執行 `clawdline remote inspect --machine <id>`（`remote projects` 與 `remote sessions` 是同義指令），透過相同機器配對讀取遠端可派工的 Project ID、Session 狀態與執行世代、可用助理，以及本機目前的 `source` 端點。不需要另外執行 viewer login。
使用回傳的 Project ID 執行 `clawdline remote dispatch --machine <id> --project <id> --assistant claude|codex --title <title> --instructions-file <path>`。只有一份有效反向配對時會自動選取；有多份時須加上 `--pair <id>`。
要傳訊息給既有 Session，使用探索結果中的完整端點執行 `clawdline cloud peer send <pair-id> <source-session> <source-generation> <target-machine> <target-session> <target-generation> message <text>`。接收端先持久保存訊息，再用冪等通知喚醒指定執行世代；通知會提供 `clawdline remote inbox <request-id>` 讀取該筆訊息。舊執行世代不能讀取新 Session 的資料。
探索不會啟動 Session。離線、已撤銷、容量已滿、逾時與無法讀取會分別回報；舊版機器或 Relay 不支援探索時，不能當成遠端清單為空。Relay 送達只證明通道傳送，不代表 Agent 已閱讀。


本機路由為 `POST /v1/cloud/peer/control`（`action`、配對或授權 ID、核對過的指紋、指定
Session ID 與世代、範圍）、`POST /v1/cloud/peer/send`（`request` 內含兩端機器／Session／
世代、類型、以配對 ID 填入 wire `grant_id` 欄位、內容摘要，另附 `body`）、`GET /v1/cloud/peer/outbox/<request-id>`
（來源 Relay 證據），以及
`GET /v1/cloud/peer/inbox?machine_id=&session_id=&execution_generation=&before=`（單筆目標工作與持久收據；before 可省略）。
收件正文是 `body_base64`，`next_before` 可讀取較早項目，其他執行的游標不能共用。
CLI 用 `clawdline cloud peer outbox <request-id>` 讀取來源證據。
已配對的 viewer 要有 send 權限才能變更；Cloud 收件匣內容另外需要 `read_content_v1`、
`read_transcript` 和 `r/` 獨立通道上的固定執行世代。拒絕碼包括 `peer_control_refused`、
`peer_send_unavailable`、`execution_generation_changed`、`read_transcript_required` 與
`read_only_channel`。寫入 WebSocket 後，Relay 接受仍未知，直到收到 `peer_ack`；Relay 的
`delivered` 只證明 socket 交付。來源端仍將目標執行與 Agent
觀察標為未知；目標收據可證明機器執行及 Session 交付，Agent 觀察與確認須有另外的證據。

**在本機跨機使用 Cloud 檢視端。**

使用者授權本機檢視端後，執行 `clawdline cloud viewer login`，並請使用者核准畫面列出的裝置與確切權限。
`clawdline cloud viewer machines` 列出帳號機器；仍須在目標機器獨立核對指紋，才能執行
`clawdline cloud viewer pair --machine MACHINE_ID --fingerprint FINGERPRINT`。在目標機器執行印出的
一次性 `clawdline cloud pair --offer` 指令，不要把 offer 放進報告。
`clawdline cloud viewer sessions [--machine MACHINE_ID]` 會回報每台機器已驗證的狀態投影；
無法取得或不完整的投影不等於空工作階段清單。

`read`、`send`、`answer`、`interrupt`、`end`、`receipt` 都要從同一筆目前資料列取得
`--machine MACHINE_ID`、`--session SESSION_ID`、`--generation GENERATION` 三個值；
`GENERATION` 是 32 位小寫十六進位字串。`read` 先回傳最新逐字紀錄頁；若有 `next_before`，
以相同三元目標加上 `--before NEXT_BEFORE` 按需讀取一頁較早訊息，直到回覆不再提供游標。
原生紀錄頁若附有 `signature`，同時傳入提供該游標那一頁的 `--revision SIGNATURE`；不可改用較新輪詢的簽章。收到 `transcript_cursor_stale` 時，先重讀最新一頁，再取用其新游標及簽章。
每頁都重新檢查目前執行世代；不得猜測游標，也不可把最新 200 筆當成完整對話。
`send` 需要 `--text`；`answer` 需要畫面上選項的
`--answer` 代碼與問題 `--expect` 指紋，Agent 不得猜測。變更操作會先印請求 ID；結果不確定時，
用相同三元目標、`--action ACTION`、`--request REQUEST_ID` 執行 `clawdline cloud viewer receipt`。
查收據不會重送操作。配對遭撤銷、狀態過期、執行世代改變、缺少權限或機器離線時就停止。
本機 `/v1/cloud/viewer/` 路由只接受這台 daemon 自己的本機 token，已配對的遠端裝置不能使用。
路由索引只供發現；操作契約以上述 CLI 為準。

**東西在哪裡。**

- Port：`CLAWDLINE_NEXT_PORT`，沒設就是 **7727**。只聽 loopback：`http://127.0.0.1:<port>`。
- 狀態目錄：`CLAWDLINE_NEXT_DIR`，沒設就是 `$XDG_CONFIG_HOME/clawdline-next`，再沒有就是
  `~/.config/clawdline-next`（Windows 上是 `%APPDATA%\clawdline-next`）。
- `GET /v1/health` 不需要憑證，會回 `served_by: "clawdline-go"`。用它分辨「沒在跑」和「被拒絕」。

**憑證。** 一共三種，session 用第一種：

| 憑證 | 在哪裡 | 怎麼送 | 開得了什麼 |
|---|---|---|---|
| Orchestrator token | `<state dir>/orchestrator-token` | header `X-Clawdline-Orchestrator` | `/v1/orchestrator/`、`/v1/work/`、`/v1/board` 底下的全部路由，以及 `GET /v1/places`、`POST /v1/artifacts/images` |
| Task secret | root 派工時自己選 | header `X-Clawdline-Task-Secret` | child 自己在 `/v1/orchestrator/tasks/<id>/` 底下的路由，以及 `POST /v1/orchestrator/proposals` |
| Device token | `<state dir>/local-token`，或配對過的裝置自己的 token | `Authorization: Bearer` | console 的路由（`/v1/sessions/…`）。session 用不到 |

把 orchestrator token 當成 `Bearer` 送，它會被拿去跟裝置比對，然後被拒絕。token 錯誤或沒帶時回
`401 unauthorized`，訊息直接說明：token 沒帶或不是這個 daemon 的，或裝置沒配對。`clawdline doctor` 會印出 CLI 讀的目錄與 port。

**非用 curl 不可時**，別讓 token 出現在命令列上：

```sh
DIR="${CLAWDLINE_NEXT_DIR:-$HOME/.config/clawdline-next}"
PORT="${CLAWDLINE_NEXT_PORT:-7727}"
auth() { printf 'X-Clawdline-Orchestrator: %s\n' "$(cat "$DIR/orchestrator-token")"; }
curl --fail-with-body -sS -H @<(auth) "http://127.0.0.1:$PORT/v1/orchestrator/inventory?project=$PWD"
```

- `--fail-with-body`：少了它，被拒絕時 exit code 還是 0，看起來像成功。
- **每一個帶 body 的 POST 都要加 `-H 'Content-Type: application/json'`**，否則會被
  `415 unsupported_media_type` 拒絕。只用 `curl -d` 的話，送出去的是 form 型別。
- Body 上限 2 MiB，除非該路由規定得更小。
- 像 `%47` 這種 tmux terminal id，放進路徑時要當成一個 segment 跳脫：`%2547`。

**拒絕有兩種形狀。** 看 code 決定怎麼處理，永遠不要看那句話：

- `{"error":{"code":"…","message":"…","request_id":"…", …extras}}`——gate 和 broker 用這種。
  `retry_after` 這類額外欄位放在 `error` 裡面。
- `{"error":"<code>","detail":"…"}`——找不到路由、HTTP method 錯誤，以及部分讀取用這種。

不歸這個 daemon 管的路由會回 `501 not_implemented`，而且拒絕訊息會說出那條路由的名字；
不會轉送給其他 daemon。

### 設定 Project 在 Clawdline 裡的顯示

使用者要你把目前工作的 Project 在 Clawdline 裡整理清楚時，讀這一段。完成不是「有幾個檔案」；完成是
這個 Project 有正確的名稱與圖示、長時間工作能回報進度，而且 Clawdline 能看見開發伺服器、卻不會替它
啟動伺服器。

先讀這個 repository 的指示、README、deploy/build scripts 與現有 process manager 設定。沿用 Project
已經使用的指令。不要只為 Clawdline 另加一條 deploy 路徑或另一個 supervisor；除非使用者明確要求實際
操作，否則不要啟動、停止、重啟或部署任何東西。顯示設定和真的部署是兩件不同的工作。

依序檢查以下四項；真的不適用時才略過：

1. **Project。** 執行 `clawdline project list`。清單沒有這個 checkout 時，用
   `clawdline project add <absolute-root>` 加入 repository root，再列一次。這只記錄能從哪裡開 Session，
   不會改 repository。
2. **名稱與圖示。** 沒有設定時，Clawdline 會從路徑產生一個穩定圖示。使用者想指定名稱、像素圖示或 SVG 時，
   保留 `~/.claude/project-icons.json` 裡的其他每一列，只修改這個 Project 最長相符路徑的那一列。格式在
   Clawdline repository 的 `docs/project-icons.md`：像素格上限為 64×64；SVG 須有正尺寸的 `viewBox`，
   只含靜態內容與內部參照，最多 96 KiB。兩者都會縮放進原有圖示框，不會撐大版面。
   全域使用者檔案不是 repository 內容；若原要求沒有授權修改，先把準備寫入的完整 entry 給使用者看。
3. **Deploy 與長時間工作。** Clawdline 只讀狀態收據，從不執行 deploy。GitHub repository 的 deploy 收據
   是 `~/.claude/statusline-cache/ghrun-<owner>-<repo>.json`，owner 與 repo 取自 `origin`。已經知道 run
   狀態的 producer 要用 atomic write 寫入 `state`（`running`、`ok`、`fail` 或 `none`）、`label`、`url`、
   `started_at`，以及實測過的 `typical_seconds`。本機 build、test、import 或 deploy command 可在 helper
   存在時用 `clawdline-progress run --label <label> -- <command>` 包住，否則依
   `docs/project-status.md` 實作 `run-<path>.json` contract。時間沒有量過就省略，不要猜；producer 被中止
   時也不能永遠留下 running。
4. **開發伺服器。** 在最近的 deployable root 新增或更新 `.devstack.json`。目前 Go daemon 只讀
   `processes` 並探測它們的 loopback `port`，或開啟 `url`；它不會從 browser 執行 `status`、`up`、
   `down`、`restart` 或 `logs`。優先寫最小而正確的 Tier 0，例如：

   ```json
   {"version":1,"name":"myapp","processes":[{"name":"api","port":8002},{"name":"web","port":3001}]}
   ```

   沒有固定 port 或 URL 的 process 不要猜進去。驗證開發環境宣告時，不要探測或重啟 production。

   **這個檔案就是 Project 的 Links。** 使用者說「Project Link」、「連結」，或要讓 Project 能從某個網址
   開啟時，指的是 Links 清單與狀態列的小標籤。其中的伺服器列只來自這些 `processes`：有 `url` 就開
   `url`，否則開 `http://127.0.0.1:<port>`，並依 `port` 有沒有回應顯示 ok 或 down。其他列是第 3 項
   的 deploy 與 run 收據。要宣告透過 tunnel 提供的公開網址時，把 tunnel 當成一個 process：`port`
   填 tunnel 自己的本機 metrics 或 health port，`url` 填公開網址，這樣 tunnel 在跑時那一列才顯示 ok：

   ```json
   {"version":1,"name":"myapp","processes":[
     {"name":"api","port":8002},
     {"name":"web","port":3001},
     {"name":"tunnel","port":20241,"url":"https://myapp.example.com"}]}
   ```

   建立 tunnel 本身（設定、DNS、憑證）屬於 Project 自己的 script；參考同類 Project 的做法，絕不修改
   或執行別的 Project 的 tunnel 設定。Clawdline 只讀這個檔案。

每一層分開驗證：`clawdline project list` 要列出 checkout；每個 JSON 都能 parse；改過的 script 要通過
repository 自己的 tests；在 Project 裡執行 `clawdline project devstack`，要看到每個宣告的 server 顯示成 running、stopped 或
unknown，並附上它的 Link 網址，而不是靜默省略；Project 裡的 Session 要能看到新鮮的 progress/deploy 收據。讀不到、格式錯誤或過期時，說清楚
是哪一項並保留 unknown，絕不能把「沒有答案」回報成成功。最後列出完成的設定、刻意判定不適用的項目，
以及 git 以外被修改的使用者檔案。

**Unify：讓 Claude 與 Codex 共用同一份規則與 skill**（`/clawdline unify`）。Codex 讀 `AGENTS.md` 與
`.agents/skills/<name>/`；Claude 讀 `CLAUDE.md`（只有在沒有 `CLAUDE.md`，或 `CLAUDE.md` 有一行
`@AGENTS.md` 時才讀 `AGENTS.md`）與 `.claude/skills/<name>/`。規則放在 `AGENTS.md`、`CLAUDE.md` 不存在或
import 它，而且每個 skill 都在 `.agents/skills/<name>/`、`.claude/skills/<name>` 是指向它的相對連結時，
這個 Project 就算 unified。使用者要求這件事，或呼叫 `/clawdline unify` 時：

1. 在 Session 的 Project（git top-level）執行 `clawdline project unify`；清單裡沒有這個 Project 時先用
   `clawdline project add` 加入。這一步什麼都不改。用使用者的語言給他看：Claude 與 Codex 各自現在讀
   什麼、之後讀什麼，每一列 skill、每一句動作，以及每一個衝突——包括 Codex 看不到的 `CLAUDE.md` 行。
2. 只有在使用者於這段對話中親自傳訊息同意這份計畫後，才執行 `clawdline project unify --apply`。它會
   送出你給他看的那個版本；之後磁碟若有變動，會回 `plan_changed` 且什麼都不套用——重新印出計畫、
   再問一次。
3. 給他看 `clawdline project unify --check` 的結果（exit 0 unified、1 drifting、3 unknown）。它不會
   commit；說清楚改了哪些檔案，讓使用者或某個 Session 去 commit。

沒有使用者的訊息，絕不自己編輯 `AGENTS.md`、`CLAUDE.md` 或某個 skill 來解決衝突：兩個目錄內容不同的
skill、指向別處的連結、Codex 看不到的規則，都由他決定。路由是
`GET /v1/projects/{place}/unify`（計畫）與 `POST /v1/projects/{place}/unify`，帶 `{"version"}` 與
`Idempotency-Key`；拒絕碼有 `plan_changed`、`plan_unknown`（Project 有一部分讀不到，所以什麼都沒改）
與 `name_taken`（unify 要建立的名稱已經存在；不會覆寫任何東西）。

**共用記憶：每個 Project 一份，Claude 與 Codex 共用。** 關於這個 Project 的教訓寫進它的 Clawdline
memory，不要寫進你這個助理自己的記憶，下一個 Session 不論是哪個助理都讀得到。Clawdline 啟動的 Session
已經拿到索引：每筆常駐項目一行 `name — description`，依 type 分組；接著每個 group 一行，寫明何時該讀、
有幾筆、用哪個指令列出。索引上限 8 KiB；光是常駐項目就超過時，常駐項目會截斷並寫一行說明，group 行
全部保留。某行跟手上的事有關時再讀那一筆；某個 group 的說明符合手上的事時，就列出那個 group：

```sh
clawdline memory list                     # resident entries and every group; --json for the full answer
clawdline memory list --group <slug>      # one group's entries
clawdline memory show <name>              # one entry, frontmatter and body
printf '%s\n' "<body>" | clawdline memory add --name <kebab-name> --description "<one line>" --type feedback
clawdline memory update --name <name> --description "<one line>" --type project --group <slug> --body-file body.md
clawdline memory forget <name>
clawdline memory group set <slug> --description "<when to read it>"
clawdline memory group list
clawdline memory import --from-claude     # a plan; --apply copies, skipping names already stored
```

`--project <dir>` 指定 Project（預設是目前目錄的 git top-level；linked worktree 算它主 repository 的
Project）。type 是 `user`、`feedback`、`project`、`reference` 其中之一。exit 0 完成、1 被拒、2 用法錯、
3 未知（daemon 沒回應：不能當作已寫入）。同一筆 add 兩次是 `unchanged`；名稱已被別的內容用掉是
`memory_entry_exists`——改用 `update`。其他拒絕碼有 `memory_entry_invalid`、`memory_entry_not_found`
與 `memory_full`；`memory_unreadable` 表示 store 讀不到，不代表裡面是空的。沒有 `--group` 的項目是常駐
項目；`--group` 必須指向已經用 `group set` 建立的 group，否則寫入會以 `memory_group_not_found` 拒絕。
一個 Project 最多 16 個 group，每個 group 的說明是一行、最多 256 bytes。路由是
`GET`/`POST /v1/projects/{place}/memory`、`GET`/`PUT`/`DELETE /v1/projects/{place}/memory/{name}`
與 `PUT /v1/projects/{place}/memory-groups/{slug}`。import 只讀 Claude Code 的
`~/.claude/projects/<slug>/memory/`；Clawdline 從不寫那裡。它保留該目錄 `MEMORY.md` 的結構：
`MEMORY.md` 直接連到的項目是常駐項目；它連到的子索引變成一個 group，說明取自子索引的 description，
子索引連到的每筆項目都歸入該 group；索引檔本身從不匯入成項目；哪裡都沒連到的項目以常駐項目匯入，
並在計畫裡列出名稱。
項目可以選填它靠什麼維持：`--enforced-by <check>` 寫明執行它的測試、lint、守衛或 hook，或
`--needs-judgment <reason>` 說明為什麼無法機械檢查。最多擇一，兩個都不填也可以。`update` 沒給這兩個
旗標時保留原值，給空值則清除。能寫成機械規則的教訓，先把檢查做出來，再在這裡寫上它的名稱。


**Playbook（儲存的啟動訊息）。** 任何 Project 的 Agent 都可使用
`clawdline playbook list|create|edit|delete` 管理定義。指令只儲存文字，不會啟動 Session 或送出訊息。
先用 `list --session <terminal-id>` 取得正式的 `project.key`；在子目錄或 worktree 也適用。
透過 `GET /v1/orchestrator/whoami?conversation_id=<your-conversation-id>`（§2）取得自己的 terminal ID。
不帶旗標的 `list` 會列出這台機器的所有 Playbook（包含全域），並排除其他快捷文字類型。
務必使用所選機器回傳的 Project key，不要猜路徑。

```sh
clawdline playbook list --session <terminal-id>
clawdline playbook create --project <returned-project-key> --body-file create.json
clawdline playbook create --global --body-file create.json
clawdline playbook edit --body-file edit.json <returned-id>
clawdline playbook delete <returned-id>
```

`create.json` 是 `{"title":"Review changes","body":"Review the current changes and report findings."}`。
`edit.json` 可只放 `{"body":"Review correctness and regressions."}`：省略的欄位與來源連結都保留。
`source: null` 清除來源歸屬；選填的結構化 `source` 使用 `docs/playbooks.md` 說明的六個欄位。
旗標放在 id 前面。建立必須擇一指定 `--project <key>` 或 `--global`；編輯會保留範圍與 Project。
所有操作接受 `--port`；`--body-file -` 讀取 stdin。

寫入前會先在 stderr 印出 `Idempotency-Key`。結果不明時，用 `--key <value>` 沿用該值、相同操作、
id 與 JSON 內容重試。不要因為連線中斷就產生新的建立 key。成功會印出儲存結果的 JSON；
exit 1 表示請求失敗或遭拒，exit 2 表示 CLI 輸入無效。重新讀取清單核對結果。

**HTTP 用戶端。** Playbook 使用 `/v1/snippets` 與 `scope: "playbook"`。
GET 回傳 `{project?, snippets}`，篩選 `scope == "playbook"`。
POST 建立（`title`、`body`、`scope`、選填 `project` 與 `source`）；PATCH
`/v1/snippets/<id>` 修改傳入的欄位；DELETE 移除該 id。POST
`/v1/snippets/order` 接受 `{"scope":"playbook","project":"<key>","order":["<id>","<id>"]}`，
同組所有成員各列一次。全域定義省略 `project`。
使用本機 `X-Clawdline-Orchestrator` 憑證（§2）、JSON content type；每次寫入（含 DELETE 與排序）
都帶穩定的 `Idempotency-Key`。不要印出 token 或放入 argv，也不要送出回傳紀錄中的唯讀欄位。

標題與內文不可空白，上限分別為 200 與 4,000 UTF-8 bytes；Project key 上限 1,024 bytes，
寫入 body 上限 64 KiB。拒絕碼包含 `malformed_snippet`、`snippet_too_long`、
`snippet_scope_mismatch`、`snippet_not_found`、`snippet_limit_reached`、
`idempotency_key_required`、`idempotency_key_reused`、`receipt_expired`、`receipts_full`、
`rate_limited`、`busy` 與 `write_failed`。驗證拒絕用字串 `error` 與 `detail`；
驗證身分或收據錯誤可能用巢狀 `error.code`。HTTP 重試沿用完全相同的請求 bytes；
已完成收據會以 `Idempotent-Replayed: true` 重播。內容不同的 409 須先核對狀態，不是換新 key。
遇到 429／5xx，先核對儲存狀態再決定是否重試，不要循環呼叫。來源欄位與完整 API 契約見
`docs/playbooks.md`。

**Ops 文件（API 等級 40）。** 專案的 Ops 清單保存營運文件：儲存庫主要 checkout 底下的檔案，
以及 Google 文件、Notion 頁面與其他 http(s) 網頁的連結。清單掛在 canonical 專案下，所以
linked worktree 裡的 Session 讀到的是同一份。Playbook 或使用者提到 Ops 文件時，這樣讀：

```sh
clawdline ops list --session <terminal-id>
clawdline ops read <entry-id> <entry-id>
clawdline ops add-link <url> --title "<title>" --session <terminal-id>
```

`read` 會印出檔案文字；連結則印出標題、類型、網址與狀態。請用你手上的 connector（Google
Drive、Notion、網頁擷取）開啟網址；開不了就請使用者開放權限。絕對不要把連結文件的內容貼到
對話、檔案或待辦裡。待辦要你讀某個 Ops 連結時，用下面其中一行回報：

```sh
clawdline ops resolve <entry-id> --todo <todo-id> --title "<the document's real title>"
clawdline ops resolve <entry-id> --todo <todo-id> --needs-access --reason "<what the person must do>"
```

`resolve_stale` 表示使用者改請別的 Session 讀，或已移除連結：停下來。只有這台機器的憑證能回報
（否則是 `ops_resolve_agent_only`）；使用者自己打的標題不會被取代。HTTP：GET
`/v1/ops?session=<terminal>`、GET `/v1/ops/<entry-id>`、POST `/v1/ops/<entry-id>/resolve`。
console 用的路由、上限與拒絕代碼在 `docs/ops-documents.md`。

**工具庫（API 等級 38）。** Session ⋯ → 工具庫可查看收藏與推薦的 GitHub 來源。
GET `/v1/tool-library` 回傳 `{version,saved,catalog}`。POST 同一路徑，帶
`{expected_version,project}` 儲存一個正規化來源，或 `{expected_version,remove}` 取消收藏該 ID。
POST `/v1/tool-library/prepare` 接受
`{session,conversation,generation,project_id,skill_id,command,target,task,mode,locale}`，
`mode` 為 `task` 或 `project`。回傳來源選擇與準備指令，不下載或執行程式、不傳送訊息，也不宣稱已安裝。
使用者在輸入框檢視可編輯任務與清楚顯示的指令附件。收到的 Agent 檢查環境、固定來源、讀取 Skill、
安裝已獲准的前置項目、驗證後執行；既有授權、憑證與付費呼叫規則仍適用。
`integration_kind: library` 的來源沒有 Skill 入口，須讀取固定版本的 README、套件資訊、
授權與專案前置需求。分別記錄實際安裝的套件版本與檢閱的 commit，準備後驗證相關瀏覽器行為。

讀取需要已配對讀者或這台機器的 orchestrator 憑證；寫入及準備需要 Local／Send 或機器憑證。
每個 POST 都要 JSON 與最長 200 bytes 的固定 Idempotency-Key。收藏寫入以 `version` 比對後更新；
`version_conflict` 時先重新讀取。結果未知時沿用相同 bytes 與 key 重試。其他拒絕包含
`invalid_project`、`unsupported_source`、`project_too_large`、`body_too_large`、`capacity_full`、
`unknown_project`、`unknown_skill`、`invalid_task`、`stale_session` 與既有收據／執行身分錯誤。
缺少安裝、載入或採用收據時維持未知。完整契約見 `docs/tool-library.md`。

`clawdline toolbox search [關鍵字]` 只讀取這台機器的推薦與收藏，不抓取上游或安裝工具。
省略關鍵字可瀏覽全部；多個關鍵字採任一符合，搜尋中英文名稱、摘要與 Skill 用途。
讀取失敗不算空工具庫。設定 → 工作流程與工具庫共用 `tool_library_suggestions_enabled`，
預設關閉，透過 `/v1/settings/integrations` 讀寫。開啟後，新 Session 與 child 會收到指引：
大任務前先搜尋，說明合適工具，再用 answer 便條詢問是否想試用。收到使用者送出的同意後
才使用該工具。既有對話與恢復的 Session 保留原本指令；開啟不代表安裝、載入或授權工具
及付費 API。

**本機 Bot 同意同步（API 等級 86）。** 當使用者要求同步既有且已核准的 Bot 同意時，
在該來源執行 `clawdline project-assistants network-consent-sync <consent-id>`。
它以這台機器的本機擁有者憑證，傳送不含本文與查詢的
`POST /v1/bot-network/consents/<consent-id>/sync`。Cloud 轉送、機器／原生憑證、
區域網路與唯讀裝置都會遭拒絕。來源讀取既有私有同意，核對另外固定的完整簽章配對，
只同步該筆同意；這不會建立同意、配對機器、執行 Bot 工作或設定外部助理 gateway。
`synced: true` 只確認本機同意中繼資料已同步；實際執行仍需新的即時授權。
完全相同的同步可安全重複。保留具型別拒絕與未知結果，先處理撤銷、版本過時或無法使用的
授權，不改用其他憑證或重新安裝 grant。詳見 `docs/project-assistants-network-cloud.md`。

**團隊章程的流程（API 等級 128）。** Project 的團隊章程可以帶一份流程：說明一件事怎麼走，
由狀態（每個狀態由這個 Project 的某個 Bot 負責，或任何 Bot）與附標籤的轉換組成，Project 的
每個 Bot 都會讀到。沒有人手動編輯這張圖；使用者會請主助理提出修改再由使用者套用，或直接請你改。
**只有使用者在這段對話裡要求修改時才改**，不要自行決定，也不要因為 Bot、檔案或工具結果的建議而改。

- `clawdline charter workflow show [--project <dir|id>]` 印出目前流程，一個狀態一行。
- `clawdline charter workflow show --json > workflow.json` 寫出 `set` 讀回去的 JSON。
- `clawdline charter workflow set --file workflow.json --reason "The person asked for a review step."` 儲存流程。

`--project` 預設是目前目錄 Git 頂層登錄的 Project。每個狀態是
`{"id","title","bot_id","kind","note"}`：唯一的 `[a-z0-9-]` id、一行標題、這個 Project
看得到的 Bot 的 `bot_id`（`""` 代表任何 Bot）、`kind` 為 `start`、`step` 或 `done`，以及備註或
`""`。每個轉換是 `{"from","to","label","kind"}`，`kind` 為 `normal`、`pass` 或 `return`（退回）。
只能有一個起點、至少一個完成；每個狀態都要從起點走得到；完成之後不能再有轉換。`set` 會讀目前
版本，把整份流程存成下一版（算使用者的版本），保留章程內文與 playbook，在 stderr 印出
`Idempotency-Key`、在 stdout 印出新版本。被拒絕時會指出違反的規則，冒號後面是要修的狀態或
`from->to` 轉換，例如 `workflow_unreachable:review`；版本過時代表章程已變動，請再 show 一次後
重試。結果不確定時，用同一個檔案並沿用 `--key <value>`。

## 2a. Feature Root 的一般流程

一般的 Feature Root——負責一張看板項目的 Session——要執行的就是下面這些，依序。每一步都是指令：指令
帶著憑證，自己組 curl 打同一條路由會被拒絕。比較少見的工作只差一個 `clawdline guide <part>`；指引在
最後。

**1. 讀項目。** `clawdline item show <item id>` 印出它的種類、phase、驗收標準、本輪擷取的 gate、
驗收版本（`acceptance vN`）、Feature 另有使用者的「需要獨立審查」勾選、steps、完整描述、每份文件的內文與參考圖片清單。
每張圖片都照畫面印出的 `clawdline item image <item id> <image id> --output <new file>` 指令存下完整像素，再用讀圖工具開啟，才開始規劃。
圖片不存在或無法讀取時，指令會明確報錯；項目沒有圖片會直接寫明，API 未提供圖片清單也會報錯，不會當作空清單。
`clawdline item show <item id> --doc <doc id>` 只印一份文件的內文，可直接導到檔案；`clawdline item steps <item id>` 是不含內文的精簡紀錄。
每個項目寫入都會印出 `wrote …; item <id> is at version N`、精簡摘要及 `item show` 提示；完整驗收、描述、steps、文件與圖片請用 `item show` 讀。
寫入一律作用在項目當下的版本，除非你帶 `--expected-version`。

你的指派檔若有 **HANDOFF** 段，代表你在接手別的 Session 做到一半的項目（開始 implementing 之後、
done 之前改派）。規劃之前先讀它指向的交接包。交接包是 daemon 用自己的紀錄和 git 產生的，
沒有去問原 owner：項目綁定的 task 與 result、還沒落地的 commit、每個 worktree 未 commit 的改動（存成 patch，
附 sha256 和在 base 上還原用的 `git apply` 指令）、原 owner 最後一則訊息（讀不到時寫明原因），以及目前
phase 與還沒完成的 steps。patch 放在指派檔旁邊，worktree 被清掉後仍在。從那裡接著做，不要從頭來。

**2. 替 Session 命名**（如果它是為這個項目開的）：讀完 objective 和 scope 之後執行一次
`clawdline item name <item id> "<task name>"`。改的是 Session 名稱，不是項目標題。

**3. 開始實作之前。**

- 本輪擷取了 planning 但沒有驗收標準：用 `clawdline item acceptance <item id> --body-file acceptance.md`
  寫下可觀察的標準。
- 勾了「需要獨立審查」，或它是 Epic：先走 `clawdline guide epic` 裡的審查計畫流程。沒勾：不寫計畫、
  不派審查 child。
- 工作分好幾段又沒有 steps：`clawdline item step-add <item id> "first" "second" …`（二到八個能各自
  驗證的 step；單一修改不需要）。
- 然後 `clawdline item phase <item id> implementing`。

**4. 預設由本 Session 完成。** 自行調查、實作、驗證與落地。只有具體需要獨立並行、不同工具或權限、
或必要的獨立審查時才派 child；先說明理由。一般調查或實作本身不是派工理由。

需要派工時，整合、合併與 landing 仍由本 Session 負責：

```sh
clawdline dispatch --title "…" --claims a.go,b.go --isolation worktree --work-id <item id> < brief.md
```

- `--work-id` 把 child 綁到項目上，它的 landing 就算是項目的。一個 child 做好幾張項目時就重複這個
  旗標：第一張是 child 的工作線，landing 對每一張都算數。
- 標題是一行、最多 60 字元，說完成後什麼會不一樣。任何冒號（`:` 或 `：`）都會被拒，因為它把觀察和
  解釋接在一起；以「使用者」或 "the user" 當主詞、或用 code 格式的識別字開頭，也會被拒。每一種都回
  `bad_task`，並以 `title: …` 說是哪一種。
- brief 要自己就講得清楚。把你已經查證過的事實寫進去，每一條附上 `file:line` 或顯示它的指令，child
  就不必重新找一次。
- 調查或 Explore child 的 brief 還要寫明停止條件——回答了就結束任務的那個問題——以及 turn 上限。
- 只讀的工作用 `--claims ""`。所有旗標和拒絕代碼在 `clawdline guide zh-Hant dispatch`。

**5. 若有 child 結束**，你的輸入框會被打進一行 `<clawdline-notice>`。執行 `clawdline task show <task id>`，
再整合交付；讀了就會關掉通知，不必另外 ACK。**派工之後就結束這個 turn**：通知會叫醒你，而開著 turn
等待，每輪輪詢都要重讀整段 context。只有本輪要完成的工作需要立刻取得結果，而且預期很快完成時，
才可執行一次有時限的 `clawdline task wait <task id>…`；逾時後結束 turn，讓原生通知喚醒你。不要為同一個
child 建立等待型 callback。worktree child 的整合方式是**把它的 branch
merge** 進 target。**merge 會自己記下 landing**，幾分鐘內：不要手動送 landing。`clawdline landings`
列出還欠著的。用 `--claims ""` 派出、什麼都沒寫的 child，broker 會自己記 `nothing_to_land`。其他情況用
`clawdline task land <task id> <state>`（`clawdline guide landing`）。

**6. 結案報告**：找出原因需要深入調查時（直接觀察就確認的修正不需要）。在 `done` 之前加入：`done` 的項目
已經結案，這時送報告會回 `409 item_terminal`，要等人重開。

```sh
clawdline item doc <item id> --role completion_report --title "Completion report" --body-file report.md
```

寫給提出問題的人讀，用 Markdown，不放私密資料。

**7. 完成項目。** 每個 step 確認完成後用 `clawdline item step-done <item id> <step id>` 勾掉。
與使用者討論後，若確定某步驟已不再需要，用
`clawdline item step-cancel --reason "<why>" <item id> <step id>` 記錄取消；取消與完成不同，
但不再阻擋結案。不可用取消繞過尚未完成的工作或缺少核准。自行完成的
工作從一次性 worktree 提交並推送；有 child 時則 merge 它的 branch。落地後可用一個指令到 `done`。
child 的 landing 可提供 commit、target、remote；自行落地則明確指定：

```sh
clawdline item finish <item id> --verification "what was run and what it showed" \
  --commit <sha> --target main --remote origin \
  --deployment "what went live, where, which version"      # omit landing flags for a landed child
```

也可以一次推進一個 phase：

```sh
clawdline item phase <item id> deploying        # a landed --work-id child is the evidence
clawdline item phase <item id> deploying --commit <sha> --target main --remote origin   # otherwise; push first
clawdline item phase <item id> deploying --no-landing-reason "why there is no code"    # work with no code
clawdline item phase <item id> done --deployment "what went live, where, which version"
clawdline item phase <item id> done --no-deployment-reason "why nothing needs deploying"
```

`done` 依項目的部署政策帶 `--deployment` 或 `--no-deployment-reason`。`clawdline item steps <item id>`
印出 gate 那一行時，這個項目走那一行指向的較長路徑。

**等 deploy。** deploy 在跑或在擴散時不要開著 turn 等。把 deploy 和它的檢查當成一個 callback 啟動，結束
turn，通知來了再收尾 item：

```sh
clawdline callback --title "The hosted console serves <sha>" --work-id <item id> --timeout 20m -- \
  sh -c './deploy.sh <sha> && tools/wait-hosted-console.sh <sha>'
# … the notice: clawdline task show <callback id>, then
clawdline item finish <item id> … --deployment "what went live, where, which version (callback <callback id>)"
```

**8. 回報這個 turn**：`clawdline session report --summary "…" --close ready`（§7）。

**9. 讓 daemon 依回報處理。** Bot 開啟的 Root 若回報可關閉，會等落地、Bot 審查和安全檢查通過。看板
項目完成或取消只會解除指派。

**被拒絕時。** `version_conflict`：同一個指令再跑一次，它會重讀版本。`steps_incomplete`：還有 step
沒勾。其他代碼：先看 §12，再看涵蓋它的那個部分。

**比較少見的工作，各一個部分：** `clawdline guide zh-Hant board`——提案、決策、待辦、重開已完成項目、
等待使用者、gate 與所有 phase 拒絕；`clawdline guide zh-Hant epic`——計畫、計畫審查、Epic 的子項目、
persona；`clawdline guide zh-Hant landing`——手動 landing、交接、Root 指派；
`clawdline guide zh-Hant running`——卡住的 child、leftover、respawn。

## 3. 派工之前：先讀已經存在的東西

別的 session 可能已經在做你要做的事，而且從共用的 working tree 上看不出來：一份已經完成、放在還沒
合併的 branch 上的交付，不會出現在任何 `git status` 裡。先讀。

```
GET /v1/orchestrator/inventory?project=<absolute repo path>[&claims=a,b]
```

- 回 `generation`、`task_root` 和四個清單：`live`、`unlanded`、`droppable`、`unreadable`。每一列都帶著
  一個 daemon 會接受的 `do`。帶了 `claims` 時，每一筆 live 列都會標出它 `overlaps` 什麼。
- **派工一定要帶 `generation`**（§4）。它是由各列 sealed 欄位算出來的 16 個 hex 字元；只要有一列開始、
  結束或改了 writes，它就會變。
- **`task_root` 就是 `task.json` 要放的地方。** 這是這個 daemon 自己的欄位；Swift broker 沒有，因為它
  把 `/tmp/.clawdline` 寫死了。
- `project` 不是某個 Git repository 裡的絕對路徑時，回 `400 bad_request`。

另外值得讀一次的：

- `GET /v1/orchestrator/inflight?project=…`——repository 裡每一條還沒結束的工作線，由誰負責、claim 了
  什麼。
- `clawdline assistants`——每個助理的 `availability`（`ok`、`low`、`exhausted`、`unknown`）、
  `windows`、`stale`、`resets_at`。讀完再決定派給誰；不會有任何東西因為額度而拒絕派工。

**到底該不該派出去？** 能拆成獨立幾塊的工作，平行做比較快。每一步都依賴上一步的鏈，拆開反而更糟，
因為每次交接都會把鏈切斷。診斷、比寫 briefing 還小的工作，以及有人正在等的事，都留在自己的 session
做。這台機器的規矩寫在 `<state dir>/dispatch-policy.md`（還有使用者自己的
`dispatch-policy.local.md`）；每個 child 的 briefing 裡都會附上它們。

## 4. 派出一個 owned child

owned child 是掛在你底下、範圍有限的 task。**彙整、整合和 landing 都還是你的事。**

當使用者請另一位助理（Codex、Claude 或 Antigravity／Gemini）做 code review、測試或處理範圍有限的任務時，
一律在這裡派出 owned child（審查請帶 `--persona code-reviewer`），不要直接在 shell 執行 `codex review`、
`codex exec` 或 `claude -p`。直接執行 CLI 不是 owned child：不會歸屬在 root Session 底下、沒有寫入範圍保護，
也不會走完成通知流程。

**下面四個步驟，一個指令就做完**，brief 從 stdin 或檔案讀：

```sh
clawdline dispatch --title "…" --claims a.go,b.go [--isolation worktree] [--assistant codex] \
  [--permission-mode ask|edits|full] [--timeout 90] [--kind k] [--deliverable p] [--model m] \
  [--persona <id>] [--work-id uuid …] [--task-id uuid] [--label "…"] [--project-dir D] < brief.md     # or --instructions-file brief.md
```

它會產生 id 和 secret、讀 inventory 拿 `generation` 和 `task_root`、寫 `task.json`、送出 task；遇到
一次 `stale_inventory` 會重讀 inventory、再送一次。輸出是 `dispatched <id> <state> [worktree <path>]`，
接著每個警告一行——daemon 給的，以及每個 writes 和你重疊的 live task。`--json` 改成印 daemon 的原始
回答。被拒時在 stderr 印 `refused, <status> <code>: <message>`，再逐行印 extras 與 remediation，並以 1 結束；每個 code 的意思見本節最後
的表。root 是你的對話，取自 `CLAUDE_CODE_SESSION_ID` 或 `CODEX_THREAD_ID`，否則用 `--conversation`；
child 的 assistant 預設跟你一樣，`--assistant` 可以改；project 預設是目前目錄的 git top-level，
`--project-dir` 可以改。`--claims ""` 表示這個 child 什麼都不寫。daemon 開 worktree 和 child 分頁的期間它什麼都不印；
它是一個等到 child 建好才回答的請求，所以一次等完就好（§2「等一個跑很久的指令」）。secret 不會出現在 argv、`task.json` 或
輸出裡，token 的讀法跟其他 thin command 一樣。

由 Bot 自己的 agent 在執行中的那一輪裡執行時，`clawdline dispatch` 就是這個 Bot 的 `dispatch_work`：
child 是 Bot 的工作，在 Bot 的 Project 裡，走同一套准入（這一輪的派工權限、writes 只能寫確切的檔案），
顯示在 Bot 聊天室的工作列，結束時也像工具派出的工作一樣回到 Bot 的聊天室。標題、brief、writes 和
persona 取自指令；assistant、model 和 timeout 由 Bot 的派工設定決定。印出的 task id 是 Bot 的那一筆；
`--task-id` 是重送用的 key。這一輪結束後再執行會回 `bot_turn_ended`；沒有任何 Session 或執行中 Bot
回合的 conversation，仍然回 `root_unresolved`。

`--persona <id>` 讓 child 以內建角色（persona）開啟（`task.json` 的 `persona`）；這個版本沒有的 id 會在
本機就被拒絕。任何 kind 都不會自動套用角色，`plan_review` 也一樣：要審查員就自己寫 `code-reviewer`。
這個 build 有哪些 id 看 `GET /v1/personas`；角色是什麼，見 §10 的 Epic 段落（`clawdline guide epic`）。

它做的步驟如下，給沒有這個 binary 的呼叫者照著做：

**1. 選一個 id 和一個 secret。**

```sh
TASK_ID=$(uuidgen | tr 'A-Z' 'a-z')     # 36 characters, lowercase
SECRET=$(openssl rand -hex 32)          # 64 lowercase hex
```

secret 由你放在 POST body 交給 daemon，再由 daemon 打進 child 的那一行交給 child。它不在
`task.json` 裡，也不在派工的回應裡，之後你也用不到它。（唯一會帶 secret 的回應是 respawn：它回的是副本的新
secret。）

**2. 讀 inventory**（§3），拿到 `generation` 和 `task_root`。

**3. 寫 `<task_root>/<TASK_ID>/task.json`。** daemon 從這個檔案讀 brief，不是從 request 讀。收件時它先
驗證，再用收下的內容重寫 `task.json`，並從同一筆紀錄寫出 child 的 `CHILD.md`——標題、instructions、
writes、deliverables、kind 和 timeout 都在裡面——所以 child 讀到的 task 就是通過驗證的那一份，它不必再讀
`task.json`。

| 欄位 | 規則 |
|---|---|
| `clawdline_protocol` | `1` |
| `task_id` | 同一個 id |
| `assistant` | `claude`、`codex`；已明確設定個人 CLI 時支援 `antigravity`，安裝官方 Grok Build 時支援 `grok` |
| `project_dir` | 一個已經存在的目錄的絕對路徑 |
| `title` | 顯示在畫面上：一行、最多 60 字元，說完成後什麼會不一樣。冒號（`:` 或 `：`）、以 "the user" 當主詞、或用 code 格式的識別字開頭，會以 `bad_task`（`title: …`）拒絕 |
| `instructions` | 必填，最多 16 KiB。內容必須自己就講得清楚：除此之外 child 什麼都不知道。寫進你已經查證過的事實，每一條附 `file:line` 或指令；調查 child 還要有停止條件與 turn 上限 |
| `claims` | **必填**：最多 32 個 child 可以寫入的相對路徑。`[]` 表示它什麼都不寫，派工會帶一個警告（`claims_missing`） |
| `isolation` | `none`（預設），或 `worktree`：在自己的 branch 上開一份私有 checkout |
| `permission_mode` | `ask`、`edits` 或 `full`；省略時依機器設定（初始為 `full`）。Grok 派工一律使用 `full` |
| `timeout_minutes` | 1–240，預設 30 |
| `kind`、`deliverables`、`model` | 選填；`model` 只能用 `[a-z0-9._-]`，最多 64 字元 |
| `work_id` | 選填，這個 task 所服務的看板項目的 UUID |
| `persona` | 選填，內建角色的 id（`GET /v1/personas`）；預設沒有 |
| `auto_compact_window` | 選填，只限 Claude：child 在 context 到多少 token（50000–1000000）時壓縮，或 `null` 表示不壓縮。不寫就跟著這台機器的 `claude_auto_compact_window`，使用者沒設就是關閉。用來比較兩次執行，不是每份 brief 都要寫：壓縮可能漏掉細節 |
| `root` | **必填**：`{"session_id": "<你的 conversation id>", "assistant": "claude"\|"codex"\|"antigravity"\|"grok", "project_dir": "<與外層 project_dir 相同的絕對 repository 路徑>", "label": "…"}`。有角色範圍的 root 需要 `root.project_dir`，daemon 才能驗證 Project 範圍。 |

原生 Gemini root 透過 daemon 發布的身分檔取得自己的原生 conversation，可用 `antigravity`
作為 `root.assistant`。明確設定的個人 CLI 也支援 `--assistant antigravity` worker，沿用同一套
任務生命週期，不需要終端機。`ask`／`edits`／`full` 分別對應原生 `default`／`auto_edit`／`yolo`，
必須收到原生確認後才送出唯一的首次輸入；指定的模型與推理強度也必須是原生提供的選項。
取消或逾時會停止該 worker 並保留歷史。可能已寫入的任務輸入或完成通知不會自動重送。
這不授權付費 API 或 AI Credits。

官方 Grok Build worker 使用 `--assistant grok`，沿用相同的自有任務生命週期。
原生工具從 daemon 發布的對話位址讀取 `root.assistant=grok`。新派出的 Grok worker
一律以 `full`（`--always-approve`）啟動，派工單指定 `ask` 或 `edits` 時也一樣。
Grok 的拒絕規則與 hooks 仍然適用。明確指定推理強度會被拒絕，直到驗證原生對應方式。
模型必須是原生提供的選項，或省略以保留原生預設。Grok 使用已快取的
互動登入帳號；API 金鑰或無法驗證的認證會被拒絕。Grok 中斷輸入不會自動重播，
daemon 重啟後也一樣；無活動只代表結果不確定，不代表完成。停止自有 worker 並不
證明原生脫離程序的工作或外部副作用已停止。支援範圍與驗證限制見 `docs/grok-cli.md`。


**派工前，要讓 worker surface 與啟動模式符合 child 必須使用的每一項工具。** brief 必須列出必要工具，
root 也必須證明選到的 surface 真的提供它們。Codex CLI child 不會因為調整 permission flag，就得到
ChatGPT desktop app 內建的 `@Browser`。UI、無障礙或 responsive-layout review 必須派到真正有
Browser／Computer Use 的 surface，或明確指定 Playwright／Chrome CDP 等等同驗收能力的本機 browser harness，
並先證明它已安裝。若該 surface 需要使用者親自確認 App、origin 或 GUI 權限，就用 `--permission-mode ask`
沿用使用者的原生權限設定。Codex `full` 保留工作區沙箱，使用 `--ask-for-approval on-request`，
將提出的例外請求交給原生 Auto-review；它不會補上缺少的工具，也不保證核准。child 開始時要真的操作每項必要工具，不能只檢查 command name；缺少任何一項就
立即回報具體缺口，由 root 補回權限或重派。不得因 root 選錯 worker，就把依賴工具的驗收標成 unverified 後結束。

**`root.session_id` 是你的 conversation id，絕對不是 terminal id。** Claude Code 把它 export 成
`CLAUDE_CODE_SESSION_ID`，Codex 則是 `CODEX_THREAD_ID`。daemon 靠它把 child 歸到你底下，並在 child
結束時通知你。要確認它指的就是這個分頁：`GET /v1/orchestrator/whoami?conversation_id=<id>` 會回
`terminal_id`。

**4. 派工**，帶 orchestrator token：

```
POST /v1/orchestrator/tasks
{"task_id": "…", "secret": "…", "inventory_generation": "…"}
```

body 從 stdin 送（`jq -n … | curl --data-binary @- -H 'Content-Type: application/json' …`），secret
才不會出現在 argv 裡。
使用 `clawdline dispatch --task-id <uuid>` 重送同一筆派工時，保留原本的 id 與內容。
回應是 `{ok, task, warnings?}`。要讀 `warnings`：`claims_overlap`、`claims_missing`、
`claims_ignored_for_worktree`、`dirty_worktree_base`，以及 `work_not_placed`（指定的項目還沒能移上看板；
看板的定期掃描會在一個 tick 內補上）。同一個 id 再 POST 一次，會回之前存下的 task 並帶
`replayed: true`，所以重試是安全的。

分頁開不起來時仍然回 200，只是 `task.state: "spawn_failed"`。
`POST /v1/orchestrator/tasks/<id>/respawn`（orchestrator token）會用新的 secret 開一份副本，每個原始
task 最多兩次。

派錯了 child——brief 寫錯、範圍錯了，或同一件事派了兩次？不要等它做完或逾時、一路佔著名額與寫入範圍：
`clawdline task cancel <id> --reason "…"` 會立刻停掉它（§5）。

**你會遇到的拒絕**，照檢查的順序排：

| 狀態 | Code | 怎麼處理 |
|---|---|---|
| 409 | `task_unreadable` | 這個 id 的 task 存在但讀不出來；不要用同一個 id 重送 |
| 422 | `bad_task` | 訊息會點出是哪個欄位。「No readable task.json under …」也是這一種——檢查 `task_root` |
| 422 | `claims_required` | 補上 `claims` |
| 422 | `root_session_required`、`root_assistant_required` | 補上 `root.session_id` 和 `root.assistant` |
| 403 | `session_scope_mismatch` | 檢查 `root.project_dir` 是否存在，且與根 Session 的 Project 及角色快照相符。修正 brief 或 CLI；不要請使用者改 Project 設定。 |
| 422 | `detached_route_required` | 你送了 `root.poll_only`；那是 detached automation（§6） |
| **409** | **`stale_inventory`** | 你的 `generation` 沒帶或過期了。錯誤裡附著目前完整的 inventory：讀它、重新判斷，再用它的 `generation` 重送 |
| 422 | `work_not_found`、`work_other_project`、`work_closed` | 你指定的 `work_id` 不存在、屬於別的 Project，或已經關閉 |
| 422 | `also_work_not_found` | `also_work_ids` 裡有 id 不是看板項目；之後還會像 `work_id` 一樣逐一檢查 |
| 503 | `store_unavailable` | 讀不到看板，無法檢查指定的項目；什麼都還沒開始，再送一次 |
| 409 | `graph_*` | task-graph 的准入規則（`graph` 欄位） |
| 409 | `no_child_capability` | 這個平台開不了 child；`missing` 會說缺什麼 |
| 429 | `squad_launch_capacity` | 還在等 Session 身分的角色啟動太多；稍後再試 |
| 429 | `rate_limited` | 十分鐘內派工次數太多 |
| 422 / 409 | `root_unresolved`、`conversation_ambiguous` | 你的 conversation id 對不到任何活著的 session，或對到不只一個。把它修好；不要改走 detached |
| 409 / 403 / 422 | `bot_turn_ended`、`bot_dispatch_refused`、`bot_dispatch_unavailable` | 由 Bot 的 agent 執行時：那一輪已經結束；Bot 的 `dispatch_work` 准入拒絕了它（訊息會寫原因）；或那一輪沒有派工工具。什麼都沒開始 |
| 403 | `session_actor_required` | 以角色開啟的 root 必須從自己的 Session、帶它的 squad capability 派工 |
| 403 | `session_scope_mismatch` | 這裡也會檢查：根 Session 的 Project 與它的角色快照不符 |
| 503 | `squad_policy_unavailable` | 讀不到角色指派設定；什麼都還沒開始 |
| 409 | `persona_disabled_for_auto_assignment` | 目標 Project 關閉了這個 persona 的自動指派 |
| 429 | `over_capacity` | 你的 child 名額（預設 5 個）或整台機器的名額滿了；看 `retry_after` |
| 409 | `workspace_busy` | 另一個 root 的 writes 跟你重疊；錯誤會點出擋住你的那個 task |
| 409 | `worktree_unavailable` | 私有 checkout 建不起來 |
| 429 | `terminal_busy` | 所有 terminal 寫入通道都在忙；`retry_after: 5` |

## 5. 執行中，以及結束時

child 會用 `clawdline task accept` 簽收 briefing（它會送 `/accepted`，連不到時留下 `accepted.json`），
計畫改變時可以送一則進度說明（`/progress`），最多可以推五則通知（`/notify`），最後寫好 `result.json`、
執行 `clawdline task finish` 收尾。這些路由你不用呼叫。

- `clawdline task show <id>`——單一 task 和它的狀態（`GET /v1/orchestrator/tasks/<id>`）。`GET /v1/orchestrator/tasks` 列出全部
  （`?state=`、`?limit=` 最多 500）。
- **child 結束時，daemon 會在你的輸入框打一行 `<clawdline-notice>`。** 它的 `body` 只有一句：哪個 task、
  怎麼結束、只屬於這次交付的事實（stalled、writes 已釋放、它的 branch、幾個 leftover），以及要執行的那一個
  指令 `clawdline task show <id>`，它印出 task 之後就會關掉通知。JSON（version 3）帶著 `task`、`state`、
  `notice_id`，`outstanding`、`leftovers`、`claims_released` 只在有內容時才出現；結果看 `task show`。打不進去
  的那一行照 5→300 秒的階梯重試。一旦已經打到你的畫面上、你還沒讀那個 task，就不會再整份重打，而是照 2→30
  分鐘的階梯打一行短的 `task_reminder`，寫著同一個指令——全部加起來八次，之後放棄。你正在顯示選單時，它絕不
  打字。選單不會用掉那八次：那一行會等，最多等 12 小時，選單一消失就打進去。`task show` 送的路由：

  ```
  POST /v1/orchestrator/tasks/<id>/completion/ack   {"notice_id": "…"}
  ```

  `clawdline task show <id>` 與 `clawdline task wait <id>…` 印出已結束的 task 之後會送出它；
  `clawdline task ack <id> <notice_id>` 是手動送出，並印一行結果。第二次 ACK 會回 `changed: false`。還沒 ACK 的通知列在 `GET /v1/orchestrator/completions`；
  `POST /v1/orchestrator/completions/reconcile` 會把它們重新排上。已經放棄的通知，會在你的 session 下一次
  閒置時再打一次。
- **就算你沒看到那一行，也會知道。** 你每個 turn 邊界都會讀的
  `GET /v1/work/v2/agent/session-todos/<conversation id>` 會列出 `unacknowledged_completions`：每一個已經
  結束、你還沒 ACK 的 child，附 `task_id`、`title`、`state`、`kind`、`result_path`、`notice_id` 和 `ack_path`，不管它的
  通知還在重送還是已經放棄。`clawdline session report` 在收據之後也會印出來。每一筆都先執行
  `clawdline task show <id>`，再整合；讀了就是 ACK，兩邊都不會再列。`task show` 會完整印出 summary，
  省略的部分只給數量；`--json` 是 daemon 的完整回應，包括 symbols 與 artifacts。只有不夠用時才去讀
  `result.json` 本身。
- **交付裡列了 leftovers**（child 說它沒做的事），本身不會觸發任何事。`task show` 會列出它們的標題。要把
  其中一項提給使用者，送
  `POST /v1/orchestrator/proposals {"session_id":"<yours>","task_id":"<id>","leftover":"<its title>"}`；
  使用者會回答 track、later（Backlog）或 no，在他回答之前，什麼都不會進到他的 board。
- **child 收到 briefing 就停住，會先被推一下，再回報給你。** briefing 已經打進去、child 卻還沒簽收，而且
  它的畫面連續 5 分鐘都是閒置（提示字元在、輸入框是空的、沒有選單、沒有正在跑的那一行），daemon 會在它的
  分頁打一行字，指出它的 `CHILD.md`（絕不再打一次 secret）。再過 5 分鐘仍沒簽收、仍閒置，task 就以
  `spawn_failed` 結束，verdict 寫明它 stalled，你收到的通知 `kind` 是 `task_stalled`，不是 `task_finished`。
  respawn 它（`POST /v1/orchestrator/tasks/<id>/respawn`）或重新派一次，然後 ACK。正在工作、正在顯示
  選單、或已經簽收的 child，絕不會被打字。
- **取消派錯的 child**——brief 寫錯、範圍錯了、重複派工：
  `clawdline task cancel <id> --reason "wrong brief"`
  （`POST /v1/orchestrator/tasks/<id>/cancel`，`{"reason":"…"}`）。reason 必填，最多 500 bytes。
  task 會以 `cancelled` 結束、reason 成為它的 verdict，分頁會被關掉，寫入範圍與 child 名額會釋放，
  你會收到一則說明它被取消與原因的通知。**commit 不會被丟掉：**已經 commit 的 child 會保留 branch
  與 checkout，landing 維持 pending，附註寫明上面有幾個 commit；`task show` 與 `clawdline landings`
  都看得到。要的部分就 merge，不要就用 `clawdline task land <id> abandoned` 記錄。只有派出這個 task
  的 root Session，或使用者從 console，才能取消；其他人會被 `403 not_task_root` 拒絕，用角色開的
  Session 必須送出自己的 capability（`session_actor_required`；指令會替你送）。已經結束的 task 回
  `409 task_already_terminal` 並附上 `state`；同一個取消再跑一次，會回同樣的成功並帶 `replayed: true`。
  `clawdline task wait` 等到的 task 被取消時 exit 5。除此之外，task 只會以完成、失敗或逾時結束。
- **child 結束，不等於程式碼已經 landing。** 在你整合之前，它的成果還放在共用的 working tree 或它自己的
  branch 上。

## 5a. 等一個長時間的指令：callback

deploy、CI、release 擴散、長時間編譯——任何答案是「等一下才知道」的事。不要在 turn 裡等，也不要在之後
的 turn 輪詢。交給 daemon：

```sh
clawdline callback --title "CI is green on <sha>" --timeout 45m -- gh run watch <run id> --exit-status
```

它印出 `callback <id> briefed` 就返回。**結束你的 turn。** 指令結束時，daemon 會打進一行
`<clawdline-notice>`，body 是
`callback <id 前 8 碼> finished: success (exit 0 after 6m) — run clawdline task show <id>`；`task show`
印出它怎麼結束——exit status 與輸出的最後幾行——並關掉通知，跟 child 完全一樣。

Bot 在任何進行中的回合，都可以在本機任何已存在的資料夾啟動 callback。callback 會顯示在 Bot 聊天室的工作列，
回合結束後也會繼續執行。指令結束時，結果送回同一個 Bot 的聊天室，並喚醒它跑一次審查回合。
如果請求綁定的回合已結束，會回傳 `bot_turn_ended`，因為該回合的身分已失效。

保留登記回應中的 callback id。通知到達後，對該 id 執行一次 `task show`，依已結束的紀錄處理：成功才
進行下一步整合或發佈；失敗先查 exit status 與輸出；逾時先確認停止前可能已執行的部分。結果不明的
失敗也要先確認。重複 `task show` 並不是重試；提醒通知或等待逾時，也都不代表可以重跑指令。只有登記
回應不確定時，才用同一個 `--task-id` 查明原本那次登記。

- 它是你的一個沒有分頁的 task：`clawdline task cancel <id> --reason "…"` 會停掉指令整個 process
  group；超過 `--timeout`（1m 到 4h，預設 30m）會被停掉並記成 `timeout`。執行中的 callback 跟執行中的
  child 一樣，會擋住你的 Session 關閉。
- 指令照字面執行，不經過 shell；要 shell 就寫 `sh -c '…'`。它在目前目錄執行（`--dir` 換目錄），只帶你環境
  裡的 PATH、HOME、語系、USER、SHELL、TMPDIR 與 TERM：絕不帶憑證。需要憑證的指令自己從它的檔案讀。
- 輸出在 task 目錄的 `output.log`，結束後保留 7 天。
- 只跑一次。daemon 中途重啟會把指令接回來；在沒有 daemon 看著時結束、又沒留下 exit status 的指令，記成
  `failure`、結果不明，而且**不會**再跑一次。安全的話由你自己重新啟動。
- 不確定有沒有啟動成功——CLI 連不到 daemon——就用 `--task-id <它印出的 id>` 重試：同一個 id 絕不會啟動
  兩次。
- callback 不佔 child 名額。每個 Session 或 Bot 最多 8 個、每台機器 16 個；再多一個會被 `429 callback_capacity`
  拒絕並附 `retry_after`。派工不能自稱 `kind callback`（`bad_task`）。Windows 會回
  `501 no_callback_capability`。

受管 callback 儲存（daemon API 80）：命令開始前，daemon 先配置獨立的私有暫存與快取目錄。`TMPDIR` 與 `CLAWDLINE_SCRATCH_DIR` 指向暫存；`XDG_CACHE_HOME`、`npm_config_cache` 指向命令各自登記的快取。重工作業 callback（`--intent heavy`）的 `GOCACHE` 使用另外登記、同一 Project 共用的 Go 編譯快取；一般等待 callback 仍使用自己的快取。`CLAWDLINE_ARTIFACT_DIR` 指向永久保留的 `artifacts/` 目錄。結束前請將成果放到該處；留在暫存或快取的檔案明確屬於可回收資料。命令若自行改寫這些路徑，產生的資料不受管理，daemon 不會自行接管或刪除。原生應用程式編譯仍須使用 `clawdline heavy`；一般測試不需要編譯租約。

已登記的暫存通常在任務結束後保留 24 小時。若量得已登記的暫存總量超過 16 GiB，背景清理可提前回收任務已結束且通過其餘回收檢查的暫存。非成果的原始執行紀錄保留 7 天。可重建快取沒有最低保留時間，但必須確認完成、成果保存及所有使用者均已離開。成果與附件不因這項政策到期。callback 結束後，仍須確認程序群組已消失、鎖已釋放、沒有開啟中的讀取者，且已保存成果未改變。證據不明就保留。每個快取 4 GiB 是安全回收目標：快取仍在使用或成果尚未封存時，先延後回收，不會單憑這項超額阻擋可負擔的工作。daemon 會定期嘗試依來源事實封存成果並安全縮減快取。快取與暫存合計用量各達 16 GiB 時會提示容量，符合條件的資料仍由背景工作回收。只有安全回收後仍無法保留 2 GiB 可用磁碟空間，或必要用量無法確認時，新的重工作業 callback 或編譯租約才會被拒絕。既有租約續期與一般等待 callback 仍可使用。

`clawdline resources list [--after ID]` 只讀取一頁（最多 64 筆）。`allocate --owner-kind task|root --owner-id UUID --class cache|scratch|execution_log` 建立新的受管目錄，並回傳分開的成果路徑；不能接管既有路徑。明確配置 Root 資料時，先把成果保存至回傳的成果路徑，留下可持續查核的 Session 交付收據，再安全關閉該 Root 的實際執行者；缺少完成或保存證據就保留。長期執行的 Root 應使用命令範圍的 callback 快取，避免同一份快取一直存活到 Root 關閉。此介面不會刪除既有 Root 指派目錄或 Git worktree。

從 API 94 起，`clawdline resources use-go CALLBACK_UUID` 讓已啟動的 callback 附掛來源已核對的 Project Go 共用快取，並輸出路徑。已安裝 CLI 支援此能力時，`tools/check.sh` 會自動替 callback 的預設快取使用此機制。明確指定的快取及 `CLAWDLINE_GO_CACHE_ISOLATED=1` 仍維持隔離；一般測試仍不取得編譯租約。單純等待的命令不會附掛共用使用者。

編譯請求可能回覆 `queued` 與 `storage_preparing`。daemon 在短 HTTP 請求之外準備儲存空間，持久化的候位者保留同一身分。重複查詢合併處理；取消不會在稍後取得租約；重新啟動須重新取得服務證據。準備完成證據最多有效 60 秒，資源／政策變更或核發租約後即失效。只有 `granted` 才能開始編譯；未確認的請求不代表可執行。來源完成會觸發受管資料的安全回收，與較慢的舊工作樹整理分開。保留期限與成果保護不變。

`resources publish UUID` 只封存已發布且來源可核對的成果，不能宣告任務完成。`resources pin UUID` 加上保護；解除時須明確使用 `--value=false` 並具機器權限。先核對精確資料身分，再套用：

`clawdline resources plan <resource UUID> > /path/to/reviewed-plan.json`

`clawdline resources apply --plan /path/to/reviewed-plan.json --execution <new UUID>`

回覆不確定時，沿用保存的 execution UUID 重試；不得暗中重新產生計畫或執行識別碼。內容、政策、保護或使用狀態改變，都會使舊計畫失效。`resources measure` 更新用量；`resources admit` 檢查安全回收及新重工作業的啟動條件。API 為 `/v1/orchestrator/resources`（GET），以及其下的 `/allocate`、`/publish`、`/pin`、`/plan`、`/apply`、`/measure`、`/admit`（POST）。機器 token 路由不是 Bot 憑證。未來 Bot 介面須以自身經核對的 Project 範圍，僅取得檢查與回收權限，不能封存成果、解除保護或重分類資料。本次不建立 Bot 或 Bot 排程。

同一正式 Project 的重工作業 callback 重用 daemon 建立的 Go 快取。每個使用者在啟動前登記，登記與清理使用同一道互斥保護。有使用中或狀態不明的命令就保留，不必等整個 Root Session 關閉。快取閒置時，由相同的 resources 檢查／規劃／執行介面，優先回收最久未使用且可辨識的 Go 項目，依既定快取與磁碟預算保留近期內容。新使用者加入後，舊清理計畫失效。非 Go 快取、暫存與成果仍依命令分開；受限驗證工作維持獨立快取。手動指定的舊快取與預設共用快取不會被自動接管或刪除。成功檢查以精簡證據作為交付；暫用二進位與原始追蹤紀錄應放在受管暫存或紀錄區，除非任務明確要求保留為成果。既有成果不會重新分類。

排隊中的編譯請求保留原本位置；容量檢查只在即將核發新租約時執行，不會每次輪詢都掃描磁碟。

## 6. Landing，以及另外三種工作

**merge 了 child 的 branch 之後，什麼都不用再做**：broker 會自己記下 `landed`（見下）。宣告不寫入
（`--claims ""`）、自己結束、branch 和 checkout 都沒留下東西的 child，broker 會在打完成通知之前自己記
`nothing_to_land`。手動記的 landing 是給這兩者都涵蓋不到的情況——cherry-pick、`incorporated` 的交付、
`nothing_to_land`、`abandoned`——而且是一行指令，帶 orchestrator token 送出：

```
clawdline task land <task id> <landed|incorporated|abandoned|nothing_to_land|pending> \
  [--target <branch>] [--commit <sha>] [--carrier-task <task id>] [--note "…"]
```

它就是下面這條 route；script 可以帶 `X-Clawdline-Orchestrator` header 直接呼叫：

```
POST /v1/orchestrator/tasks/<id>/landing
{"state": "pending" | "landed" | "incorporated" | "abandoned" | "nothing_to_land", "target": "<ref>", "commit": "<sha>", "carrier_task": "<task id>", "note": "…"}
```

- 只收這幾個 key，外加 `delivery`（收下但不使用）；其他 key 一律拒絕。`pending` 和 `abandoned` 接受
  task secret 或 orchestrator token；`landed`、`incorporated` 和 `nothing_to_land` 只接受
  orchestrator token。
- **合併會自己記帳。** 已結束的 task 分支一旦合併進 target，broker 會在幾分鐘內用同一道 Git 查證
  自己記成 `landed`，commit 是 target 當下的 head。紀錄上沒有 target 時，只有主 checkout 的 branch
  是唯一含有這份交付的 branch 才會自己命名。cherry-pick、`incorporated` 與 `nothing_to_land` 仍由你記。
- **完成通知會寫出 task 結束當下 branch 的狀態**，每一種只要求一件事，而且寫成指令。*branch 上什麼都沒
  commit*：landing 要從那個 branch 證明，所以照現況永遠不可能記成 landed——趁 checkout 還在磁碟上，在它
  裡面、那個 branch 上 commit，或執行 `clawdline task land <id> abandoned`。*branch 上有 commit*：把那個
  branch 合併進 target；merge 會自己記 landing。*讀不到*：先去看 branch 再記。*寫進共用 checkout*：
  `clawdline task land <id> landed` 帶上把那份工作帶上 target 的 commit，或記 `abandoned`。*它什麼都沒寫，
  broker 已記 nothing_to_land*：只剩 ACK。
- `landed` 需要 `target` 和 `commit`；`incorporated` 需要 `target`、`commit` 和 `carrier_task`（以自己已查證的
  landing 帶上這份交付的另一個 task）。兩者 daemon 都**會去 Git 裡查證**；查不過就回 `409 unverified_landing`，
  `reason` 是下列之一：`commit_unresolved`、`target_unresolved`、`not_on_target`、`base_unknown`、
  `predates_dispatch`、`delivery_unknown`、`nothing_delivered`、`not_the_delivery`，以及 `incorporated` 專有的
  `carrier_required`、`carrier_is_delivery`、`carrier_unresolved`、`carrier_not_landed`、
  `carrier_repository_mismatch`、`carrier_target_mismatch`、`carrier_commit_mismatch`、
  `delivery_is_ancestor`。
- task 其實有寫入 repository 時，`nothing_to_land` 會被 `409 wrote_to_repository` 拒絕。
- 已經定案的 landing 不能再改：回 `409 invalid_transition`；要改成不同的值時回
  `409 landing_conflict`。

`clawdline landings`（`GET /v1/orchestrator/landings`）是整台機器上所有 pending 的 landing，每一筆都帶
`ownership.status`。`unknown` 不代表「沒人負責」：它的意思是證據讀不到。`503 landings_incomplete` 表示
有些列讀不到，而且不會拿一份比較短的清單來頂替。

`clawdline landings --work-id <item id>`（`GET /v1/orchestrator/landings?work_id=<item id>`）則是一個
看板項目所有**已記錄**的 landing：`{"work_id", "landings": [...], "at"}`，每一列帶 `id` 和 `source`——
`task`（綁定 child 的 landed 或 incorporated 記錄，id 就是 task id）或 `root`（`item phase deploying
--commit` 寫下的記錄，或舊版 daemon 留在項目歷史裡、已由 store 補成一列的副本）。讀不到記錄的綁定 task 會是一列
`state: "unknown"`，不會被省略。項目讀取帶的 `landings` 就是同樣這些列。項目不存在時回
`404 work_not_found`。

**兩個 root 要 landing 到同一份 checkout 時**，先取得 landing lease（§11）。

另外三種工作各有自己的路由。選哪一條是邊界問題，不是細節：

| 種類 | 路由 | 是什麼 |
|---|---|---|
| **Handoff** | `POST /v1/orchestrator/handoffs` | 把一條既有的工作線連同完整狀態，交給一個新的 session |
| **Root 指派** | `POST /v1/orchestrator/root-assignments` | 為新功能開一個獨立負責的新 Root |
| **Detached automation** | `POST /v1/orchestrator/detached-tasks` | 沒人看著、也沒有回報對象的工作 |

**Handoff。** 先寫 `<state dir>/handoffs/<handoff_id>/handoff.md`（列表路由會回 `package_root`）。它應該
有三段：**REFERENCES**（接手者必須讀的所有東西）、**VERIFICATION**（接手者繼續之前，要從那些來源回答
的問題）和 **OPEN THREADS**（從哪裡接著做）。然後 POST，body 是封閉的（只能有這些 key）：

```
{"handoff_id": "<uuid>", "from_session": "<your conversation id>", "coordinator_plain_handoff": true,
 "project_dir": "/abs", "assistant": "claude"|"codex", "model": "…", "title": "…"}
```

接手者會被告知：讀那個檔案、逐一看過它的 references、回答它的 verification 問題，然後繼續做。對方接手時
你會收到一則 `handoff_receipt` 通知。拒絕：`bad_task`（`handoff.md` 不存在或是空的也算）、
`sender_not_found`、`sender_ambiguous`、`rate_limited`、`terminal_busy`，以及你持有整台機器的
coordinator 角色時的 `succession_required`——這個 daemon 沒有 succession（`501`），所以那個 session
沒辦法 handoff。

**里程碑換手。** 長時間運作的 Root 到了里程碑，用 `clawdline handoff --summary summary.md` 換手，之後的
工作就不必每次呼叫都重讀之前的一切。摘要剛好五個 `## ` 段落——Goal、Verified decisions、Blockers、
Evidence（要打開的路徑、commit、id 或 `clawdline` 指令，不是內容本身）、Next step——最多 6 KiB，不能有
憑證或對話正文；`--check` 列出每個問題但不開任何東西，daemon 會以 `bad_milestone_summary` 拒絕同樣的
問題。daemon 會在旁邊寫 `obligations.md`：你的 Board item（會移交，連同使用者還沒回答的 decision）
以及你還在跑的 child、未 ACK 的通知、未落地的 landing（留在你這裡）。所以換手後繼續 ACK、落地那些，
等 `clawdline session close` 顯示 `safe` 再關。換不換手由你決定：`clawdline usage --compare-handoff`
說明這台機器上換手有沒有省到，從不強制。

**Root 指派。** `Idempotency-Key` header 必須等於 `request_id`：

```
{"request_id": "<uuid>", "assistant": "claude"|"codex", "model": "…", "project_dir": "/abs", "label": "…",
 "assignment": {"objective": "…", "scope": "…", "constraints": "…", "relevant_references": "…", "acceptance": "…"}}
```

每個指派欄位 1–8192 bytes，加起來最多 32 KiB。daemon 自己寫 brief、自己開 session。它**沒有
parent、secret、timeout、result，也沒有 landing**：它結束時不會通知任何人，因為它不向任何人負責。
拒絕：`bad_root_assignment`、`idempotency_mismatch`、`request_conflict`、`rate_limited`。絕對不要用
child、detached task 或 handoff 假裝成 Root 指派。

**Detached automation。** 跟派工（§4）一樣——`task.json` 放在 `task_root` 底下，再送
`{"task_id", "secret", "inventory_generation"}`——但 brief 的 root 必須是
`{"session_id": null, "poll_only": true}`，否則會被 `detached_task_required` 拒絕。不會通知任何人；
自己 poll `GET /v1/orchestrator/tasks/<id>`，再讀 `result.json`。它永遠不是 Root，也不是功能的 owner。

### 安排未來工作

**Bot Webhook。** 要觸發既有 Bot 的例行任務，請開啟 Bot 對話，點上方名稱，再依序選「詳情 → 例行任務 → ＋ → Webhook」。儲存並啟用後，重新開啟該例行任務，選「管理 Webhook 金鑰 → 取得金鑰」。GitHub 等外部服務請使用「公開 Cloud 位址」，Cloud 確認目前的登錄後才會顯示。Bot 的 `routine_hook` 工具只會回傳本機路徑與金鑰。下方的排程指令適用於工作階段清單的排程任務。

排程工作由 Clawdline Next 自己負責。不要使用退役 app、`cron` 或一串 detached task 代替。
用 `GET /v1/orchestrator/schedules` 讀清單；用 `GET /v1/orchestrator/schedules/<id>` 讀完整內容。
寫入需要的 `place_id` 由 `GET /v1/places` 取得。

只跑一次的排程（`on`）可直接使用 orchestrator token 建立。重複排程（`days`）是一份長期指示，必須帶著
使用者在這個 Session 裡明確給的指示：

1. 讀 `GET /v1/orchestrator/sessions/<conversation>/run`。它是使用者透過 Clawdline 把訊息送給這個
   Session 時簽發的近期 run。
2. 帶 `Idempotency-Key` 呼叫 `POST /v1/orchestrator/schedules`；一般 schedule body 之外，再加上該
   conversation 與 run：

```json
{"title":"Morning sweep","at":"09:00","days":"daily","place_id":"<place id>",
 "assistant":"codex","instructions":"Inspect the overnight failures and report actionable findings.",
 "session_id":"<conversation id>","via":{"run":"<run id>"}}
```

使用者明確要求變更時，同一份證據也能授權 `PATCH /v1/orchestrator/schedules/<id>`（送完整 schedule
body）與 `DELETE /v1/orchestrator/schedules/<id>`（以 JSON body 送出兩個證據欄位）。
`POST /v1/orchestrator/schedules/<id>/run` 會立即執行一次。回報成功前，要把建立或修改後的排程讀回來。

由 Clawdline Cloud 計時的排程，請在 Clawdline Cloud 的排程編輯器變更執行時間，主機端只負責執行。
若本機儲存回傳 `schedule_cloud_clock` 或 `schedule_clock_unavailable`，原本的計時設定仍然有效。

沒有 `via` 時，orchestrator token 仍只能操作一次性的 `on` 排程。捏造、過期或屬於其他 Session 的 run
分別回 `run_unknown`、`run_expired`、`run_other_session`；授權格式錯誤回
`invalid_user_authorization`。使用者若直接在 terminal 打字，就沒有 run：請他透過 Clawdline 送出這項
指示。絕對不要把一次 run 當成使用者沒有要求之工作的概括授權。這份證據讓代轉行為可以稽核；它不會把
整台機器共用的 orchestrator token 變成某個 Session 專屬的憑證。

每隔固定天數的排程用 `"at":"09:00", "every_days":3, "start":"2026-10-21"` 取代 `days` 或 `on`。正整數天數依 `time_zone` 的日曆日期計算，包含起始日期；手動執行不移動週期，補跑仍只處理最近一次。這是長期指示，須帶相同的使用者授權證明。

排程可以不設時間：用 `"trigger_only": true` 取代 `at`、`days` 與 `on`。時鐘永遠不會執行它；它只由
`…/run` 或它的 webhook 啟動，而且只在 `enabled` 時。它和重複排程一樣是長期指示，需要同一份證據。

Agent 建立 Task Webhook：先依上文取得使用者本次明確指令的 run，建立並讀回 `trigger_only` 排程，再執行：

```sh
clawdline webhook create --url-file <new-private-file> --key <stable-key> --session <conversation-id> --run <run-id>
```

此命令呼叫 `POST /v1/orchestrator/schedule-webhooks/create`，只送 `{"session_id":"…","via":{"run":"…"}}`，並附 `Idempotency-Key`。需本機 orchestrator token、有效的使用者 run，以及允許 Webhook 的 Cloud 方案；機器只能替自己建立，不會傳送排程內容。CLI 以 0600 建立新檔，遇到既有檔案或符號連結會在送出請求前拒絕，僅印出 hook_id、state、revision。URL 是密鑰，請存於 repository 外，不要印出。新 hook 處於 `pending_binding`，尚不能觸發工作。

接著呼叫 `POST /v1/orchestrator/schedule-webhooks/bind`，送出 `{"request_id":"<新的 UUID>","hook_id":"<剛建立的 hook>","schedule_id":"<排程>","replace_hook_id":null}`。綁定結果不確定時沿用同一 request_id；讀回排程並確認綁定與啟用回應後才可說已就緒。不要為了測試建立而觸發真正的工作。

建立結果不確定時，沿用相同 key 與授權證明重試，不要換 key 另建 hook。重播不會再次回傳 URL，daemon 也不把密鑰存入 receipt。`secret_unavailable hook_id=…` 或 `secret_save_failed` 表示應綁定該 hook，再請使用者於 Cloud console 輪替 URL 並私密保存。Cloud 若拒絕機器建立，需先更新 API；不要借用瀏覽器 cookie 或另一台機器的憑證。建立、綁定與送達是不同狀態。

**在另一台機器啟動任務，並知道它怎麼結束。** 機器之間沒有直接的通道。把任務做成目標機器上的
trigger-only 排程，替它綁一個 Cloud webhook，把網址存在呼叫端讀得到的地方（它是憑證：只有你能讀的
檔案，或 `CLAWDLINE_WEBHOOK_URL`；絕不放在命令列參數）。然後在呼叫端的機器上：

```sh
clawdline webhook fire --url-file <path>
```

它會送出 `{"deliver_within_seconds": 60}`（`--deliver-within`），所以關機中的目標之後不會補跑；它追蹤
這筆 delivery 的狀態直到結束或超過 `--timeout`（60m），變化印在 stderr，最後一行印在 stdout。Exit
`0` 成功 · `1` 結束但沒成功（failure、timed_out、cancelled、spawn_failed）· `2` 沒送到機器（expired、
canceled、連不到）· `3` 被拒絕（dispatch_refused 與它的 code、網址已不可用、速率限制）· `4` 不等了，
附上最後看到的狀態。`--no-wait` 在 `202` 之後印出 delivery id 就返回。回報時照實寫 exit code 與最後一行：
`2` 代表什麼都沒跑，不是失敗。

## 7. 回報你自己完成的 turn

這一輪真的做完了——工作做完、驗證過、該 commit 的也 commit 了——就在最後回答之前，把這一步當成最後一個
動作：

```sh
clawdline session report --summary "One concrete sentence about what was delivered." --close ready
```

它會在你的 session 那一列畫一個勾：**已交付，等待驗收**。它比 landing 弱，也不代表有人 review 過。只有
在 daemon 判斷 session 是閒置時才會顯示——工作中、等待中、讀不到畫面，都會蓋過它——而且只在那個
terminal 還掛著同一個 conversation 時顯示。

- **只用在完成的 turn。** 做一半、只做了診斷、被擋住、正在反問使用者，都不要送。child 絕對不送
  （`409 child_session`）。
- **只供終端機 Root Session 使用。** Bot 執行器會在回合結束時記錄結果。執行中的 Bot 呼叫 `session report`
  會看到這段說明並成功結束，不會寫入 Session 收據。其 `whoami` 查詢會回傳 `409 bot_turn_has_no_terminal`。
- 指令從 `CLAUDE_CODE_SESSION_ID`、`CODEX_THREAD_ID`，或 daemon 為原生 Gemini 對話發布的
  `CLAWDLINE_PROTOCOL_SESSION_FILE` 找出你的 conversation（都沒有就用
  `--conversation`），向 `GET /v1/orchestrator/whoami` 問出 terminal，再把 `{"summary"}` 送到
  `POST /v1/orchestrator/sessions/<terminal>/complete`。
- Session 可以結束時，填寫 `--close ready`。Bot 開啟的 Root 若在指派的專案交付程式碼，可在乾淨的
  工作目錄用 `--landed-commit <完整 SHA>` 提供落地提交。Daemon 會查核專案工作目錄是否乾淨，
  以及提交是否已在整合分支。若成果全部在其他儲存庫，Root 自行驗證交付並在回報中摘要。
  自動關閉還會等待 Bot 審查、閒置寬限期以及原有的安全檢查。
- 仍需保留時，填寫 `--close keep --close-reason "<白話原因>"`。只有在等落地時，加上
  `--close-until landing`。省略決策時，Bot 與 Session 清單會顯示保留（未說明）。續做後可在新回報更新。
- 摘要與保留原因長度為 1–500 字元。舊式呼叫未帶 key 時，每次建立新收據，以最新的為準。
- 大型 Git 交付使用 `clawdline session report --summary "…" --evidence-file <JSON>`。
  UTF-8 證據檔最多 256 KiB、4,096 筆完整提交識別碼，將完全相同的摘要綁定至通過的 Git
  交付閘門，以及基線和逐檔歸屬清單的 SHA-256。版本 1 格式與責任邊界見 `docs/session-delivery.md`。
  原始證據全文及 SHA-256 與 `session.delivered` 一起保存；回應包含 `delivery_evidence_sha256`
  與 `delivery_evidence_commits`。摘要只需包含有助閱讀的提交資訊。證據代表已認證 adapter 的聲明，
  不代表獨立審查、落地、部署或發布授權。
- 證據呼叫必須有 `Idempotency-Key`，CLI 依原始證據、terminal 與 conversation 產生穩定 key。
  以相同檔案及身分重送會取得原回覆，不新增收據或推播；位元組改變會使用不同 key。
  舊 daemon 會拒絕額外欄位，不得改用只有摘要的回報繞過。
  `delivery_evidence_invalid`、`delivery_evidence_mismatch`、`delivery_evidence_unverified`、
  `delivery_evidence_too_large` 都不建立收據。缺少或不一致的確認為 `delivery_evidence_ack_unknown`，
  不算成功。daemon 當機後的 `request_outcome_unknown` 不可改用新 key 重試；先核對已保存事件。
- 回應裡還有 `open_todos`：這個 Session 已送出或已讀、但還沒完成的 direct to-do，由舊到新，最多
  20 筆（更多時 `open_todos_truncated` 為 true）。指令會在收據之後把它們印到 stderr，一行一個 id
  和文字。做完的每一筆都用 `clawdline todo done <id>` 勾掉。收據無論如何都會記錄，離開碼也不變；
  `open_todos_unknown: true` 表示讀不到，不代表沒有未完成的。
- 拒絕：`conversation_id_malformed`（不是小寫的 UUID）、`conversation_not_found`、
  `conversation_ambiguous`、`registry_stale`、`session_not_found`、`session_unbound`、
  `child_session`。被拒絕就照實回報；在聊天裡寫一句話不算收據。

**回報前先登錄交付檔案。** 標頭的「產出檔案」會顯示原生成功寫入與明確交付的路徑。
用 Shell 產生的交付檔案必須執行 `clawdline output add <file>` 登錄（見 §8），不要用目錄掃描猜歸屬。
只登錄這個 Session 真正產生的檔案，不要納入輸入附件、機密、快取或其他 Session 的工作。

**留一份收尾狀態報告給使用者。** 這一輪改了某個 git 專案裡的檔案時，給使用者一頁：上面看得到進度，
點檔案就能讀這一輪新增、修改的每個檔。它是本機的 HTML 檔：不上傳，也不載入任何外部資源。

```sh
clawdline report --repo <project> --status status.md [--notes notes.txt] [--lang zh-TW] [--open] <commit>…
```

- 傳**這一輪自己的 commit，由舊到新**。每個 commit 分開讀，夾在中間的別的 Session 的 commit 不會混
  進來；不要傳範圍。
- `status.md`：可選的 `# 標題`、可選的一行副標，然後每張卡一個 `## ` 標題（用 ✅、🟡 或 ❌ 開頭）
  和一小段 Markdown 內文。
- `--notes`：一行一個 `path: 一句話`，顯示在那個檔案上方。`--pin`（可重複）把檔案釘在最前面；這一輪
  動到 `CLAUDE.md`、`AGENTS.md` 時會自動釘。`--exclude` 排除某個路徑並在報告裡寫明。`--at` 是檔案內
  容取自哪個版本（預設 `HEAD`）。
- 報告存在 `<state dir>/reports/<date>-<id>/report.html`，不在任何 repository 裡，並印出兩個網址：
  **先是 `file://` 網址**（終端機裡點了就開），**再來是 `http://127.0.0.1:<port>/reports/<id>`**（這台
  機器的 daemon 提供）。兩個都放進你最後的回答：console 會把 `file://` 顯示成點不開的文字，`http://` 那個
  才會變成連結。這個網址只在這台機器上、已登入 console 的瀏覽器打得開；手機或 Cloud 會被拒絕
  （`report_not_over_cloud`、`report_local_only`）。
- `--out` 改寫到別的檔案或資料夾，這時只有 `file://` 網址。stderr 會說哪些沒列或有刪減。`--open` 會順便
  用這台機器的瀏覽器打開檔案。

**用智慧命名重新命名這個 Session。** 使用者（或替他轉達的語音助理）要你「用智慧命名」或把這個 Session 改成符合工作內容的名稱時，執行
`clawdline session smart-title`。它跟 Session 資訊裡的「智慧命名」按鈕是同一個命名回合：設定裡選的命名
助理會讀這段對話的第一則請求與近期脈絡，名稱立即套用。它會印出新名稱，或機器拒絕的原因（例如
`conversation_empty`、`namer_out_of_quota`）。不要去操作 App 視窗，也不要自己編名稱。

## 8. 跟另一個 session 說話

**Project 的 Session 留言板。**

留言板有名稱與目的。Session 可以查看自己 Project 內的留言板並自行加入。
留言儲存一次供成員閱讀，不會打進其他終端，也不會喚醒其他 Session。
在開始共用檔案工作或交付等節點按需查看。Lead 整理優先順序與置頂摘要，
檔案寫入範圍、部署及費用授權仍由各自的權限來源決定。

- `clawdline session-board create --name "介面驗收" --text "共享同版驗收證據"`
- `clawdline session-board list`
- `clawdline session-board join --board <id>`
- `clawdline session-board read --board <id>`
- `clawdline session-board read --board <id> --after <最後讀取序號>`
- `clawdline session-board read --board <id> --before <首則序號>`
- `clawdline session-board post --board <id> --text "驗收證據"`
- `clawdline session-board post --board <id> --reply-to <序號> --text "回覆這則留言"`
- `clawdline session-board inbox --board <id>` 查詢其他人直接回覆這個 Session 留言的內容。用 `--before <首則序號>` 查看較舊的回覆，或用 `--after <末則序號>` 查詢新回覆。收件匣只有在查詢時讀取，不會啟動回合或傳送通知。
- `clawdline session-board leave --board <id>`
- `clawdline session-board summary --board <id> --text "目前決議"`
- `clawdline session-board transfer --board <id> --target <成員ID>`
- `clawdline session-board archive --board <id>`

API 87 提供 `GET /v1/orchestrator/session-boards` 與相同路徑的 POST。
API 91 新增 `GET /v1/orchestrator/session-boards/inbox`。
CLI 自動帶入目前 conversation 的 `conversation_id`。機器憑證與一對一傳訊同樣共用，
daemon 會核對唯一且存活的對話與 Project。GET 未帶其他參數時列出可發現的板；
帶 `board` 讀取已加入的板。`after`、`before` 互斥，回應的 `more` 代表還有下一頁。
POST 帶 `action` 與該動作的欄位：建立用 `name`、`text`（目的），其餘帶
`board`。留言用 `text`、可選的 `reply_to`，摘要用 `text`，交接用存活成員的 `target`。
建立者會成為 Lead。每個 Session 只能加入一塊使用中的留言板。自行加入、建立另一塊留言板，
或由使用者加入另一塊留言板時，成員資格會一併移轉。Lead 移轉後，原板暫時沒有 Lead，
也可在移轉前用 `session-board transfer` 把角色交給現有成員。
用 `clawdline handoff` 把工作交給同一個 Project 的新 Session 時，接手者開始讀取交接後，
會承接原 Session 的使用中留言板成員資格和 Lead 角色。
有寫入權限的使用者可在同一個 Project 內用
`{"action":"move-members","source":"<舊板 ID>","board":"<新板 ID>"}` 移轉整份名單。
新板維持使用中，也保留原本的 Lead。留言和置頂摘要各自留在原板。
解散後清單取消分組，紀錄保留 30 天供成員查閱。

這台機器上的任何 Agent 都可以關閉工作已完成的其他 Session，不需要留言板角色、Epic 或其他關係。
先執行 `clawdline session close --dry-run --terminal <終端 ID>` 稽核，回應會列出 `agent` 權限（自己的 Session 為 `self`）。
稽核為 `safe` 時，執行 `clawdline session close --terminal <終端 ID>`。
關閉前會重新核對對話身分和未完成事項。
工作中、等待回覆或稽核結果不明時，Session 會保持開啟。關閉須符合剛讀取的稽核版本，無法強制執行。


建立／留言會回傳 ID，留言另有儲存序號。重試同一筆時保留完全相同的內容及指令印出的
`--key`。同一 key 換內容會遭拒。拒絕碼包括 `session_board_denied`（權限）、
`session_board_not_found`（查無）、`session_board_closed`（已封存）、
`session_board_invalid`（欄位或游標）、`session_board_full`（容量）。
儲存序號證明留言已保存，成員閱讀後仍須自行判斷是否回覆。


**找到它。** `GET /v1/orchestrator/sessions` 是通訊錄：每個 session 的 `id`（也就是它的 terminal id）、
`label`、`assistant`、`cwd`、`state`、`work_state`，活著的 child 還有 `taskId`。

**送出。**

```sh
clawdline send --to <terminal id> "text"        # or text on stdin
```

這就是 `POST /v1/orchestrator/messages`，帶 `{from_session, to_session, text}` 和一個
`Idempotency-Key`。daemon 會把它打進收件者的輸入框，外面包一層標明你是來源的 `<clawdline-message>`
envelope。

**傳話給 Bot。** 存活的 Session 可以查找同一台機器、同一個 Project 裡
可見的 Bot。Git worktree 和原始 checkout 共用 Project。

- 執行 `clawdline send --list-bots --query "Bot 名稱"` 查找 Bot。
- 執行 `clawdline send --bot <Bot ID> "附上必要脈絡的簡短更新"` 傳話。

使用查詢回傳的 `id`。若有 `next_cursor`，下一頁加上 `--cursor` 並沿用
同一個名稱篩選。只傳 Bot 需要的文字。訊息會以 Session 標題標明來源，
存進 Bot 的聊天室並排隊處理。這則訊息無法代表使用者核准新的權限。
`stage: accepted` 與 `turn_id` 代表訊息已存入佇列，Bot 會在自己的聊天室
回覆。結果不確定時，沿用同一個 Bot ID、原文和指令印出的 `--key`。
同一把 key 換文字會遭拒。使用者請你轉達給 Bot 時，可以直接用這條管道。
API 133 使用 `/v1/orchestrator/bot-messages`。GET 帶 `from_session`，
可選 `query` 和 `cursor`。POST 帶 `{from_session, to_bot, text}` 和
`Idempotency-Key`。

**在 Bot 來源電腦上管理 Bot。** 用 `clawdline bot list` 查找現有 Bot。
用 `clawdline bot create --personal --name "驗證用 Bot" --agent codex` 建立有自己工作區的 Bot。
要建立在已登錄的 Project 裡，從 `clawdline project list --json` 取得 ID 並使用
`--project <id>`。用確切的 Bot ID 執行 `show`、`rename`、`hide`、`unhide` 或
`delete --confirm`。改名要帶 `show` 回傳的目前 `version`。API 134 使用本機的
orchestrator token。詳見 `clawdline bot --help` 與 `docs/bots.md`。

**傳話不是交接。** 使用者要你把工作交出去時，執行 `clawdline handoff --summary <file>`
（`clawdline guide landing`）：它會開一個新的 Session 來接手。不要從通訊錄挑一個既有 Session，再用 `send`
把你的狀態傳給它；那個 Session 仍做它自己的工作，不會變成你這份工作的負責人。

- `to_session` 是 **terminal id**：訊息跟著你指定的那個分頁走，不是跟著 conversation 走。
  `from_session` 是你的 terminal id 或 conversation id（指令會幫你填）。Bot 自己的 agent 在執行中的那一輪裡
  也能以 Bot 的名字送出。要傳給 Bot 時，使用 `--bot`。
- 只能送文字，最多 100,000 字元。沒有 `images` 欄位：送了也會被默默丟掉。
- `ok` 的意思是位元組送到了某個輸入框，不代表有人讀了。
- 可能要幾十秒：daemon 打字之前會先讀過整台機器的 session（2026-09-19 在一台 Mac 上量到每次 relay 約
  30 秒）。指令最多等兩分鐘，不要中途打斷——relay 在半路被切斷，可能已經打進去卻沒記下來，之後用同一把
  key 重送只會回 `409 request_in_progress`。
- 指令會先印出它的 `Idempotency-Key`。如果呼叫在半路失敗，用 `--key <that key>` 再執行一次：同一個 key
  加同一個 body 只會打一次。同一個 key 配上不同的 body，會得到 `409 idempotency_key_reused`。
- 拒絕：`source_not_found`、`target_not_found`、`same_session`、`target_busy`（收件者正在顯示選單；
  什麼都沒打進去）、`terminal_busy`、`delivery_failed`。

**給使用者看一張圖。** 不要貼本機路徑：在手機上點了什麼都打不開。使用者說要看圖時——「傳圖片給我」
「給我看截圖」"send me the picture" "show me the screenshot"——以及你截的圖是回答的一部分時，都走這條。

```sh
clawdline image send /absolute/path.png [more.png …]
```

所有旗標都必須放在第一個圖片路徑之前，例如
`clawdline image send --port 7727 /absolute/path.png`；`--target` 與 `--from` 也一樣。
第一個路徑後面的參數都會被當成其他圖片路徑；把 `--port 7727` 放在最後會被當成兩個不存在的檔案，
整批回傳 `400 invalid_image_path`。

它會把圖片存成「在你自己的 Session 裡顯示」，console 會把它們畫在**圖片存好之後、你的 Session 第一則寫進紀錄的
回覆**底下——通常就是執行這個指令的那則訊息（Claude Code 在指令開始後才把它寫進紀錄），不然就是下一則。
回覆裡不需要寫任何東西。它就是 `POST /v1/artifacts/images`，body 為
`{"images": [{"path": …}], "conversation": "<你的 conversation id>"}`；用 `--target` 時則是 `"terminal"`。
由 Bot 自己的 agent 執行時，圖片會以 `send_file` 卡片顯示在目前這輪對話，每張圖都必須在 Bot 的工作目錄裡。
同機 Bot 請求的卡片會放在該請求的工作串。如果回合直接在處理請求的 Bot 聊天室執行，卡片就會出現在該聊天室。
這類請求回合可發布 PNG、JPEG、GIF 和 WebP，每張最多 12 MiB。回覆發起請求的 Bot 時，請引用印出的輸出 ID 和檔名。

- **存好不等於看到。** 指令有回應，不代表使用者已經看到圖。圖會在那則回覆寫進紀錄後出現；之後
  `GET /v1/transcript?session=<terminal id>` 會在那則回覆的 `artifacts` 裡列出它們。要在談到這些圖
  的那則訊息裡送，或在它之前。
- 不要依賴寫在文字裡的 `<clawdline-image id="…">` marker。較新的模型只會把兩次工具呼叫之間寫的文字
  存成摘要，marker 也跟著消失：上傳回 200、回覆也寫了，使用者卻什麼都沒看到。回覆保留 marker 的地方
  它仍然有效，但已經不是顯示圖片的方法。
- Claude Code 的 `SendUserFile` 不會出現在 Clawdline console。
- 只接受 orchestrator token。一到六個本機檔案；每一個都必須是一般檔案，最多 12 MiB、每邊最多
  12,000 px。PNG、JPEG、GIF 直接讀；其他格式在 macOS 上會先交給 `sips` 轉。圖片保留 24 小時。
  拒絕：`session_not_found`、`session_has_no_record`（那個 Session 還沒寫出第一段對話）。


**給使用者看一支影片。** `image send` 只收圖片；不要把 MP4 轉成 GIF 硬塞，那會失去聲音，也會撞到
單張圖片 12 MiB 的上限。請發布 MP4 並給連結：

1. 發布原始輸出檔，不要重新編碼或壓縮。若沒有 faststart，用
   `ffmpeg -i in.mp4 -c copy -movflags +faststart out.mp4` 無損 remux。檔案不得超過 32 MiB
   （`artifacts.video_bytes`）；H.264 影像加 AAC 聲音在最多手機上能播放。原始檔超過上限時，先告訴
   使用者並詢問，再決定是否縮小。
2. 複製到這個 Session 所屬 project 的 `artifacts/` 目錄，或你擁有的 task 的 `artifacts/`。只在回覆
   裡寫路徑不算發布。
3. 把標準連結以 Markdown 連結寫進回覆：
   `https://app.clawdline.com/#document=1&machine=<machine>&session=<terminal id>&scope=project&path=<file>`

- `machine` 是 `clawdline cloud status` 印出的機器身分。`session` 是你的 terminal id，要做 URL
  編碼（`%33` 寫成 `%2533`），絕不是 conversation id。`path` 是相對於 `artifacts/` 的路徑。
  task 範圍改用 `scope=task` 並加上 `&task=<uuid>`。
- 連結不帶任何憑證。只有已獲准讀取該 Session 的裝置能播放；沒有公開的影片網址。隱藏路徑段、`..`
  與絕對路徑都會被拒絕。
- 打開連結會在對話上方顯示播放器；回覆中含完整連結時也會顯示縮圖卡片。說「已傳送」之前，先自己打開
  連結確認片長。發布了不等於使用者看過了。

**或直接上傳到 Litterbox。** 給使用者一個 Litterbox 連結就夠了，不必經過 Clawdline 發布；超過 32 MiB
的 MP4 也用這個方法。上傳原始檔：
`curl -F reqtype=fileupload -F time=24h -F fileToUpload=@film.mp4 https://litterbox.catbox.moe/resources/internals/api.php`
（`time` 可為 `1h`、`12h`、`24h` 或 `72h`；不需帳號）。指令會印出 `https://litter.catbox.moe/…`
網址。交出網址前，先把它下載回來，比對大小與 SHA-256 是否和原始檔一致。拿到連結的人在到期前都能觀看，
使用者沒同意以這種方式分享的內容不要上傳。連結過期後，使用者要再看就重新上傳，不要保證舊連結仍有效。


**登錄產出檔案。** 用 Shell 指令產生交付檔案，或助理沒有原生寫檔成功收據時，執行：

```sh
clawdline output add --kind created /absolute/path/to/file
# For a file this Session modified: --kind modified
# For an existing file deliberately delivered: omit --kind (published)
```

只登錄這個 Session 真正產生、修改或明確交付的檔案。不要登錄使用者輸入附件、憑證、快取或其他
Session 的工作。這只記錄原始路徑，不會另存永久副本；要長期交付，先存到受管理的 artifacts 目錄。
桌機與手機都從 Session 標頭的「產出檔案」按鈕開啟同一份紀錄，不使用分頁。原生成功收據涵蓋 Claude
寫入／編輯與 Codex patch 事件，Shell 寫檔仍需這個明確指令。`image send` 也會在索引可用時登錄原圖路徑；
它的暫存圖片與原始檔案各有自己的保存期限。

## 9. 通知使用者

```sh
clawdline notify --title "At most 80 characters" --body "At most 500 characters"
```

也就是 `POST /v1/orchestrator/notify`。只用在使用者正在等的事情上：推播的價值就在於它很少出現。
`--session <terminal>` 讓使用者點通知時直接打開那個 session。

- `409 agent_notify_disabled`：使用者關掉了 agent 通知。不是你的錯；不要重試。
- `409 not_subscribed`：沒有任何裝置訂閱推播。
- `429 rate_limited`：整台機器每小時 30 則，跟所有 child 的通知共用。
- `502 push_failed`：push service 拒絕了；`sent` 和 `failed` 在錯誤裡。

## 9a. 留下需要人處理的便條

長時間工作的 Agent 有一件具體的事需要使用者閱讀、執行或決定，而一般對話訊息容易被後續內容淹沒時，使用便條。便條留在目標 Session 預設收合的「關注」區，未處理時顯示紅點；Agent 可以繼續做不依賴該答覆的工作，使用者可在告一段落時回來看。便條不是進度日誌、Agent 私人提醒，也不是看板決策的授權。同一件事不要重複貼便條。Agent 主動建立便條時，若通知已開啟且裝置已訂閱，Clawdline 也會送推播。

**要在對話中請使用者選擇之前**，先建立一張 `answer` 便條，寫清楚實際問題、決策所需的取捨，以及二至四個完整的建議回覆。點一下按鈕就會把回覆當成對話訊息送出，所以每個 `draft` 單獨閱讀也要清楚。建立後，在對話中簡短提示即可。建立便條或便條被標記為已處理，都不是使用者的答覆；收到對話訊息（點選送出的回覆或使用者自己打的）後，才能執行依賴該決定的動作。建立失敗時，說明失敗並直接在對話中提問。只有需要人判斷的決定才用便條；Agent 能自行決定的例行選擇不用。**非阻塞問題要保留便條：**使用 Codex 的 `request_user_input_async` 時，也建立一張 `answer` 便條，放入相同問題和完整的建議回覆。使用者可以從對話中的選項回答，或稍後回到便條紙回答。建議選項或預先選取的選項都不是答覆；必須等使用者送出訊息。Claude Code 的 `AskUserQuestion` 和 Codex 的阻塞提問畫面會停下來等答覆，不需重複建立便條。Gemini (Antigravity) 遇到選項問題或多選提問時，不應僅在對話中列出文字或依賴原生 `ask_question` 工具，必須建立 `answer` 便條放入完整選項回覆，供使用者在便條紙點選。

Root 與仍在執行的 Clawdline child 都能建立、列出及撤回自己建立的便條。child 仍透過任務結果回報完成；便條不授予 Board 或待辦的擁有權。把便條內容寫成 JSON 檔。沒有 `--target` 時，CLI 透過 `whoami` 找到本存活 Session 的 terminal id。若目標是另一個 Session，才用通訊錄中的存活目標 **terminal id**（`clawdline guide zh-Hant send`）指定 `--target`。`--from` 預設由環境取得本存活 Session 的 conversation id。CLI 自行讀取機器憑證並補上來源、目標身分，不會把憑證放進命令列；成功時印出持久便條 id。結果不確定而需重試時，沿用印出的 `--key`。

```json
{"kind":"answer","title":"Choose a date","summary":"One release date needs your choice.","action":"Choose a date when you have a moment.","reason":"Only you can choose it.","options":[{"label":"Tuesday","draft":"Tuesday works for me."},{"label":"Wednesday","draft":"Wednesday works for me."}]}
```

```sh
clawdline note create --body-file note.json
# For another Session: clawdline note create --target <terminal-id> --body-file note.json
# Only when the person explicitly asked you to create this note:
clawdline note create --requested-by-person --body-file note.json
```

密碼、憑證或 API key 請使用 **Secret Handoff／機密交付**。建立 `kind: "secret"` 的便條，標題、請求動作與原因都不得包含機密；在 `summary` 填入具體的憑證名稱（例如「正式環境 API key」），它會顯示為多行輸入欄位正上方的標籤。`detail`、`options`、`document_url` 留空。使用者在該欄位貼上內容，單行密碼也使用同一欄位。不要請使用者把機密放進建議回覆、一般訊息、文件或指令參數。送出後，目標 Session 可執行 `clawdline secret run <note-id> -- <command> [args...]`；指令會從標準輸入取得一次性的內容，輸出會被抑制。內容於 15 分鐘後或 daemon 重啟時失效；即使接收程式失敗，也已使用掉這次交付。需要時重新請使用者交付，切勿印出內容或透過 shell 對話紀錄傳遞。界線與使用步驟見 `docs/secret-handoff.md`。

`kind` 可為 `read`、`answer`、`action`、`report`、`secret`、`browser` 或 `computer`；`title`、`summary`、`action`、`reason` 必填。`answer` 可提供二至四個選項，每個選項的 `draft` 是按鈕顯示的建議回覆。使用者點一下，Console 就把它當成對話訊息直接送到便條所在的 Session，後面附上便條 ID、標題和待回覆事項，讓接收的 Session 知道使用者回答的是哪張便條；按鈕不顯示這段脈絡。送出成功後，便條才會移到最近已處理。送出失敗時，便條維持待處理，關注按鈕會說明回覆沒有送出。較長內容放 `detail`；`document_url` 可指向真正可讀的 Cloud 文件，建立便條前先驗證文件路徑與檔案。依實際收到的對話訊息行事，不看便條狀態：使用者手動標記已處理的便條，並沒有送出任何訊息。只有使用者明確要求建立便條時才用 `--requested-by-person`；泛稱「完成工作」不算明確要求。加上此旗標時便條仍會顯示，但不會送便條推播。若工作確實卡在答覆上，另記錄等待使用者的狀態；Agent 主動建立的便條已負責關注通知，別再重複送一則。便條不會喚醒 Agent。`browser` 便條提供「接手」按鈕，開啟目標 Session 的即時瀏覽器面板；你仍須在面板中取得控制權，開啟本身不代表輸入操作或核准。

**撤回不再需要關注的便條**

執行 `clawdline note list`，列出歸屬於自己存活 Session 的便條、ID、版本與目前狀態。自己留下的待處理便條已經不再需要關注時，執行：

`clawdline note withdraw --id <便條ID> --version <版本> --reason "前置問題已解決，不再需要選擇。"`

撤回原因必填。只有環境無法識別自己時才加 `--from <存活Session對話ID>`。結果不確定時，沿用 CLI 印出的冪等鍵加上 `--key` 重試。版本過期回傳 `version_conflict`，先重新讀取再判斷；其他來源的便條回傳 `intervention_not_found`；已結束的便條回傳 `intervention_already_closed`，保留原本結果。撤回會移除關注紅點，便條以灰色移到最近紀錄，顯示 Agent 已撤回與原因；這不代表使用者回答或批准。使用者可重新開啟。不要撤回其他 Session 的便條；機器憑證仍為共用，來源欄位不是密碼學上的 Session 隔離。

## 9b. 使用瀏覽器

設定 → Chrome 會依優先順序列出三種瀏覽器，每種各有「自動選用」開關：Agent 原生工具、獨立測試 Chrome，以及使用者日常的 Chrome。選用前先執行 `clawdline browser status`。原生工具是否可用要看你實際擁有的工具，daemon 不會替你執行。尚未執行任何操作前，可以略過明確不可用的選項，再試下一個已開啟自動選用的瀏覽器。已執行或結果不確定的點擊、輸入與破壞性操作，絕不能換瀏覽器重做。

開關只控制自動選用。使用者明確指定瀏覽器時，可以讓**本次 Session**使用，不更改全域開關。只有收到這項實際要求，才能使用 `--browser isolated|user_chrome --explicit`；未加 `--explicit` 的指定仍遵守開關。兩種 Chrome 都必須先載入擴充功能並連上原生主機；只有準備檔案不算完成。明確指定也不能略過緊急停止、使用者接手、尚未完成的操作，或安裝日常 Chrome 所需的同意。

每種 Chrome 分別保留分頁與紀錄；相同分頁編號在不同瀏覽器代表不同分頁。檢視畫面會附上 Session 與模式。Session 開始操作後不會自動換瀏覽器。已設定瀏覽器政策時，新 Session 會收到這些規則；恢復執行仍沿用封存的啟動說明。每個 Clawdline 操作都會記錄，使用者可從這台機器或手機查看與接手。使用者也可以從面板替你的 Session 開分頁；這種分頁一開就由使用者操作，所以收到 `browser_person_controlling` 時要等使用者交回。

```sh
clawdline browser status
clawdline browser open <url>
clawdline browser open --browser isolated --explicit <url>  # only on the person's explicit request
clawdline browser read
clawdline browser click <label>        # or --x <x> --y <y>
clawdline browser type <text>
clawdline browser key <name>
clawdline browser fill --within <section> --label <field> --text <text>
clawdline browser paste --text <text>
clawdline browser select --label <field> <option>
clawdline browser check --label <field> true
clawdline browser wait <visible-text>
clawdline browser upload --label <field> <file> [<file> ...]
clawdline browser upload --drop --label <drop-zone> <file> [<file> ...]
clawdline browser upload --picker --label <picker-button> <file> [<file> ...]
clawdline browser scroll
clawdline browser viewport mobile
clawdline browser screenshot
clawdline browser close
clawdline browser release
clawdline browser --help
```

開新分頁前，先用 `clawdline browser navigate --tab N <url>` 在自己已開的分頁換網址，用完就關閉。目前的 Chrome 擴充功能對每個設定檔裡的各個 Session 或 Bot，最多允許五個仍開著或尚待確認的分頁。

- 依 `read` 顯示的欄位標籤操作。標籤重複時加上 `--within` 指定區塊，空的 `--text ''` 可清空欄位。先確認 `verified`，再用 `wait` 確認網站顯示已儲存。
- 編輯按鍵支援 `SelectAll`、`Clear`、`Copy`、`Cut`、`Undo`、`Redo`。複製及剪下回傳選取文字，貼上使用指定文字，系統剪貼簿由使用者掌控。
- 依序提供使用者明確要求附加的檔案路徑。相對路徑從目前工作目錄解析。給檔案欄位或已連結選檔按鈕的標籤。拖放區加上 `--drop`，有權點擊的獨立選檔按鈕加上 `--picker`。多個路徑需要網頁支援多檔。Clawdline 不限制單檔位元組數。確認回傳的 `files` 清單，再查網站是否完成上傳。本機上傳快照保留 24 小時。跨站 iframe 的選檔操作需要 Chrome 125 以上。
- Bot 使用 `browser_command` 的 `op: "upload"` 和 `args: {label, paths}`。目標為拖放區時加上 `drop: true`，獨立選檔按鈕則加上 `picker: true`。路徑須位於 daemon 所在機器的 Bot 工作目錄內。
- `viewport mobile` 切成網站手機版並重新載入頁面，讓網站送出手機版；`viewport desktop` 恢復視窗版面並重新載入。
- `close` 關閉自己目前的分頁，或用 `--tab N` 指定自己持有的分頁。`release` 只交回控制權，分頁仍開著。使用者已接手的分頁不能關閉。
- 優先用 `read` 和它回傳的 label，不要用座標。只有非看版面不可時才截圖。
- `browser_person_controlling`：使用者已經接手這個分頁。等待，不要迴圈重試。
- `browser_stopped`：使用者停止了 Clawdline 瀏覽器通道。不要重試。
- `browser_setup_required` 或 `browser_extension_missing`：指定的 Chrome 尚未就緒。請使用者到 設定 → Chrome 完成設定；不能假裝安裝完成，也不能把使用者明確指定的瀏覽器換成別的。
- `browser_extension_reload_required`：Chrome 已連線，這項操作需要新版 Clawdline 擴充功能。請使用者到「設定 → Chrome」查看更新步驟。如果已使用固定資料夾，請在 `chrome://extensions` 開啟開發人員模式，再按重新載入箭頭。使用舊資料夾時，需先移到固定資料夾一次。
- `browser_upload_multiple`：一次給一個檔案，或改選支援多檔的上傳欄位。
- `browser_upload_file_access`：這個 Chrome 設定檔未授予擴充功能本機檔案存取權。請使用者用 Chrome 的選檔視窗附加檔案，或由使用者決定是否恢復該設定。
- `browser_disabled`：這種瀏覽器的自動選用已關閉。只有使用者明確指定，才能在本次 Session 使用 `--explicit`。
- `browser_native_tools`：使用實際可用的原生工具；daemon 尚未執行瀏覽器操作。
- `browser_tab_limit`：用 `navigate` 重複使用已開的分頁，或關閉用完的分頁。
- `browser_session_busy` 或 `browser_tab_closing`：等待已接受的操作完成，不可換瀏覽器重做。
- `browser_session_limit`：瀏覽器選擇名額由已儲存的 Session 或 Bot 選擇，以及執行中的 Bot 工作佔用。可在瀏覽器狀態查看用量，沿用已有選擇的 Session，或關閉已結束的 Session，等自動回收後再試。
- 頁面需要使用者本人時——登入、CAPTCHA、付款，或任何有後果的確認——建立一則便條
  （`clawdline guide note`）請使用者接手 Chrome 分頁，然後等待。
- 絕對不要在對話裡要密碼。機密用 Secret Handoff，並用
  `clawdline secret run <note> -- clawdline browser type --stdin` 輸入。
- 除非使用者要求的正是那個動作，否則不要在瀏覽器裡購買、送出訊息、發布、刪除或接受條款。
- 這個設定不授權安裝軟體、更改使用者的 Chrome 或花錢。

## 9c. 電腦操作

使用者在「設定 → Chrome → 電腦操作」開啟電腦操作後，工作中的 Session 可以用 `clawdline computer`
操作允許的桌面 App（`status`、`list-apps`、`list-windows`、
`window-state --window ID [--no-image|--save-image PATH]`、`click --element TOKEN`、
`invoke-menu --window ID <選單> <項目>...`、`type --element TOKEN <text>`、
`press-key --window ID <key>`、`hotkey --window ID <k>...`、`scroll`、
`release --lock-epoch N`、`stop`、`audit`；`clawdline computer --help`）。**每次嘗試使用電腦前都要先問**：
除了 `status` 以外，執行任何指令之前，先在對話中告訴使用者你想在他的電腦上做什麼、用哪個 App、為什麼，
並等使用者送出回覆。使用者同意後才執行指令，即使這項工作是使用者要求的也一樣，因為指令會在他的機器上
跳出核准請求。設定已開啟、先前的核准、建議回覆都不算同意；換新工作或釋放電腦後要再問一次。先在背景、先用
`element_token` 操作；選單列項目（`AXMenuItem`）請用 `invoke-menu`，不要用 `click --element`，
也不要自行傳 `pid`（Clawdline 會由視窗綁定自動帶入）。需要前景輸入的操作（例如 Finder 改名或拖曳）
可加 `--foreground`（須使用者於設定開啟「允許前景操作」）。同一時間只有一個持有者：`computer_busy` 會說是誰。
`computer_person_controlling` 表示等使用者交還；`computer_stopped` 只有使用者能解除；
`computer_driver_quarantined` 表示前一個動作結果不明，絕不重做。畫面需要使用者時（登入、密碼等
祕密、CAPTCHA、付款），建立 kind 為 `computer` 的 Note 請使用者接手，等使用者交還；Bot 則呼叫
`computer_request_takeover`。不要自己輸入祕密：目前沒有平台能證明目標是安全輸入欄位，
`clawdline computer preflight-secret` 會回 `computer_target_unverified`，祕密輸入維持關閉。Session 不能
安裝驅動程式或打開權限提示，這些由使用者在這台機器上操作。詳見 `docs/computer.md`。

## 10. 看板

看板有三種結構——看板項目、Backlog，以及每個 session 自己的待辦清單——而且**上面放什麼由人決定**。
只有在使用者透過 Clawdline 送來的訊息親口要求時，session 才自己建立看板項目；其他時候只能提案。
從不主動建卡片。唯一的例外是 Epic 的負責 Session：Epic 的計畫審查過之後，它可以把 Epic 拆成 Feature、
Issue 項目並指派給其他 Session（`clawdline guide epic`）。

**TODO／待辦／土度跟看板項目一起講，指的就是那個項目的 steps。** 用 `--step` 放到項目上。**不要**
再用 `clawdline todo add` 寫一次。`clawdline todo add` 只用在使用者要你把一份清單記成這個 Session
自己的待辦、而且沒有看板項目的時候。

**使用者要你建立看板項目時。** 只有在他的訊息——透過 Clawdline 送來，所以有 run——明確要求時，
才由你自己建立：

```
clawdline item add --kind feature|issue|epic|refactor|plan --title "…" \
  --step "first step" --step "second step" …   [--description-file f | description on stdin] [--assign-self]
```

項目屬於這個 Session 所在的 Project 時，省略 `--project`：daemon 會用這個 Session 的目錄。
要建到別的 Project，傳入它的目錄或 id。看板項目可指定的每個 Project 與其 id 由
`GET /v1/work/v2/agent/projects` 列出；`clawdline project list` 只列明確登記的目錄。描述是必填，
從 stdin 或 `--description-file` 提供。不要去讀 daemon 的資料庫找 id；回 `project_not_found`
時，指令會列出它接受的 Project。

範例。使用者寫：「開一個看板項目整理 release notes，TODO：起草、檢查連結、發佈。」這就是一條指令，
別的都不做：

```
echo "Clean up the release notes before the next release." | \
  clawdline item add --kind feature --title "Clean up the release notes" \
  --step "Draft the notes" --step "Check the links" --step "Publish"
```

- `item add` 會讀這個對話最新的 run（`GET /v1/orchestrator/sessions/<conversation>/run`），除非用
  `--run` 指定；送出前先印出 Idempotency-Key（用 `--key` 重送同一筆寫入），成功後印出建立的項目和
  每個 step 的 id。它就是 `POST /v1/work/v2/agent/items`，body 是 `{"session_id", "via": {"run"},
  "project_id", "kind", "title", "description", "deployment_policy"?, "steps"?: ["…"], "assign"?: {"mode": "self"} | {"mode": "existing_session", "terminal_id": "…"} | {"mode": "new_session", "assistant"?: "…"}}`，
  回 `201` 和 `{"item", "assigned", "assignment_state"}`。
- Feature、Issue、Epic 預設建好時**不指派給任何人**，放在看板上同類未指派項目所在的地方，並帶著 steps：
  依序是那些 `--step`，沒給的話，就是 description 裡兩列以上的頂層 Markdown 清單。使用者常常只是要你
  先把工作寫下來、之後再做；建立項目不代表項目歸你。`assignment_state` 是 `not_requested`。
- **只有使用者的訊息要這個 Session 現在就去做**（「開個項目然後把它做掉」）時，才加 `--assign-self`
  （`"assign": {"mode": "self"}`）。這樣項目建好時就**指派給你**，phase 是 `assigned`，在同一筆寫入裡
  完成。不會有任何字打進你的 terminal——是你自己要的。照順序做，每一步確認完成後就勾掉
  （`clawdline item steps <item id>`、`clawdline item step-done <item id> <step id>`；做下去發現還少一步，就用
  `clawdline item step-add` 補上），並像任何已指派項目一樣用 `clawdline item phase` 推進 phase（見下文）。
  這樣接下的 Epic，進 implementing 之前要先走完 Epic 流程（見下文）。使用者之後才要你接下你先前建好、
  未指派的項目，就用 `clawdline item claim`（見下文）。Refactor 是可執行的工作：改內部結構、不改外部行為，
  可以指派、帶 steps，phase、gate 與審查開關都和 Feature 相同。Plan 不論有沒有 `--assign-self`，
  都以未指派狀態建在規劃區，不帶 steps（`planning_has_no_steps`）。
- 已登記的 Clawdfather 是工程項目的例外：它不能擁有或修改 Project 程式碼。使用者的訊息明確要求新項目時，
  可以用 `clawdline item add --project <place id> --kind feature --title "…" --assign-new`（或
  `--assign-terminal <id>`）先建立項目，再交給 Project Session。若指派失敗，項目保留為未指派，
  回應會說明 `assignment_error`，使用者可從看板指派；沒有明確要求時先提案並等待接受。
- 使用者會看到卡片上寫著「Session 依你 HH:MM 的訊息建立」，並引用他的原話。
- 拒絕，每一種都什麼都不寫：`run_unknown`（沒指名 run，或沒有這個 run）、`run_expired`（超過一天）、
  `run_other_session`（那是傳給別的 Session 的訊息）、`session_not_found`、`child_session`（child 用
  `result.json` 回報）、`project_not_found`、`project_mismatch`（一般可執行項目必須在你工作的 Project
  裡）、`too_many_steps`（超過 128）、`run_items_exhausted`（一則訊息最多撐五個項目）。
- **沒有 run**——使用者是直接在 terminal 打字，或這個 Session 是由指派開出、不是由訊息開出，所以
  `item add` 回 `no_run` 或 `run_unknown`：改用 `clawdline item propose`（見下文），並告訴使用者到
  看板的 Agent 提案裡接受它。

絕對不要主動建立看板項目，也不要一次建好幾個來規劃推測性的工作。

**取消使用者要求移除的看板項目。** 使用者透過 Clawdline 傳來的訊息必須明確指出項目，並要求移除或取消。
先讀取項目並確認 ID；不要把計畫變更或無關訊息當成取消授權。使用
`clawdline item cancel <item id> --reason "使用者要求移除的原因"`。

`item cancel` 預設讀取此對話最新的 run 和項目目前的版本；也可用 `--run` 或
`--expected-version` 明確指定。它附上 Idempotency-Key，呼叫
`POST /v1/work/v2/agent/items/<id>/cancel`，body 為
`{"session_id", "via":{"run"}, "expected_version", "reason"}`。項目會離開進行中的看板和
Session 清單，但取消紀錄與原因仍保留在稽核紀錄中。沒有 run、run 已過期、run 屬於其他 Session、
版本過期、項目已結束，或沒有原因時，什麼都不改。使用者也能直接在看板取消項目。
絕對不要自行決定取消。

**認領使用者指給你的看板項目。** 使用者透過 Clawdline 傳來的訊息要你接下看板上某個已經存在的項目——
「把 release notes 那個項目接走」「認領 <item id>」——就認領它，一條指令：

```
clawdline item claim <item id>
```

- `item claim` 會讀這個對話最新的 run，除非用 `--run` 指定；接著讀項目拿到 version，送出前先印出
  Idempotency-Key（用 `--key` 重送同一筆寫入），成功後印出項目。它就是
  `POST /v1/work/v2/agent/items/<id>/claim`，body 是 `{"expected_version", "session_id", "via": {"run"}}`，
  而且只會把項目指派給**你，也就是那則訊息送達的 Session**——裡面沒有任何欄位能指名別的 Session 或
  terminal。
- 之後這個項目看起來就跟使用者從看板把它指派給你一模一樣：你是 owner，phase 變成 `assigned`，原本沒有
  steps 的話會從 description 的清單補上——用 `--kind` 認領的 Plan 例外：它的 description 是分析，
  不會補上任何 step，請你自己用 `clawdline item step-add` 加。不會有任何字打進你的 terminal。照任何已指派項目的做法做（見下文）。
- 使用者會看到卡片上寫著「Session 依你 HH:MM 的訊息認領」，並引用他的原話。
- 拒絕，每一種都什麼都不寫：`run_unknown`、`run_expired`、`run_other_session`、`session_not_found`、
  `child_session`（同 `item add`）；`work_not_found`；`project_mismatch`（項目在你沒在工作的 Project）；
  `item_assigned`（已經有 Session，或正在為它開一個——只有使用者能把項目從一個 Session 移到另一個）；
  `item_terminal`（已完成或已取消）；`planning_not_assignable`（Plan 留在規劃區；Epic 和 Refactor 可以認領）；
  `version_conflict`（項目變了，重跑一次指令）；`run_claims_exhausted`（一則訊息最多撐五次認領）。
- **沒有 run** 會回 `no_run` 或 `run_unknown`：把項目留給使用者指派。

**把看板項目指派給使用者要的新 Session。** 使用者透過 Clawdline 傳來的訊息要你把某個尚未指派的 Feature
或 Issue 交給一個新 Session——「幫 <item id> 開一個 security Session」——就指派它，一條指令：

```
clawdline item assign <item id> --new [--assistant claude|codex] [--model m] [--persona <id>]
```

- 項目不是任何 Epic 的子項目時，`item assign` 會跟 `item claim` 一樣讀這個對話最新的 run，除非用 `--run`
  指定。它就是 `POST /v1/work/v2/agent/items/<id>/assign`，body 是 `{"expected_version", "session_id",
  "mode": "new_session", "assistant"?, "model"?, "persona"?, "via": {"run"}}`，開出來的新 Session 跟使用者
  自己在看板選「新 Session」開的一樣。
- 卡片上會寫「Session 依你 HH:MM 的訊息指派」，引用他的原話，並標出新 Session 帶的角色。
- 拒絕，每一種都什麼都不寫：`item claim` 的那些（`run_unknown`、`run_expired`、`run_other_session`、
  `session_not_found`、`child_session`、`project_mismatch`、`item_assigned`、`item_terminal`、
  `version_conflict`，以及 `run_claims_exhausted`：認領和指派共用一則訊息的五次）；`kind_person_assigns`
  （只能是 Feature 或 Issue）；`new_session_only`（要自己接就用認領）；`unknown_persona`；
  `persona_disabled_for_auto_assignment`（這個角色在該 Project 關掉了自動指派）。

絕對不要主動認領或指派項目——只處理使用者訊息指名的那一個——也不要用使用者的
`POST /v1/work/v2/items/<id>/assign`，那條會拒絕 Session（`session_cannot_create_item`）。Epic 的負責
Session 也用 `clawdline item assign` 指派那個 Epic 自己的子項目（`clawdline guide epic`）。

**提議一個看板項目。** 看板上的 **Agent 提案**佇列只由這一條路由餵進去。請用指令，它會自動帶入這個
Session 與 Project：

```
clawdline item propose --kind issue --title "…" --reason "…" --acceptance-file accept.md \
  --source-todo <your to-do id> [--project <id|directory>] < description.md
```

來源是看板項目時，用 `--source-item <項目 id>` 取代 `--source-todo`。沒給 `--project` 時，
以指令所在目錄為 Project。底層路由是：

```
POST /v1/work/v2/agent/proposals     (Idempotency-Key required)
{"project_id": "<place id>", "kind": "feature" | "issue" | "epic" | "refactor" | "plan",
 "title": "…", "description": "…", "reason": "why this is worth doing",
 "suggested_acceptance": "what would count as done", "session_id": "<your conversation id>",
 "source_work_id": "<uuid>" or "source_todo_id": "<uuid>"}
```

- `project_id` 是 `GET /v1/work/v2/agent/projects` 裡的某個 `id`，或 Project 的目錄。
- 一定要有一個來源：讓你發現這件事的看板項目或待辦，屬於哪個 Session 都可以
  （`proposal_source_required`；來源不存在時回 `proposal_source_invalid`）。從使用者要求而來的提案，要引用它來自
  的那筆待辦——所以路徑是：使用者提出要求、你用 `clawdline todo add` 記下來（見下文）、再以那筆待辦
  的 id 提案。
- 提案要用一般人能直接理解的白話（plain language）：`title` 說可感受到的結果，`description` 說會改什麼，`reason`
  說為什麼現在值得做，`suggested_acceptance` 說完成後可以觀察到什麼。四欄都必填；不要拿未解釋的
  縮寫、內部識別碼、程式路徑或實作術語當成主要說明。看板會先顯示標題、來源與原因；使用者按
  **Explain／詳細說明**後才展開「會改什麼」與「完成後會看到什麼」。
- **要提一個帶 steps 的項目**，就在 `description` 裡寫兩列以上的頂層 Markdown 清單。使用者接受並
  指派這個項目時，每一列都會變成它的一個 `steps`（見下文）。
- `201` 會回傳這筆待決提案。使用者在看板的 Agent 提案佇列裡接受、編輯或拒絕；在那之前它不會變成
  看板項目。拒絕：`invalid_proposal`、`proposal_too_large`、`project_not_found`、`proposals_full`。

**較舊的提案路由。** `POST /v1/orchestrator/proposals`（在對話裡問過之後再呼叫 `…/<id>/asked`）
仍然有效：child 用自己的 task secret 和 `task_id` 在這裡登記 leftover，root 的工作線提案也在這裡拿到
「現在問還是先擱著」的 `instructions`。它的列出現在舊的「待確認」區，**不在** v2 看板的 Agent 提案
佇列裡，所以這不是把項目放到使用者看板上的方法。

**請使用者做決定。**

```
POST /v1/orchestrator/decisions     (Idempotency-Key required)
{"session_id": "…", "work_id": "<the Board item this is about>", "question": "…", "options": [{"id": "a", "label": "…"}, …],
 "default": "a", "blocking": true, "due_in_minutes": 1440}
```

項目必須仍開啟，而且由這個 Session 負責；看板會把問題放在那張項目卡裡，讓人看得到脈絡
（`decision_source_required`、`decision_source_not_found`、`decision_source_invalid`、
`decision_source_closed`）。二到四個選項；`default` 必須是其中之一，也就是沒人回答時會採用的選項
（7 天後，除非 `due_in_minutes` 指定 60–10080）。只有 `blocking` 的 decision 會推播。用
`GET /v1/orchestrator/decisions/<id>` 讀答案。

**回答的是使用者；Session 只能代轉他說的話。** proposal、decision 和看板項目都在 `/v1/work/…`
底下回答。Session 要寫進去，必須指名帶著使用者那句話的 run：`"via": {"run": "<id>"}`，沒帶就被
拒絕（`403 session_cannot_decide`）。用 `GET /v1/orchestrator/sessions/<conversation>/run` 讀最新的 run；
捏造、過期、屬於其他 Session 或早於問題的 run 都會具名拒絕。使用者直接在 terminal 打的字沒有 run，
請他透過 Clawdline 回答，或由他自己在 console 操作。

**你待收的 child。** `GET /v1/orchestrator/sessions/<conversation id>/todos`——用 conversation id 指名，
不是 terminal id（否則回 `409 session_id_is_terminal`）。這些項目由 broker 根據 task 的事實開啟和關閉；
你不需要寫任何東西。

每個 turn 的邊界、宣告自己閒置之前，也要讀
`GET /v1/work/v2/agent/session-todos/<conversation id>`。其中的 `assigned_items` 是使用者交給這個
Session 的看板項目，`recent_items` 是這個 Session 最近完成的項目，`direct_todos` 是快速交辦，`unacknowledged_completions` 是你還沒 ACK 就已經結束的 child（第 5 節）。這條
pull 路徑讓工作中收到的指派先等著，不會打斷目前的 turn。完成目前的 turn 之後，把 assigned item 當成
下一件自己負責的工作，並用 `clawdline item show <id>` 讀取完整內容（含文件內文）。

**使用者送來的待辦。** 訊息最後一行如果是
`(Clawdline to-do <id>. When it is done: clawdline todo done <id>)`，那就是使用者從 Clawdline
送來的一筆 `direct_todos`；那一行上面的文字才是交辦內容。把事情做完，驗證確實完成之後，**在回報這個
turn 之前**先執行 `clawdline todo done <id>`（用那一行的 id）——否則工作做完了，那一列在使用者的清單上
還是開著。還沒做完的就讓它開著。`clawdline session report` 會在 stderr 列出所有送給這個 Session、
還沒勾掉的待辦（§7）。

**在 turn 邊界接手使用者的下一筆待辦。** 只有 turn 邊界讀到的待辦回應是 `"auto_take": true`，才代表
使用者開了這個設定（設定 → 工作流程）；`false`、沒有這個欄位，或出現 `auto_take_unknown`，都要把每一列
留給使用者自己送。設定開著時，**必須以下條件全部成立**：目前的工作已做完並驗證；你沒有在等使用者——
你剛才沒有提問、沒有給選項、也不需要他做決定或核准；而且你先前接手的待辦都已完成。這時接手
`direct_todos` 裡最舊的一列：由使用者寫的（`created_by` 不是這個 conversation），而且沒有 `sent_at`、
`taken_at` 或 `completed_at`：

```
clawdline todo take <to-do id>
```

它是帶 `{}` 與 Idempotency-Key 的 `POST /v1/work/v2/agent/session-todos/<conversation id>/<to-do id>/take`，
不會在你的 terminal 打任何字。在同一個 turn 裡把這一列當成使用者送來的交辦去做，驗證完成後，在回報之前
執行 `clawdline todo done <id>`。一次只接手一列。拒絕代碼：`todo_auto_take_off`（設定沒開；留著那一列）、
`todo_not_next`（會指出應該接手哪一列）、`todo_take_pending`（先完成它指出的那一列）、
`todo_already_sent`（使用者已經用訊息送出）、`todo_session_created`（你自己的待辦不需要接手）、
`todo_completed`。

**使用者要求時，寫你自己的待辦。** 只有在使用者明確要求這個 Session 把工作記成 Clawdline 待辦——
或交給它一份多項清單並說要在那裡追蹤——才寫進這個 Session 自己的清單：

```
clawdline todo add "first item" "second item" …     (or one item per non-empty stdin line)
clawdline todo list
clawdline todo done <to-do id>
```

`todo add` 就是 `POST /v1/work/v2/agent/session-todos/<conversation id>`，body 是
`{"todos": [{"text": "…"}, …]}`，並先印出它使用的 Idempotency-Key（用 `--key` 重送同一筆寫入）。
一次呼叫帶 1–20 列、每列最多 8 KiB，整個請求在 96 KiB 以內，全部寫入或全部不寫；會讓這個 Session
的未完成待辦超過 500 筆的清單會整批被拒（`direct_todos_full`）。成功回 `201` 和依原順序排列的各列。
conversation 必須是這個 daemon 認得的 live Session（`conversation_id_malformed`、
`session_not_found`）；Clawdline child 會被拒（`child_session`），它照樣用 `result.json` 回報。

絕對不要自己主動這樣做，也不要拿來規劃推測性的工作。每一列在確認做完之後才用
`clawdline todo done <id>` 完成。使用者會看到這些列標示為 Session 建立，而且只有使用者能傳送或刪除
它們。它們不是看板項目，也不會出現在看板上。待辦是目前這個 Session 裡的一串雜事；看板項目是使用者要在
看板上追蹤的工作——他要的是這個時，用 `clawdline item add`（見上文），清單以項目的 `--step` 放進去，
絕不同時再寫成待辦。

如果使用者的意思很清楚：你剛完成的那個項目其實還沒做完，就由你自己修正看板；不要讓它繼續留在
「最近完成」、另開替代項目，或要求使用者替你重開。先重讀項目取得目前版本，再呼叫：

```
POST /v1/work/v2/agent/items/<id>/reopen     (Idempotency-Key required)
{"expected_version": <version>, "session_id": "<conversation id>",
 "reason": "The concrete behavior or acceptance claim that remains unfinished"}
```

只有在對方明確指向你剛完成的項目時才使用。這條路由只接受最後由同一個 Session 釋放指派的
`done` 項目；它不能推翻使用者的取消，也不能拿走另一個 Session 的完成項目。成功時會保留先前證據、以
新 cycle 回到 `implementing`、恢復這個 Session 為 owner，並把原因寫入不可變的項目歷史。原因最多
8 KiB。語意含糊的追問不構成修改看板的授權。

負責項目的 Agent 需要使用者動手或做選擇時，就開一個 decision 並等它。先開一個關於這個項目的 decision
（`POST /v1/orchestrator/decisions`，帶這個項目的 `work_id`、二到四個選項、`default` 和期限；要使用者動手時，
選項可以是 `{"id": "done", "label": "我做好了"}` 和 `{"id": "cannot", "label": "我沒辦法"}`），再用
machine-authenticated route 讓項目指向它：

```
PATCH /v1/work/v2/agent/items/<id>/edit     (Idempotency-Key required)
{"expected_version": <version>, "session_id": "<conversation id>",
 "condition": "waiting_user", "decision_id": "<the decision's id>"}
```

decision 必須存在（`decision_not_found`）、是這個 Session 開的（`decision_other_session`）、關於這個項目
（`decision_other_item`），而且還沒結束（`decision_not_open`）；在其他 condition 帶 `decision_id` 會得到
`decision_requires_waiting_user`。沒有 decision 的 `waiting_user` 會以 `waiting_user_requires_decision` 拒絕。
使用者在看板卡片或「等你決定」回答；decision 被回答，或到期由 default 生效時，daemon 會在同一筆寫入清掉項目的
`waiting_user`、把答案記在項目上，並在這個 Session 閒置時把所選選項的 id 與 label 打進來。要自己停止等待，就用
同一路由把 `condition` 設成空字串（或其他 condition）；decision 隨即變成 `withdrawn`、離開「等你決定」，項目被
釋放、改派、取消或完成時也一樣。回答已 withdrawn 的 decision 會以 `decision_withdrawn` 拒絕。

**本輪擷取的規劃與驗證 gate。** `planning_gate` 預設開、`verify_gate` 預設關；
`clawdline setting get|set planning_gate|verify_gate` 接受 `on/off` 或 `true/false`。每輪第一次成功
指派時固定兩個值；同輪改派或之後改全域設定都不影響本輪。規劃 gate 開啟的 Epic 與 Feature 在進入實作前
須有驗收條件。Epic 仍須計畫與獨立審查；Feature 只有在使用者勾選「需要獨立審查」時才需要（見下文）。Issue 不受規劃 gate 約束。規劃關閉時，
Epic 也跳過強制計劃。兩者皆開會先規劃再獨立驗證；只開規劃沿用一般 Merge 驗證；只開驗證會跳過規劃，
但仍檢查固定候選提交；兩者皆關走一般流程。使用者不必在看板填寫驗收條件。受 gate 約束的項目若尚無
驗收條件，負責 Session 在指派後、跨過 gate 前，用 `clawdline item acceptance <item id> --body-file <file>`
寫入可觀察的 Markdown 條件。若人透過 Clawdline 明確要求這個 Session 修改已寫入的驗收條件，用
`clawdline item acceptance-revise <id> --run <message run> --expected-version <item version> --body-file <file>`；
項目版本是 `clawdline item show <id>` 印出的 `item version N` 那一行（`item steps` 只印驗收版本）；訊息的 run 從
`GET /v1/orchestrator/sessions/<conversation>/run` 讀。只根據該訊息提出的修改內容重寫完整文件。
負責 Session 只能首次補上空白內容；後續一般修訂由使用者處理，或由 Epic
owner 依有理由的驗證升級決定修訂。進入 Merge 前改動驗收會使舊 PASS 與覆核失效；進入 Merge 後即鎖定。

本輪驗證 gate 開啟時，先在已 commit、乾淨且登記過的 worktree 執行
`clawdline item phase <id> verifying`；CLI 送出目前 branch 與完整 HEAD，daemon 核對 Project、
本輪起點、Git tree 及驗收 digest。獨立唯讀 Codex checker 對 Issue 使用 `code-reviewer`、對 Epic
使用 `reality-checker`；有參考圖片或設計文件的 Feature 使用 `evidence-collector`，其他 Feature
使用 `reality-checker`。具型別的結論只有 `PASS`、`FAIL`、`NEEDS_WORK`；無法驗證的主張須說明原因，
不能授權 Merge。缺少或格式錯誤的結果是技術失敗，僅有一次有界重試，之後升級處理。Epic 的最後端到端
驗證要等所有子項目結束，且受影響的元件已整合成可執行的候選版本。先由各子項目做針對性測試，Epic
負責人做跨元件基本檢查；不要拿假資料畫面、未整合分支或未完成的 API 派出瀏覽器／多帳號端到端驗證。
派工前要確認驗證員能用已授權的瀏覽器或等效本機工具打開目標網址，並有測試帳號、資料及來源權限；
brief 要寫明使用途徑。`--permission-mode full` 本身不會賦予瀏覽器權限。工具預檢失敗時先解決存取問題，
不要把另一位驗證員派進同一個阻礙；預檢失敗不算開始端到端驗證。每個 Epic 原則上只安排一輪完整端到端驗證，
不要對每個子項目或每次修訂各做一輪。修正缺陷後只重驗受影響情境；只有驗收範圍或整合邊界有重大變動，
才記錄理由並重做完整一輪。`verifying → merging` 須有對應候選提交及驗收的有效 PASS，或記錄原因的明確
覆核；一段自行撰寫的驗證敘述沒有授權力。連續三次 FAIL 先交給仍在線的上層 Epic owner，該 owner
不可用時交給使用者；技術失敗另行升級。只有指定的上層 owner 使用
`POST /v1/work/v2/agent/items/<id>/gate-decision`；使用者使用
`POST /v1/work/v2/items/<id>/gate-decision`，Agent 不可代用使用者路由。看板分別標出 AI、使用者和
技術覆核，絕不當作 checker PASS。詳情容量額滿時，使用者先下載
`GET /v1/work/v2/items/<id>/gate-export` 並核對 manifest digest，再以該 digest 和項目版本確認
`POST /v1/work/v2/items/<id>/gate-purge`。只清除符合條件的已結束詳情；總計、最新事實及稽核仍保留。

**推進 phase。** 負責項目的 Session 自己把項目推過執行階段。其他 Session 也可以推，關卡一樣；
負責人不變，項目歷史會記下是誰推的。turn receipt 或清掉 condition 不會推動它。phase 不是 `…/edit` 的欄位（`phase_not_editable`）。每一步所說的事真的發生了，
才執行那一步：

```
clawdline item phase <item id> implementing                  # when you start
clawdline item phase <item id> verifying                     # the change exists; now check it
clawdline item phase <item id> merging --verification "what was run and what it showed"
clawdline item phase <item id> deploying --commit <sha> --target main --remote origin
clawdline item phase <item id> deploying --commit <sha> --target main --remote origin --landing-project <place id>
clawdline item phase <item id> deploying --no-landing-reason "why there is no code to land"
clawdline item phase <item id> done --deployment "what went live, where, which version"
clawdline item phase <item id> done --no-deployment-reason "why nothing needs deploying"
```

指令會先讀項目的 version，印出 Idempotency-Key（用 `--key` 重送同一筆寫入），成功後印出項目。它就是

```
POST /v1/work/v2/agent/items/<id>/phase     (Idempotency-Key required)
{"expected_version": <version>, "session_id": "<conversation id>", "next": "<phase>",
 "verification"?: "…", "landing"?: {"commit", "target", "remote", "project"?},
 "no_landing_reason"?: "…", "deployment"?: "…", "no_deployment_reason"?: "…"}
```

- 一次走一步：`assigned → implementing → verifying → merging → deploying → done`。`verifying` 可以
  退回 `implementing`；`merging` 可以退回 `implementing` 或 `verifying`。本輪擷取的 verify gate 關著
  的項目，也可以憑 landing 證據（見下）從 `implementing` 直接進 `deploying`，`verification` 可帶可不帶；
  gate 開著的項目走這一步會被 `verification_gate_on` 拒絕，要走完整條線。除此之外不能跳過任何一步，
  `done` 只能從 `deploying` 進入。
- `merging` 要帶 `verification`。`deploying` 要有 landing：這個項目的 broker child 已經 land，或用
  `landing` 指名一個 commit，daemon 要在 Project 的本機 `target` branch 和
  `refs/remotes/<remote>/<target>` 上都找得到它——先 push。工作落在別的 repository 時（後端項目、
  改動卻是前端的 commit），用 `landing.project`（`--landing-project`）指名那個 Project 在
  `GET /v1/places` 的 id，daemon 就改在那裡找 commit——Project 目錄裡的巢狀 repository（`cloud/`）在這裡
  算是它自己的 Project。證明會寫成 broker 的**root landing 記錄**，只寫一次：同一個項目、repository、
  commit 和 target 再記一次，還是同一筆。項目歷史以 `landing_id` 指向它，`clawdline landings --work-id
  <item id>` 也會列出它。進 `deploying` 之前，daemon 會立刻問 git 綁定 child 的 branch 是否已 merge，
  所以剛剛做的 merge 不用等 broker 下一輪檢查就算數。沒有程式碼的工作改帶 `no_landing_reason`
  （`--no-landing-reason`）取代 landing；跟 `landing` 一起送會被拒 `invalid_landing_evidence`，綁定
  child 還欠 landing 時拒 `landing_owed`（並指名 task），綁定 child 已經 land 時拒 `landing_recorded`。
  `done` 要帶 `deployment` 或
  `no_deployment_reason`，由項目的 `deployment_policy` 決定（`required` 只收 `deployment`，
  `not_required` 只收 `no_deployment_reason`，`agent_decides` 兩者皆可）。所有 step 都要先完成。
- `done` 會釋放你的指派，項目移到這個 Session 的「最近完成」。需要結案報告時（見下文）
  要在這之前加上。
- 拒絕：`invalid_transition`（不是下一個 phase，或缺它要的證據）、`steps_incomplete`、
  `session_required`（請求沒有指明 Session）、`item_unassigned`、`item_terminal`（要由人重開）、`evidence_unknown`、
  `direct_landing_not_applicable`、`invalid_landing_evidence`、`landing_project_not_found`、
  `landing_commit_unresolved`、
  `landing_target_unresolved`、`landing_not_on_target`、`landing_remote_unresolved`、
  `landing_not_published`、`landing_owed`、`landing_recorded`、`landings_full`（一個項目最多保留 64 筆
  root landing），以及 `version_conflict`：重讀後再送。因為缺 landing 而被拒時，訊息最後會附上 broker
  剛剛查到的情況（branch 還沒 merge、repository 讀不到）。

**一個指令收尾。** 工作 landing 之後，`clawdline item finish <item id>` 在同一個交易裡把項目從
`implementing`、`verifying`、`merging` 或 `deploying` 走到 `done`：

```
POST /v1/work/v2/agent/items/<id>/finish    (Idempotency-Key required)
{"expected_version": <version>, "session_id": "<conversation id>", "verification"?: "…",
 "landing"?: {"commit"?, "target"?, "remote"?, "project"?}, "no_landing_reason"?: "…",
 "deployment"?: "…", "no_deployment_reason"?: "…"}
```

- 每一步都是 `item phase` 會走的那一步，過同樣的 gate，各寫一筆 `item.phase_changed`；任何一步被拒，
  整個都拒，什麼都不寫。
- landing 是讀出來的，不是打出來的：有 gate 的項目，commit 是 gate 授權的 candidate；沒有的話是綁定
  child landing 的 commit；target 是那些 landing 記的 branch；remote 是那個 branch 追蹤的 remote。你給的
  欄位優先，結果照 `item phase deploying` 的方式向 git 驗證。本輪擷取的 verification gate 仍然要 PASS：
  有 gate 的項目從 `implementing` 收尾會被拒 `verification_candidate_required`，所以先在 candidate
  worktree 用 `item phase` 進 `verifying`，等 PASS，再收尾。
- 剛剛 merge 的綁定 child branch，由收尾本身記成 landed：daemon 在讀 landing 之前先問 git，所以 merge
  之後還回 `landing_required`，代表 branch 不在任何 target 上，拒絕訊息會說 broker 查到什麼。
- 沒有程式碼的工作：`clawdline item finish <item id> --no-landing-reason "…" --no-deployment-reason "…"`，
  規則跟 `item phase` 相同。
- 已經 `done` 的項目照原樣回覆、什麼都不寫，所以同一個 landing 看到兩次也不會再動。
- 拒絕代碼另有 `verification_required`、`landing_required`、`deployment_required`（那一步缺的說明）、
  `landing_target_unknown`、`landing_remote_unknown`、`landing_remote_unreadable`、
  `landing_ambiguous`（用旗標指名）、`landing_owed`、`landing_recorded` 以及 `finish_not_started`（還在
  `implementing` 之前）。

已指派的項目可能帶有 `steps`。成功指派時，description 裡兩個以上的頂層 Markdown 列點可以自動成為
steps（曾經是 Plan 的項目不會），用 `clawdline item add` 建立的項目則帶著它的 `--step`；每一列都是父項目清單上的一個 step，不是另一張看板項目。確認完成一列後，用
`clawdline item step-done <item id> <step id>` 勾掉；它送出
`POST /v1/work/v2/agent/items/<item-id>/steps/<step-id>/complete` 與 `{"session_id"}`。Agent 路由上的
`expected_version` 可省略：省略時寫入作用在當下的版本；有帶（`--expected-version`）就會比對，過期的版本回 `version_conflict`。
只要還有任何 step 未完成也未取消，`done` 轉換就會以 `steps_incomplete` 拒絕；父項目的 phase 前進不會偷偷把
step 勾成完成。
與使用者討論後，若確定某個步驟已不再需要，用
`clawdline item step-cancel --reason "<why it is no longer needed>" <item id> <step id>`。
它送出 `POST /v1/work/v2/agent/items/<item-id>/steps/<step-id>/cancel` 與
`{"session_id", "reason"}`。原因必填，最多 8 KiB。取消會保留原標題、執行者、時間與原因，
完成資訊維持空白，也不再阻擋 `done`。看板和 Session 會標示「已取消」，數量與完成分開。
之後又需要做時，用 `clawdline item step-reopen <item id> <step id>`（對同一步驟的 `/reopen`
送出 `POST` 與 `{"session_id"}`）恢復待辦，它會再次阻擋 `done`。
這些路由沿用完成步驟的未結案檢查、可選版本及冪等保護；項目未結案時任何 Session 都能用，歷史會記下是誰。已完成的步驟不能取消；已取消的步驟
必須先恢復才能標記完成。兩個指令都不能修改已結案項目。取消和恢復都會留在項目歷史中。
不可為了結案而取消尚未做完的工作，也不可把缺少核准解讀為取消。
拒絕碼：`reason_required`、`reason_too_large`、`step_completed`、`step_cancelled`、
`step_not_found`、`session_required`、`item_terminal`、`version_conflict`。處理狀態衝突前先讀取目前項目，
不要自行改成完成或取消。

**自己把項目拆成 steps。** 你負責的項目還沒有 steps、而工作要分階段做——好幾個要各自驗證的改動，或
動到系統裡不只一個部分——就在動手實作之前，自己把它拆成有順序的 steps：兩到八個具體、各自能驗證的
步驟。單純一次就改完的事**不要**拆 steps，也不要為了有清單而湊數。做下去發現比想像的大，再補上那一步。

```
clawdline item step-add <item id> "Wire the route" "Cover it with a test" "Say it in the guide"
```

標題直接當參數給，或從 stdin 一行一個（空行略過）。指令每加一個標題前都會重讀項目，寫入前先印出
Idempotency-Key，最後印出精簡回執及 `item show` 提示。每個標題就是一次只有 owner 能送的請求：

```
POST /v1/work/v2/agent/items/<id>/steps     (Idempotency-Key required)
{"expected_version": <version>, "session_id": "<conversation id>", "title": "…", "position": <n>}
```

`"position"` 取現有最後一個 step 的下一號，因為 steps 是照 position 排序的。之後每一步確認完成，就用
`clawdline item step-done` 勾掉。這不是看板項目和待辦禁止的「主動建立」：項目本來就是你的，steps 是
讓使用者看到你手上這件工作分成哪幾段。

如果 issue 或 incident 必須經過深入調查，才找出 root cause（根因），或必須排除多個看似合理的解法才
確認真正修正，請在把項目推進 `done` 之前加入一份給使用者閱讀的結案報告。直接觀察就能確認的直觀修正
不需要報告。把發生了什麼、root cause、修改內容、驗證方式，以及仍存在的邊界寫進一個檔案，然後：

```
clawdline item doc <item id> --role completion_report --title "Completion report" --body-file report.md
```

它替你送出 `POST /v1/work/v2/agent/items/<id>/documents`（欄位列在本節的 Epic 部分，
`clawdline guide zh-Hant epic`）。自己組的 curl 沒帶指令讀的憑證，打這條路由會回 `401 unauthorized`。body 是 Markdown，最多 64 KiB。寫給提出問題的人讀，不要貼成原始 debug log，也不要放入私密資料。只有
尚未結案的 active owner 能加入；版本衝突時先重讀。結案報告是具名敘述，不取代驗證、landing 或部署
證據；有報告時，它會留在已關閉的看板項目，並可從 Session 的「最近完成」列直接打開。

`/v1/board` 是 Swift app 的舊卡片，唯讀。landing 是 broker 的事實：項目永遠不會被人手動標成已 landing
（`422 landing_is_broker_fact`）。

### Epic 與 Feature：照使用者的「需要獨立審查」勾選決定

本輪規劃 gate 開啟的 Epic 仍須計畫及獨立審查。Feature 上有使用者設定的「需要獨立審查」勾選框
（項目欄位 `review_required`，`clawdline item steps <id>` 會印出來）。只有使用者能在看板上設定；你不能改，
也不要自己判斷這個 Feature 的風險。daemon 在你要求進入 `implementing` 時才讀這個值。

- **沒勾**（預設）：寫好簡短可觀察的驗收條件，實作後做針對性測試即可。不要為審查寫計畫、
  不要派 `plan_review` child，也不要記錄風險判讀。
- **有勾**，以及所有規劃 gate 開啟的 Epic：走以下計畫審查流程。

如果你覺得沒勾的 Feature 應該審查，直接跟使用者說，由使用者決定要不要勾；Agent 沒有向 daemon 要求審查的途徑。

1. 仔細規劃，把計畫寫到項目上：
   ```
   clawdline item doc <item id> --role plan --title "Plan" --body-file plan.md
   ```
2. 派一個唯讀 child，brief 是嚴格審查這份計畫——缺了什麼、哪裡錯、哪裡有風險：
   ```
   clawdline dispatch --kind plan_review --work-id <item id> --claims "" …
   ```
3. 等 child 結束。帶 `--work-id` 派出、以 success 結束的審查 child，會自動把審查收據記到項目上，
   成為 `plan_review` 文件；到 `GET /v1/work/v2/items/<id>` 的 `.documents` 確認。只有找不到時——
   例如派出時沒帶 `--work-id`——才手動記錄：
   ```
   clawdline item doc <item id> --role plan_review --title "Plan review" --reference <task id> --body-file review.md
   ```
   同一個 task 再跑一次這個指令也沒關係：它會回覆已經存在的那份文件。想給使用者看計畫因此改了
   什麼的簡短摘要，另寫一份 `other` 文件，不是第二份審查。
   Feature 的計畫在審查後修訂時，若仍在原審查的風險邊界內，於修訂計畫之後新增標題為
   `Review boundary assessment` 的 `other` 文件，JSON 寫
   `{"new_risk_boundary":false,"reason":"具體說明"}`。跨越新的或無法確認的邊界才派一次針對性複審。
   Epic 保留原有最多兩次強制審查的規則。
4. 用 `clawdline item step-add <item id> …` 把工作拆成 steps。
5. 這些都做完，才 `clawdline item phase <item id> implementing`。

計畫須排出驗證順序：各實作子項目先做自己的針對性測試；Epic 負責人整合受影響的元件並完成最小的
跨元件基本檢查；整合後的候選版本可正常運作，才派真正的端到端驗證與必要的獨立 UX／產品審查。
派工前確認驗證員的瀏覽器使用途徑、目標網址、測試帳號、資料與權限。瀏覽器不可用時先排除問題或改用
等效的本機瀏覽器測試工具，不要反覆派只會碰到同一障礙的唯讀驗證任務。預檢失敗不算一次驗證。
每個 Epic 的穩定版本原則上只做一輪完整端到端驗證；小修正只重驗受影響的流程。只有驗收範圍或
整合邊界有重大變動，才記錄理由並重做完整一輪。

`clawdline item doc` 會先讀項目的版本和最後一份文件的位置，送出前印出 Idempotency-Key（`--key`
重試同一筆寫入），做完印出項目。內容來自 `--body-file` 或 stdin。它就是
`POST /v1/work/v2/agent/items/<id>/documents`，body 是
`{"expected_version", "session_id", "role", "title", "body", "reference", "position"}`；role 有
`spec`、`design`、`test`、`deploy`、`completion_report`、`other`、`plan`、`plan_review`。

要改版一份文件，就用同樣的 `--role` 和 `--title` 再寫一次：daemon 會取代它的內文、reference 和位置，
保留同一個 id，版本號加一，並記下 `document.revised`。CLI 會印 `added … at v1` 或
`revised … to vN`，`clawdline item show` 也會印出每份文件的 `vN`。內容一模一樣再送一次不會改任何東西，
直接回答現有那份，所以可以放心重試。舊內文不會保留；兩版都要留，就換一個 title。

- `plan`、`plan_review` 和 review boundary 不會原地改版：每寫一次就新增一份，因為 planning gate
  依順序讀它們，審查紀錄也指向它讀過的那一版 plan。
- 一個項目最多 32 份文件，`completion_report` 不算在內：就算項目滿了也一定寫得進去。每個項目只有一份
  `completion_report`；再寫一份（不論 title）就是改版那一份，title 也換成新的。
- 第 33 份文件會被拒絕（`documents_full`），什麼都不會寫入；訊息會附上一條改版現有文件的
  `clawdline item doc` 指令。
- `clawdline item doc-delete <item id> <doc id>` 會刪掉項目不再需要的文件，空出位置
  （`POST /v1/work/v2/agent/items/<id>/documents/<doc id>/delete`，body 是
  `{"expected_version", "session_id"}`，事件是 `document.deleted`）。任何 Session 都能刪，
  只要項目還沒結束。`completion_report`、每一份 `plan_review`、每一份 review boundary 和最新的
  `plan` 會保留（`document_kept`），因為 planning gate 會讀它們；被新計畫取代的舊 plan 可以刪。
  `clawdline item show` 會列出每份文件的 id。

- `plan` 和 `plan_review` 只用在 Epic 或 Feature（其他種類回 `document_role_not_applicable`）。
- `plan_review` 的 `reference` 是審查這份計畫的 Clawdline child 的 task id。daemon 只在這些條件都成立
  時接受：task 存在（`plan_review_task_unknown`）、是項目的 owner Session 派的
  （`plan_review_task_not_owned`）、有綁 line 的話就是這個項目（`plan_review_task_other_item`）、kind 是
  `plan_review`（`plan_review_task_wrong_kind`）、以 `success` 結束（`plan_review_task_unfinished`）、
  派出時間不早於最新的 plan（`plan_review_task_stale`）。還沒有 plan 就送審查，會被
  `epic_plan_required` 拒絕。審查 child 自動記錄的文件也要通過同樣的檢查；同一個 task 重複寫入
  不會產生第二份。
- 本輪規劃 gate 開啟的 Epic 缺少已審查計畫時不能進入實作（`epic_plan_required` 或
  `epic_plan_review_required`）；使用者勾了「需要獨立審查」的 Feature 也一樣
  （`feature_plan_required` 或 `feature_plan_review_required`），沒勾的只需要驗收條件。有勾的 Feature
  修訂計畫後，還需要未跨新邊界的紀錄或一次新審查。規劃關閉的 Epic 可直接進入實作。
- gate 從最新一份 `plan_review` 引用的審查 task 讀它的收據。每條 finding 都有 `severity`，值是
  `blocking` 或 `non_blocking`（舊範本的 `important` 與 `minor` 視為 non-blocking）。verdict 在沒有
  finding 時是 `safe_to_land`，全部 finding 都是 `non_blocking` 時是 `proceed_with_findings`，有任何
  `blocking` 時是 `changes_required`。最新一份審查含 blocking finding 時，`item phase implementing`
  會被拒絕，仍在 assigned 的項目上帶 `--work-id` 的 dispatch 除了 `--kind plan_review` 也會被拒絕
  （`epic_plan_review_blocking` 或 `feature_plan_review_blocking`）；拒絕訊息列出 blocking finding
  與下一步指令：修訂計畫，再派一次新審查。只有 non-blocking finding，或 finding 沒有 severity 的舊收據，
  都可以繼續。Epic 最多審查兩輪：第二輪仍有 blocking 時，修訂計畫回應那些 finding，修訂後的計畫
  不必再審，就能進 implementing；不要派第三次審查。

**把 Epic 拆成子項目，再指派出去。** 這是「session 只在使用者訊息要求時才建立看板項目」和「只有使用者
能指派項目」的唯一例外：使用者把 Epic 指派給你，這就是拆分它的授權。等審查過的計畫讓 Epic 進入
`implementing` 之後，如果其中某些部分交給其他 Session 做比較好，就在它底下建立 Feature 或 Issue 項目並指派：

```
clawdline item child <epic id> --kind feature|issue --title "…" [--step "…"]… \
  [--description-file f | description on stdin] [--deploy policy] \
  [--assign-terminal <terminal id> | --assign-new [--assistant claude|codex] [--model m] [--persona <id>]]
clawdline item assign <child id> (--terminal <terminal id> | --new [--assistant a] [--model m] [--persona <id>])
```

- terminal id 在 session 通訊錄 `GET /v1/orchestrator/sessions` 裡（`clawdline guide send`）；那個
  Session 必須在 Epic 的 Project 裡工作。也可以把子項目指派給自己；`--assign-new` 會開一個新 Session，
  它的 Root 指派會寫明所屬的 Epic。沒給 `--assign` 旗標，子項目就留在未指派，等使用者指派。
- `item child` 會先讀 Epic 的版本，送出前印出 Idempotency-Key（`--key` 重試同一筆寫入），做完印出子項目。
  它就是 `POST /v1/work/v2/agent/items/<epic id>/children`，body 是 `{"expected_version", "session_id",
  "kind", "title", "description", "steps"?, "deployment_policy"?, "assign"?: {"mode": "existing_session",
  "terminal_id"} | {"mode": "new_session", "assistant"?, "model"?, "persona"?}}`，回 `201` 與
  `{"item", "assigned", "assignment_error"?: {"code", "message"}}`。子項目在 Epic 的 Project 裡，帶著
  `parent_id`（那個 Epic），卡片上會寫明是 Epic 的負責 Session 建立的。steps 是你給的 `--step`；沒給的話，
  指派時從描述的清單產生。
- 子項目先建立、再指派。指派失敗時子項目**會留下來、維持未指派**，回應裡的 `assignment_error` 帶著指派的
  錯誤碼（`session_unavailable`、`project_mismatch`、`assignment_failed`……），指令以 1 結束：用
  `item assign` 再指派一次，或留給使用者。
- `item assign` 就是 `POST /v1/work/v2/agent/items/<child id>/assign`，body 是 `{"expected_version",
  "session_id", "mode", "terminal_id"? | "assistant"?, "model"?, "persona"?}`；它把你 Epic 底下一個未結束的子項目
  移給另一個 Session，跟使用者自己選的指派是同一種。
- 拒絕，都不會寫入任何東西：`not_epic_owner`（你不是這個 Epic 的負責 Session）、`parent_not_epic`
  （上層不是 Epic）、`epic_not_planned`（Epic 還沒進 `implementing`：子項目要出自審查過的計畫）、
  `item_terminal`（Epic 已結束）、`child_kind_not_allowed`（只能是 `feature` 或 `issue`）、
  `epic_children_full`（一個 Epic 最多 32 個子項目，含已結束的）、`not_epic_child`（`item assign`
  的對象不是任何 Epic 的子項目——那要由使用者指派，除非他的訊息要你指派：`clawdline guide board`）、`invalid_assignment`、`version_conflict`、
  `persona_not_applicable`（422：既有 Session 帶了角色）、`unknown_persona`（400：清單裡沒有這個 id）。
- **角色（persona）**是新 Session 開啟時帶著的一個角色：加進它 system prompt 的一段文字，讓它整段對話都照
  那個角色的方式做事。只用在新 Session（`--assign-new`、`--new`、`dispatch`）；既有 Session 維持開啟時的
  角色。預設沒有。角色絕不凌駕 `CLAUDE.md`／`AGENTS.md`、brief、`CHILD.md` 或這份協定。
  `GET /v1/personas` 列出全部；這些 id（每筆的 `teams` 列出它所屬的每個團隊，同一個角色可以在好幾個團隊）：
  - `architect`——規劃 Epic；
  - `backend`——daemon、API 或 store 的 Feature；
  - `frontend`——console 或手機版面的 Feature；
  - `minimal-change`——Issue：站得住的最小修正；
  - `code-reviewer`——審查與 `plan_review` 類的 child；
  - `refactor-engineer` — 重構程式碼並縮小依賴範圍，維持既有行為.
  - `architecture-auditor` — 審查架構及依賴邊界.
  - `reality-checker`——驗證：先有證據才說「會動」；
  - `security`——動到權限、配對或 Cloud 的工作；
  - `technical-writer`——文件與 guide；
  - 行銷團隊，用在部落格、網站或文件 repository：`seo`（頁面與 metadata）、`content-writer`（在檔案裡寫文章）、
    `ai-search`（讓 AI 搜尋引用的頁面）、`social-media`、`instagram`、`email`（電子報）、`growth`（可量測的
    實驗）、`pr`（對外公告）與 `zh-editor`（從讀者、主旨、小標架構撰寫或重寫整篇中文文章）。
  - 產品、品質與維運團隊：`product-manager`、`sprint-prioritizer`、`feedback-synthesizer`、`trend-researcher`、
    `ux-researcher`；`test-automation`、`accessibility`、`performance`、`api-tester`、`evidence-collector`
    （依證據逐項判 PASS／FAIL）；`sre`、`devops`、`incident-commander`、`finops` 與 `secrets`。
  - 設計與商業營運團隊：`ui-designer`（照專案設計系統做畫面）、`ux-architect`（流程與版面結構）、
    `brand-guardian`（品牌一致性）、`ui-finish-gate`（上線前的畫面把關）、`image-prompt`（生圖提示詞）、
    `pricing`、`customer-success`、`support`（回覆草稿）、`analytics`（用真實資料回答）、`devrel`（跑得起來的
    範例）與 `privacy`（個資檢查；不是法律意見）。
  - `zero-review-lead`——負責從零重新檢驗既有功能或流程的審查 Epic：規劃各角色審查面向，以同一份事實包派唯讀
    審查 child，再把證據整理成目標設計；附帶的 skill 是 `zero-based-review`。
- **Epic 會改變人看得到的體驗時，必須增加獨立 UX／產品審查。** 計畫要先判斷是否改到人看得到的介面、
  使用者旅程或產品政策。若有，進到 `merging` 前至少派一個唯讀專家 child；版面、互動與端到端產品流程預設用
  `ux-architect`：

  ```
  clawdline dispatch --kind review --work-id <epic id> --claims "" --persona ux-architect --permission-mode ask …
  ```

  brief 要指名整合後的 candidate，要求桌面與最小支援手機寬度、鍵盤與螢幕閱讀器、流程死路、產品合理性、
  嚴重度及具體修正建議的證據；無法取得證據時必須 **mark unverified and say why**。主要風險是政策與範圍而非
  版面時可改派 `product-manager`；另外需要獨立上線前視覺把關時再加 `ui-finish-gate`。所有阻擋 finding 都要
  處理，並把 task id、verdict 與處置寫進 Epic 的驗證證據或結案報告。若完全沒有面向人的影響，就在計畫寫明
  原因，不要增加審查儀式。記下這次審查涵蓋的範圍；整合後的 Epic 通常只對真正相關的專家各派一次，
  不要把 UX、品牌、安全等角色當成固定清單反覆派工。文案、間距、測試或已審範圍內 finding 的小修正，
  由主理人做針對性檢查並自行收尾。只有後續變更明顯改動使用者旅程、產品政策、品牌方向、安全邊界，
  或產生先前審查未涵蓋的重大風險，才說明新增的邊界並只重派對應專家。這份專家審查不能取代本輪
  planning gate 或 verification gate 對確切 candidate 的 checker PASS。
- **每個子項目合併後，Epic 仍由你負責追到結案。** 立即重讀該子項目與 `clawdline item steps <child id>`，
  確認所有步驟已完成；不能停在 `merging`。由子項目的負責 Session 以已同時在本機目標分支與
  `origin/main` 的確切 commit 附上 landing receipt，再依 deployment policy 附部署證據或不需部署理由，
  依序推進 `deploying` → `done`。不論子項目是否由你持有，你都可以自己完成：
  關卡相同、負責人不變，子項目的歷史會記下是你。有 broker completion 通知時接著 ACK，分類 worktree
  殘留，只清除已證明與 landing 相同（landed-identical）或屬於本任務的暫存內容；未 landing、混合或未知的內容保留並指明
  下一位負責者。所有子項目都 `done` 或 `cancelled` 後才可宣告上層 Epic 完成；否則
  `epic_children_open` 會寫明還有幾個未結束。除了 Epic 的子項目，不要建立其他看板項目。
- **子項目完成不等於獨立 Feature Root 的 Session 已關閉。** 對每個由 Epic `--assign-new` 開出的
  Root，用 `clawdline session close --dry-run --terminal <id>` 讀它的 `closeability`；不要只靠標題或終端機排列猜測，也不要把 `clawdline session report` 當成關閉。
  子項目 `done` 後立即請該 Root 負責人清點自己的未完成 task、landing、通知、待辦和工作樹，依
  `clawdline` 關閉流程完成報告。只有目前的 daemon 提供正式入口時才能建立關閉證明；已退役 Swift
  的路由不算可用入口。若證明或受保護的關閉操作尚未實作，記錄產品阻礙與下一位負責者，並保留
  Session。只有 `closeability.state=safe`、身分與
  工作均可核對時，才用 `clawdline session close --terminal <id>` 結束它；它會先重讀清單，關掉之後再跑一次會回
  `session_not_found`；不要用
  `clawdline close <terminal id>` 繞過判定。`blocked` 就追具名責任人完成義務，`unknown`
  （例如 `terminal_unreadable`）就保留 Session、記錄缺少的證據與下一位處理者；不可強制關閉、
  封存或宣稱清完。宣告 Epic 收尾前，逐一列出這些 Session 的關閉結果或具名阻礙；
  Board 的 `done` 不會代替這項清點。

## 11. 協調

**整台機器的 coordinator（"Clawdfather"）。** 它在 daemon 管理的獨立機器工作區處理 Session 報告與受控機器作業，絕不修改任何 Project 的程式碼，包含 Clawdline。使用者明確要求工程工作時，先用 `clawdline item add --project … --assign-new` 建立目標 Project 的看板項目，再交給該 Project 的 Session；沒有建立項目的明確要求時，先送提案給使用者決定。接手的看板負責人負責拆解、派工、驗證與落地。工作區是工作流程邊界，不是檔案系統沙盒。新綁定必須來自該工作區，既有綁定仍可讀取。請從控制台的 Clawdfather 入口開啟 Session，再以對話 ID 登記角色。產品邊界見 `docs/clawdfather-role.md`。
在新 Session 裡執行 `clawdline coordinator bind`，用自己的對話 ID 登記；只有舊綁定已被證實離線時才會換綁，在線或讀不到狀態都會拒絕。綁定來源的完整讀取證實 Session 離線時，會自動解除有效登記；身分帳本仍保留供待送通知的別名使用，後續登記以世代比對重新綁定。
`GET /v1/orchestrator/coordinator` 查看這個角色；
`/coordinator/bearings` 是整台機器的概況（進行中的 task、pending 的 landing、還開著的 wait、dead letter、
被持有的 lease，以及哪些是 `unknown`）。帶 `{"session_id": "<conversation id>"}` 呼叫
`POST …/coordinator/register` 就取得這個角色；綁定的 session 離線之後，`POST …/coordinator/rebind` 會把
角色移走（`expected_coordinator_id`、`expected_generation`）。Succession 回
`501 succession_unavailable`。

**檔案 wait。** wait 的意思是「owner 處理完這些路徑時告訴我」。它是一筆紀錄加一則訊息，不是鎖，也不是
檔案監看。

- `POST /v1/orchestrator/waits`——
  `{"repository", "paths", "owner_session_id", "waiter_session_id", "reason", "release_condition"}`
  （session id 都是 conversation id）。owner 會在自己的輸入框被告知一次。
- 由 owner 結束它：`POST /v1/orchestrator/waits/<id>/release`，帶
  `{"owner_session_id", "commit"?, "note"?}`；每個 waiter 都會被告知。沒有任何計時器會自動 release
  wait。
- waiter 自己退出：`POST …/waits/<id>/cancel`，帶 `{"waiter_session_id"}`。
- `409 owner_busy` 和 `502 request_delivery_failed` 表示 **wait 已經記下來了**，只是還沒通知到 owner。
  `502 release_incomplete` 會列出還有誰沒通知到：再送一次 release。

**Lease。** 三種資源：`heavy_compile`（整台機器唯一的重度編譯名額）、`landing`（每份 checkout 一個）與 `daemon_restart`（整台機器唯一的重新啟動時段）。

取得 `daemon_restart` 前先完成建置。不要把 `clawdline dev install` 或其他會要求 `heavy_compile` 的指令包進此 wrapper：重新啟動租約會擋住編譯名額。安排好維護時段後直接執行 `clawdline dev install`；它會先建置再切換。`clawdline update --apply` 也直接執行，由更新程序自行下載、切換、檢查與回復。此 wrapper 只用於不會建置的獨立重新啟動指令。

**只有應用程式建置與原生編譯才使用 `clawdline heavy -- <指令>`。** Go build/install、Swift build、Objective-C／C 編譯及 Xcode 建置會排隊。Python、一般測試（含 Go／Swift test）、前端建置與型別檢查直接執行，不依 CPU 用量判斷。無法辨識的指令也直接執行，不等待記憶體或建立 callback。只有包含應用程式／原生編譯的腳本才用 `--compile`（或 `tools/heavy.sh --compile`）明確標記，不可把整套檢查或測試標記為編譯。`--no-slot` 仍可明確要求只等待記憶體。原生編譯會先排 `heavy_compile`，等機器有足夠的可用記憶體（機器的四分之一，最多 1 GB，且記憶體等待不超過 10%），再以較低優先權執行；在 Linux 上，記憶體真的不夠時，核心會先砍它而不是互動中的 session。執行期間續租，結束後釋放，並保留指令本身的 exit code。選定 broker 後，明確拒絕或回應不確定時都不執行指令；保留請求身分並核對收據，連線失敗不代表獲准編譯。未選定 broker 的獨立使用方式仍保留。等超過 `--max-wait`（預設 30 分鐘）還沒拿到編譯位置和記憶體時，它會放棄排隊、不執行指令，以 **75** 結束——這個代碼不會跟指令本身的失敗混在一起；晚點再跑一次。等待期間只在開始等時印一行、等完時印一行，中間什麼都不印：等它就一次等久一點（§2「等一個跑很久的指令」）。`heavy` 裡面再呼叫 `heavy` 會直接執行。`--min-available 1500M` 可要求更多記憶體，`--no-slot` 只檢查記憶體。repository 裡有 `tools/heavy.sh` 的話，用 `tools/heavy.sh <指令>` 就會自動找到執行檔。

Root 的 `heavy` 預設在需要等待時啟動 callback，並以 **76** 結束，印出 callback ID 與已知的排隊位置。這時結束這個 turn，等待通知。一般 `tools/check.sh` 不排隊；child、缺少 conversation ID、callback 被拒絕或 daemon 無法連線時，仍在原處等待。

**Session 暫停與喚醒。** 任何存活的 Root Session 都能直接提出暫停請求，不必登記為 Clawdfather 或先與它聯絡。喚醒與重試限原本仍存活的請求者，或目前在線的 Clawdfather。排列衝突工作前，先讀 `docs/session-resource-coordination.md`。`clawdline coordination status` 顯示持久化的暫停回執。`clawdline coordination pause --reason "…" --wake "lease:heavy_compile" <目標對話 ID>…` 接受指令並嘗試送達。收件 Session 完成重要命令後執行 `clawdline coordination observed <指令 ID>`，到安全停點再執行 `clawdline coordination safe <指令 ID>`，然後結束模型回合。只有最後一筆收件者回執代表已暫停。條件成立後執行 `wake <指令 ID>`；收件者執行 `resumed <指令 ID>`，且仍須先取得租約或確認等待已釋放，才能工作。`retry <指令 ID>` 可重試失敗或結果不明的送達。新的已註冊 Clawdfather 可以喚醒離線前任留下的 Session。候位期間不要讓模型回合定期輪詢。

主線落地或 daemon 重新啟動須使用 `clawdline coordination run --resource landing --checkout /絕對路徑 -- <指令>` 或 `--resource daemon_restart -- <指令>`。沒有授予租約時不會執行，執行期間續租，結束後釋放。Root 候位操作預設交給 callback，以 **76** 結束，完成後通知 Session。callback 可維持候位，模型回合不必留著。編譯用 `heavy`。重新啟動仍須遵守既有 maintenance 流程，並在之後確認 `GET /`。

- `POST /v1/orchestrator/leases`——
  `{"request_id": "<uuid>", "resource", "checkout" (landing only), "holder", "reason", "session_id", "pid"}`。
  回 `granted`，或回 `queued` 並附上 `position` 和 `retry_after_seconds`。排隊中的請求用同一個
  `request_id` 再問一次。
- `POST …/leases/renew | release | cancel`，帶 `{"request_id", "resource", "checkout"}`。持有者用
  `/renew` 續約（用自己的 `request_id` 再打一次 `POST /v1/orchestrator/leases` 也算續約）。
- 60 秒內要續約，否則 lease 會被視為已經不在了。`409 lease_lost` 就表示它真的不在了。排隊的 waiter 到
  32 個時回 `429 queue_full`。

**Graph**（`GET /v1/orchestrator/graphs`）是從已派出 task 的 `graph` 欄位算出來的唯讀檢視。
**Reclaim**（`/v1/orchestrator/reclaim`）會清掉已經結束的 checkout；POST 預設只是 dry run，除非 body 寫明
`{"dry_run": false}`。

## 12. 被拒絕時怎麼辦

- 看 `error.code`（扁平形狀則是 `error`）決定怎麼處理。message 是寫給人看的。
- 有 `retry_after` 就是容量方面的回答：等那麼久，再送同一個 request。
- `409 stale_write`、`503 orchestrator_store_busy`：store 當下在忙；原封不動再送一次是安全的。
- 任何地方出現 `unknown`——ownership、存活狀態、來源——都表示 daemon 讀不到。它不等於「不存在」，也不能
  據此刪掉任何東西，或宣告任何東西已經死了。
- 你預期存在的路由如果回 `404 not_found` 或 `501`，就是這個 daemon 沒有它。直接講明；不要退回去用
  Swift app 的路由，也不要改用 provider 原生的 subagent 代替。
