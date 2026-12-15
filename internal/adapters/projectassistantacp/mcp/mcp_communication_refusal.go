package mcp

import pa "github.com/sainteye/clawdline/internal/domain/projectassistant"

func communicationRefusal(code, field string) (reason, next string) {
	switch field {
	case "work_checkout_dirty":
		return "The Project checkout has uncommitted changes or an unfinished Git operation. / 專案工作目錄有未提交的變更，或有尚未完成的 Git 操作。", "Ask the worker to preserve the changes and finish any Git operation so the Project checkout is clean, then retry close. / 請工作階段保留變更並完成進行中的 Git 操作，確認專案工作目錄乾淨後再重試關閉。"
	case "work_commit_not_on_target":
		return "The Project's integration branch is missing a commit from this work. / 專案的整合分支缺少這次工作的提交。", "Check commits and landing in work_status. Merge and land the commits onto the integration branch; for a failed child task whose landing is still pending, you may instead record abandoned with clawdline task land <task_id> abandoned (the branch stays preserved), then retry close. For a Root Session, integrate or clean up its checkout before retrying close. / 請用 work_status 核對提交與落地狀態：將提交合併到目標分支並記錄落地；若為落地尚待處理的失敗子任務且確定不保留這些提交，也可執行 clawdline task land <task_id> abandoned 記錄放棄（分支仍會保留），完成後再重試關閉。若為 Root Session，請先完成整合或清理其工作目錄再重試關閉。"
	case "work_landing_pending", "worktree_unlanded":
		return "The current work has not been proved on the integration branch. / 尚未證明目前的成果已合併到目標分支。", "Check commits and landing in work_status. Merge and land the commits onto the integration branch, or for a failed child task whose landing is still pending, record abandoned with clawdline task land <task_id> abandoned (the branch stays preserved), then retry close. / 請用 work_status 核對提交與落地狀態：將提交合併到目標分支並記錄落地；若為落地尚待處理的失敗子任務且確定不保留未落地成果，請執行 clawdline task land <task_id> abandoned 記錄放棄（分支仍會保留），完成後再重試關閉。"
	case "work_branch_moved", "work_checkout_head_changed":
		return "The branch or checkout HEAD changed after the recorded report or landing. / 分支或工作目錄的 HEAD 在先前紀錄的回報或落地之後又發生變動。", "Check the new commits in work_status. Integrate them onto the target branch, or if this failed child task is already recorded as abandoned and you intend to record abandoned for the new HEAD too, re-run clawdline task land <task_id> abandoned (the branch stays preserved) before retrying close. A task already marked nothing_to_land cannot switch to abandoned. / 請先用 work_status 核對新增的提交並整合到目標分支；若此失敗子任務已記錄為 abandoned 且確認連同新 HEAD 一起記錄放棄，可重新執行 clawdline task land <task_id> abandoned（分支仍會保留）後再重試關閉。已標記 nothing_to_land 的任務無法改記為 abandoned。"
	case "work_report_keep":
		return "The current report does not mark the Session ready to close. / 目前回報未標記為可關閉。", "If it can close, ask the worker to update its report with clawdline session report --summary \"Ready to close.\" --close ready. A Bot child also needs its --task-dir and --close-revision from message_work. / 若已可關閉，請用上述指令更新回報。Bot 子任務另需附上 message_work 指示的 --task-dir 和 --close-revision。"
	case "work_report_missing_or_superseded", "work_report_superseded":
		return "The current run has no delivery report. / 目前執行的這一輪尚未回報交付。", "Wait for the worker to finish and report this turn, then use close: true. / 等這一輪完成並回報後，再用 close: true。"
	case "terminal_working", "child_task_running", "work_still_executing", "root_close_blocked":
		return "There is unfinished work or an active command. / 仍有未完成的工作或執行中的指令。", "Use work_status to check the work and wait for it to finish before closing. / 用 work_status 查看狀態，等工作結束後再關閉。"
	case "work_acceptance_pending_or_unknown", "completion_unacknowledged":
		return "Acceptance or an acknowledgement is still pending. / 仍有待驗收或待簽收事項。", "Complete the outstanding acceptance or ask the Session to acknowledge its child result before closing. / 請先完成驗收，或請工作階段簽收子任務成果再關閉。"
	case "cloud_viewer_present", "terminal_viewer_present", "console_viewer_present", "cloud_viewer_unknown", "terminal_viewer_unknown", "console_viewer_unknown":
		return "A person may be viewing this Session. / 可能有人正在查看工作階段。", "Wait until viewing ends and close again. / 等對方看完後再關閉。"
	case "work_report_dispatcher_pending", "work_review_pending":
		return "The dispatcher has not received or reviewed the current delivery. / 派工者尚未收到或覆核這一份交付。", "Check work_status after the report reaches the dispatcher. / 等派工者收到回報後，再查看 work_status。"
	case "work_checkout_unknown":
		return "The close audit could not verify which repository owns a checkout or whether the Project checkout is clean. / 關閉稽核無法確認工作目錄屬於哪個儲存庫，或無法確認專案工作目錄是否乾淨。", "Ask the worker to check the assigned Project checkout and any checkout named in the report. If a reported checkout was removed, ask the worker to verify the delivery and report again from the Project checkout before retrying close. / 請工作階段檢查指派的專案工作目錄與回報列出的工作目錄。若回報列出的工作目錄已移除，請工作階段驗證交付並從專案工作目錄重新回報，再重試關閉。"
	case "work_landing_unreadable":
		return "The close audit could not verify the Project's landing records or integration branch history. / 關閉稽核無法核對專案的落地紀錄或整合分支的提交歷史。", "Check the landing in work_status and ask the worker to verify that the Project's primary branch is readable and contains its delivery commits, then retry close. / 請用 work_status 查看落地狀態，請工作階段確認專案的主要分支可讀，且包含這次交付的提交，再重試關閉。"
	case "work_landing_unknown":
		return "The task's landing record is missing the Git evidence required for safe close. / 任務的落地紀錄缺少安全關閉所需的 Git 證據。", "Check work_status and verify the branch and landing record. For a failed child task with an older abandoned record missing its commit SHA, re-run clawdline task land <task_id> abandoned (the branch stays preserved) before retrying close. / 請查看 work_status 核對分支與落地紀錄；若為舊版 abandoned 紀錄缺少提交 SHA 的失敗子任務，請重新執行 clawdline task land <task_id> abandoned 記錄放棄（分支仍會保留）後再重試關閉。"
	case "root_closeability", "work_task_changed", "work_report_changed_or_in_grace", "close_not_proven", "work_report_execution_unknown", "work_branch_unreadable":
		return "Current Session or Git evidence could not be verified. / 無法核對目前的工作階段或 Git 紀錄。", "Read work_status and verify the current report and checkout before retrying. / 請查看 work_status，核對回報與工作目錄後再重試。"
	case "work_owner", "work_snapshot", "work_projection", "work_bot":
		return "This Bot cannot access that work from its current conversation or Project. / 這個 Bot 無法從目前對話或專案存取該工作。", "Use the task ID in its dispatching Bot's chat. / 請在派工 Bot 的對話中使用這個任務 ID。"
	case "report_file", "work_report_files":
		return "Only text files attached to the work report can be read. / 只能讀取工作回報隨附的文字檔。", "Use an exact filename from work_status's report_files list. / 使用 work_status 的 report_files 所列的完整檔名。"
	case "mcp_work":
		return "Work status needs exactly one task ID or dispatch receipt key. / 查詢工作狀態時，請擇一提供任務 ID 或派工收據鍵。", "Use task_id with optional report_file, or use the original dispatch idempotency_key alone. / 提供 task_id，可另指定 report_file。查派工收據時，只提供原本的 idempotency_key。"
	case "bot_request_tools":
		return "This tool is unavailable in the current Bot request turn. / 目前的 Bot 請求回合無法使用這個工具。", "Use the tools available in this turn or return your result to the requester. / 請使用本回合提供的工具，或直接回覆原請求方。"
	}
	switch pa.ErrorCode(code) {
	case pa.Declined:
		return "The person declined this request. / 使用者已拒絕這項請求。", "Continue within the approved scope. / 請在已核准的範圍內繼續。"
	case pa.ScopeDenied, pa.ReadOnly, pa.Revoked:
		return "The current turn has insufficient access for this operation. / 目前回合的權限不足以執行這個操作。", "Check the named scope or permission, or ask the person to start an authorized turn. / 請檢查指定的範圍或權限，必要時請使用者開啟具權限的回合。"
	case pa.Invalid:
		return "The named argument is missing or invalid. / 指定參數缺漏或格式無效。", "Check that field against the tool schema and correct it. / 請依工具的參數規格修正這個欄位。"
	case pa.NotFound, pa.Expired:
		return "The referenced record is missing or no longer active. / 找不到指定的紀錄，或紀錄已結束。", "Verify the original ID and check the current state before trying again. / 重試前請核對原始 ID 並查詢目前狀態。"
	case pa.CapacityFull:
		return "The operation reached its input or concurrency limit. / 操作已達輸入或同時執行的上限。", "Check the named limit. Shorten the input or wait for work already in flight to end. / 請檢查指定的上限，縮短輸入或等目前工作完成。"
	case pa.IdempotencyConflict:
		return "The key already belongs to a different request. / 這個鍵已用於另一項請求。", "Use the original arguments with that key to recover its receipt. Use a new key only for a different request. / 用原參數和原鍵查收據，只有不同請求才用新鍵。"
	case pa.StaleVersion, pa.StaleGeneration, pa.ContextStale:
		return "The observed turn or record has changed. / 回合或紀錄在讀取後已變更。", "Read the current state from the owning conversation before retrying. / 重試前請回到所屬對話讀取目前狀態。"
	case pa.Disabled, pa.Unsupported, pa.Offline:
		return "The required capability is unavailable in this turn or on this machine. / 目前回合或這台機器無法使用所需功能。", "Verify the capability and machine status before retrying. / 重試前請確認功能設定及機器狀態。"
	default:
		return "The operation did not return a confirmed result. / 系統沒有回傳已確認的結果。", "Check the original receipt or current state before submitting again. / 再次送出前，先查原收據或目前狀態。"
	}
}
