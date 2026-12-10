package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var staticRefusalCode = regexp.MustCompile(`^[a-z][a-z0-9_]+$`)

// refusalReference reads literal typed refusal codes, not error prose. Domain
// constructors and transport writers carry the most consequential wire codes;
// a computed code is intentionally not guessed and must be handled as unknown.
func refusalReference(root string) (map[string][]string, error) {
	result := map[string]map[string]bool{}
	fset := token.NewFileSet()
	dirs := []string{
		filepath.Join(root, "internal", "transport", "http"),
		filepath.Join(root, "internal", "daemon"),
		filepath.Join(root, "internal", "domain", "work"),
		filepath.Join(root, "internal", "app", "orchestrator"),
	}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				if os.IsNotExist(walkErr) && path == dir {
					return nil
				}
				return walkErr
			}
			if entry.IsDir() {
				if entry.Name() == "testdata" || strings.HasPrefix(entry.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				name := ""
				switch fun := call.Fun.(type) {
				case *ast.Ident:
					name = fun.Name
				case *ast.SelectorExpr:
					name = fun.Sel.Name
				}
				arg := -1
				switch name {
				case "writeRefusal", "writeRawRefusal", "writeAuthRefusal", "writeRawAuthRefusal", "writeRefusalAbout", "refusalStatsRefusal",
					"WriteRefusal", "WriteRawRefusal", "WriteAuthRefusal", "WriteRawAuthRefusal", "WriteRefusalAbout":
					arg = 2
				case "refuseGate":
					arg = 4
				case "RefuseV2", "RefuseV2Raw":
					arg = 0
				}
				if arg >= 0 && len(call.Args) > arg {
					if lit, ok := call.Args[arg].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						code, err := strconv.Unquote(lit.Value)
						if err == nil && staticRefusalCode.MatchString(code) {
							if result[code] == nil {
								result[code] = map[string]bool{}
							}
							result[code][filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))] = true
						}
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	out := map[string][]string{}
	for code, sources := range result {
		for source := range sources {
			out[code] = append(out[code], source)
		}
		sort.Strings(out[code])
	}
	return out, nil
}

func renderRefusalReference(codes map[string][]string, traditionalChinese bool) []byte {
	var b bytes.Buffer
	if traditionalChinese {
		b.WriteString("# 此 build 的靜態拒絕碼\n\n此表由目前 Go 原始碼中的具型別拒絕呼叫產生，列出直接寫明的代碼及宣告處。動態產生的代碼不在此表，不能以此推斷不存在。收到拒絕時，以 `error` 欄位分支，不解析說明文字；執行 `clawdline guide refused <code>` 找處置規則。若目前指南沒有該代碼、狀態未知或收據不足，就停止相關寫入並回報，不自行重試。\n\n| 代碼 | 宣告處 |\n| --- | --- |\n")
	} else {
		b.WriteString("# Statically declared refusal codes in this build\n\nGenerated from typed refusal calls in the current Go source. It lists directly declared codes and their source files; dynamically computed codes are not included, so absence is not proof that a code cannot occur. Branch on the `error` field, never on prose. Run `clawdline guide refused <code>` for handling. If this build's guide has no rule for a code, or state or receipt evidence is unknown, stop the dependent write and report it; do not retry by guesswork.\n\n| Code | Declared in |\n| --- | --- |\n")
	}
	keys := make([]string, 0, len(codes))
	for code := range codes {
		keys = append(keys, code)
	}
	sort.Strings(keys)
	for _, code := range keys {
		fmt.Fprintf(&b, "| `%s` | `%s` |\n", code, strings.Join(codes[code], "`, `"))
	}
	if traditionalChinese {
		b.WriteString(`
## Bot 背景指令（callback）

Bot 在任何進行中的回合，都可以在本機任何已存在的資料夾啟動 callback。

| 代碼 | 處置 |
| --- | --- |
| bot_turn_ended | 該回合的身分已失效。請從 Bot 目前進行中的回合啟動。 |
| bad_task | 核對指令參數，並確認工作目錄為本機已存在的資料夾。 |
| callback_conflict、intent_conflict、task_exists | 同一請求使用原 ID 和原參數。新指令使用新 ID。 |
| callback_capacity | 等目前的 callback 完成後再試。 |

## Bot 傳訊（message_bot）

同機器的 Bot 請求與對應回覆回合，都可以聯絡 list_bots 列出的對象。原有專案、機器、身分及交換配對規則繼續適用。依回傳的 code 與 field 處置。

| 代碼 | 欄位 | 處置 |
| --- | --- | --- |
| pa_scope_denied | bot_request_tools | 跨機器 Bot 請求回合無法啟動本機 Bot 交換。把結果寫進原請求的最終回覆。 |
| pa_scope_denied | routine_delegation_direct | 省略 create_routine 與 pause_routines，或等使用者在直接對話中明確指示。轉送的請求不帶使用者授權。 |
| pa_capacity_full | bot_hops | 轉送鏈已到上限。回覆目前的結果，或請使用者開啟新的直接回合。 |
| pa_capacity_full | bot_outstanding、bot_sender_outstanding | 等目前的交換完成後再送。 |
`)
	} else {
		b.WriteString(`
## Bot background commands (callback)

A Bot can start a callback on any active turn in any existing local directory.

| Code | What to do |
| --- | --- |
| bot_turn_ended | The turn's identity expired. Start the callback from the Bot's current turn. |
| bad_task | Check the command arguments and confirm the working directory exists on this machine. |
| callback_conflict, intent_conflict, task_exists | Replay the same request with its original ID and arguments. Use a new ID for a new command. |
| callback_capacity | Wait for an existing callback to finish before retrying. |

## Bot messaging (message_bot)

Same-machine Bot request and correlated reply turns can contact eligible Bots from list_bots. Existing Project, machine, identity and exchange pairing rules still apply. Use the tool result's code and field to choose what to do.

| Code | Field | What to do |
| --- | --- | --- |
| pa_scope_denied | bot_request_tools | A request from another machine cannot start a local Bot exchange. Put the result in the final reply to the original request. |
| pa_scope_denied | routine_delegation_direct | Omit create_routine and pause_routines, or wait for explicit instructions in a direct user turn. A forwarded request carries no user authorization. |
| pa_capacity_full | bot_hops | The chain reached its hop limit. Return the current result or ask the user to start a direct turn. |
| pa_capacity_full | bot_outstanding, bot_sender_outstanding | Wait for current exchanges to finish before sending again. |
`)
	}
	return b.Bytes()
}
