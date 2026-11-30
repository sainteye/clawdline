/** The voice copilot's tool definitions and how a managed call routes each one. */
import { GITHUB_CHANGES_TOOL } from './copilot-github-changes.ts'
import { SESSION_BOARD_TOOLS } from './copilot-session-boards.ts'

/** Maximum assistant replies in one explicit detailed read. */
export const RECENT_REPLIES = 5

export const COPILOT_TOOLS = [
  ...SESSION_BOARD_TOOLS,
  GITHUB_CHANGES_TOOL,
  {
    type: 'function',
    name: 'get_status_briefing',
    description:
      '取得機器上的助理依輕重緩急整理好的整體現況匯報：哪些事需要使用者處理、哪些在進行、最近完成了什麼。使用者說「匯報現在的狀況」「現在怎麼樣」「有什麼要我處理」時，如果指示裡還沒有【整理好的現況匯報】，就呼叫這個；它可能要等幾秒。',
    parameters: { type: 'object', properties: {} },
  },
  {
    type: 'function',
    name: 'list_sessions',
    description:
      '快速查詢所有 Sessions 的名稱、狀態及既有交付摘要；不讀逐字稿、不產生每個 Session 的摘要。要內容請用 get_session_summary 或 get_sessions_summary。當使用者詢問進度、有什麼任務在跑、或需要查看 session 時，必須優先主動呼叫此工具。',
    parameters: { type: 'object', properties: {} },
  },  {
    type: 'function',
    name: 'get_sessions_summary',
    description: '一群 Session 各自的摘要（目標、最近完成什麼、現在在做什麼、交付摘要），依最近活動排序、最近的在最前面。使用者要「工作中的都在做什麼」「最近完成／閒置的那些做了什麼」「全部的摘要」時呼叫。',
    parameters: {
      type: 'object',
      required: ['which'],
      properties: {
        which: { type: 'string', enum: ['working', 'idle', 'all'], description: 'working：工作中與等使用者回應的；idle：近期閒置；all：全部' },
        fresh:{type:'boolean',description:'只有使用者明確要「最新」「即時」「強制更新」的摘要時才設 true：5 分鐘內寫好的摘要照用，更舊的會當場重寫（每個要多等幾秒）。平常不填，用背景已寫好的摘要並說明是多久前寫的。'},
        continue_report:{type:'boolean',description:'通話中使用者要繼續剛才被打斷的 Session 介紹時設為 true，沿用已保存的批次，不重查清單或重排順序。這是介紹接續，不是自動工作額度的同意。'},
        next_report: { type: 'boolean', description: '使用者明確要聽下一項或其他 Session 時設為 true，跳過被打斷的當前項目。依語意判斷，不需固定說法。' },
        idle_scope:{type:'string',enum:['recent','all'],description:'idle 預設只查最近30分鐘，沒有才擴到1小時；只有使用者明確要全部閒置時才用all。逐一說明閒置約多久，最近閒置的先報。時間依最後確認活動估計，不能當作精確停止時間。'},
      },
    },
  },

  {
    type: 'function',
    name: 'get_session_recap',
    description:
      '讀取特定 Session 從開始到現在的完整經過。機器整理得出來時回傳 recap（讀完整紀錄與看板後寫好的口語匯報）與 progress（看板上現在的步驟數）；整理不出來時回傳使用者陸續交代的事（requests）、每次交付回報（deliveries，依時間排序、附當時時間）、最後一則回覆與 progress。使用者問「這個 Session 完成了什麼」「從頭到尾做了哪些事」「幫我總結這個 Session」「還剩幾項」時用這個，然後用一段自然的口語講給使用者聽。整理可能要十幾秒，呼叫前先說一聲請使用者稍等。',
    parameters: {
      type: 'object',
      properties: {
        said: { type: 'string', description: '使用者這句話裡稱呼這個 Session 的原話，照他說的填（例如他講的主題、或聽起來像的名字）；他只說「它」「這個」就填那個字' },
        session_id: {
          type: 'string',
          description: 'list_sessions 回傳的 id；也可以填 Session 名稱或助理種類（例如 codex），會自動對應。',
        },
      },
      required: ['session_id', 'said'],
    },
  },
  {
    type: 'function',
    name: 'get_session_summary',
    description:
      '讀取特定 Session 的摘要：它自己的 AI 讀完整段對話寫的白話摘要（recap）與詳細版（recap_detail：目標、到目前為止完成的事、正在做或卡住的地方、需要使用者決定的事與選項），它最後一次交付時自己寫的回報摘要（delivered_summary）、AI 最後一則回覆（last_reply）、目前狀態，在等使用者時附上它在問什麼。回答「它目前為止完成了哪些事、有哪些事要我決定」「報告這個 Session 的 summary」「它做完了什麼、結果如何、現在怎樣」時優先用這個，比讀完整工作紀錄快。結果沒有 recap_detail 而使用者要的是從頭到尾的經過時，再改用 get_session_recap。',
    parameters: {
      type: 'object',
      properties: {
        said: { type: 'string', description: '使用者這句話裡稱呼這個 Session 的原話，照他說的填（例如他講的主題、或聽起來像的名字）；他只說「它」「這個」就填那個字' },
        session_id: {
          type: 'string',
          description: 'list_sessions 回傳的 id；也可以填 Session 名稱或助理種類（例如 codex），會自動對應。',
        },
        fresh:{type:'boolean',description:'只有使用者明確要「最新」「即時」「強制更新」的摘要時才設 true：5 分鐘內寫好的摘要照用，更舊的會當場重寫（每個要多等幾秒）。平常不填，用背景已寫好的摘要並說明是多久前寫的。'},
      },
      required: ['session_id', 'said'],
    },
  },
  {
    type: 'function',
    name: 'get_session_activity',
    description:
      '讀取特定 Session 內部的近期工作紀錄：使用者的交代、AI 助理的說明與回報、最近執行的工具與指令。用來解釋這個 Session 在做什麼、進度與結果。',
    parameters: {
      type: 'object',
      properties: {
        said: { type: 'string', description: '使用者這句話裡稱呼這個 Session 的原話，照他說的填（例如他講的主題、或聽起來像的名字）；他只說「它」「這個」就填那個字' },
        session_id: {
          type: 'string',
          description: 'list_sessions 回傳的 id；也可以填 Session 名稱或助理種類（例如 codex），會自動對應。',
        },
      },
      required: ['session_id', 'said'],
    },
  },
  {
    type: 'function',
    name: 'explain_session_reply',
    description:
      '深入讀取特定 Session 最近一至五則助理回覆及相關提問，保留表格與段落。最後一則用 replies=1；最後幾則、洞見、比較或取捨預設 replies=3；明確最後五則用 replies=5。這是內容詳解，不是進度摘要，不必先讀 get_session_summary。依原文講清楚結論、原因、選項、影響及待決事項，說明未讀或截短範圍。',
    parameters: {
      type: 'object',
      properties: {
        question: { type: 'string', description: '使用者這次想了解的實際問題；讀完 replies 後針對此問題找答案、依據與未知，不要另做泛用摘要。' },
        replies: { type: 'integer', minimum: 1, maximum: RECENT_REPLIES, description: '要詳讀的助理回覆則數；未指定最後幾則時用 3，明確只問最後一則用 1。工具與系統紀錄不占則數。' },
        analyze: { type: 'boolean', description: '預設直接讀原文。需要綜合多則回覆、核對表格欄位和數字、或找審查者的原始回饋時才填 true。' },
        said: { type: 'string', description: '使用者這句話裡稱呼這個 Session 的原話，照他說的填（例如他講的主題、或聽起來像的名字）；他只說「它」「這個」就填那個字' },
        session_id: {
          type: 'string',
          description: 'list_sessions 回傳的 id；也可以填 Session 名稱或助理種類（例如 codex），會自動對應。',
        },
      },
      required: ['session_id', 'said'],
    },
  },
  {
    type: 'function',
    name: 'get_session_screen',
    description: '讀取特定 Session 當前的終端機螢幕文字輸出，以供摘要其執行進度、最新輸出與狀態。',
    parameters: {
      type: 'object',
      properties: {
        said: { type: 'string', description: '使用者這句話裡稱呼這個 Session 的原話，照他說的填（例如他講的主題、或聽起來像的名字）；他只說「它」「這個」就填那個字' },
        session_id: {
          type: 'string',
          description: 'list_sessions 回傳的 id；也可以填 Session 名稱或助理種類（例如 codex），會自動對應。',
        },
      },
      required: ['session_id', 'said'],
    },
  },
  {
    type: 'function',
    name: 'open_session',
    description: '在使用者正在通話的這個畫面上打開指定的 Session，讓他直接看到它的內容。使用者說「切到某某」「打開某某」「讓我看某某」時用這個。',
    parameters: {
      type: 'object',
      properties: {
        said: { type: 'string', description: '使用者這句話裡稱呼這個 Session 的原話，照他說的填（例如他講的主題、或聽起來像的名字）；他只說「它」「這個」就填那個字' },
        session_id: { type: 'string', description: '清單裡那個 Session 的完整名稱（label），一字不差照抄；或它的 id' },
      },
      required: ['session_id', 'said'],
    },
  },
  {
    type: 'function',
    name: 'answer_session_question',
    description: '替使用者回答某個 Session 正在等的問題（畫面上的選項選單）。只能在你已經唸出問題和選項、而且使用者明確說出要選哪一個之後呼叫。',
    parameters: {
      type: 'object',
      properties: {
        session_id: { type: 'string', description: '清單裡那個 Session 的完整名稱（label），一字不差照抄；或它的 id' },
        choice: { type: 'string', description: '使用者明確選擇的選項：編號或選項文字；也可將他明確的同意／拒絕意思對應到唯一同範圍的目前選項' },
        expected_question: { type: 'string', description: '剛剛讀到且使用者正在回答的題目指紋，從工具的 expected_question 原樣傳入；題目變更時禁止套用舊答案' },
        session_label: { type: 'string', description: '你跟使用者講的這個 Session 的名稱，必須就是這個 id 的 Session' },
        switch_confirmed: { type: 'boolean', description: '要動的不是目前正在討論的 Session，而使用者已明確確認要改到這個時才填 true' },
      },
      required: ['session_id', 'choice', 'session_label', 'expected_question'],
    },
  },
  {
    type: 'function',
    name: 'get_session_updates',
    description: '讀取某個 Session 從你上次跟使用者匯報它之後新增的紀錄（使用者的交代、它的回報與說明、做了哪些事、現在在等什麼），並記下這次匯報到哪裡。使用者問「後來呢」「有什麼新進展」「從上次之後怎樣」「有什麼我該知道的」時用這個。',
    parameters: {
      type: 'object',
      properties: {
        session_id: { type: 'string', description: 'Session 的完整名稱（label）或 id；省略就是正在討論的那個（使用者畫面上打開的 Session）' },
      },
    },
  },
  {
    type: 'function',
    name: 'get_session_notes',
    description: '讀取 Session 留給使用者、還沒處理的便條紙（標題、要使用者做什麼、原因、內容、建議回覆）。不填 session_id 就讀所有有便條的 Session。',
    parameters: {
      type: 'object',
      required: ['said'],
      properties: {
        said: { type: 'string', description: '使用者這句話裡稱呼這個 Session 的原話，照他說的填（例如他講的主題、或聽起來像的名字）；他只說「它」「這個」就填那個字' },
        session_id: { type: 'string', description: 'list_sessions 回傳的 id，或 Session 名稱；省略時讀全部' },
      },
    },
  },
  {
    type: 'function',
    name: 'list_snippets',
    description: '列出某個 Session 能用的 Snippet（存好的常用文字）與 Playbook（存好的工作流程），各附名稱與開頭一小段內容。使用者問有哪些 snippet／playbook、或要執行一個卻沒說完整名稱時先呼叫。',
    parameters: {
      type: 'object',
      properties: {
        said: { type: 'string', description: '使用者這句話裡稱呼這個 Session 的原話，照他說的填（例如他講的主題、或聽起來像的名字）；他只說「它」「這個」就填那個字' },
        session_id: { type: 'string', description: '清單裡那個 Session 的完整名稱（label），一字不差照抄；或它的 id' },
      },
      required: ['session_id', 'said'],
    },
  },
  {
    type: 'function',
    name: 'open_snippets',
    description: '在使用者通話的這個畫面上打開某個 Session，並打開它的 Snippet 或 Playbook 列表。使用者說「打開 snippet 列表」「讓我看 playbook」時呼叫。',
    parameters: {
      type: 'object',
      properties: {
        said: { type: 'string', description: '使用者這句話裡稱呼這個 Session 的原話，照他說的填（例如他講的主題、或聽起來像的名字）；他只說「它」「這個」就填那個字' },
        session_id: { type: 'string', description: '清單裡那個 Session 的完整名稱（label），一字不差照抄；或它的 id' },
        kind: { type: 'string', enum: ['snippet', 'playbook'], description: '要打開哪一個列表' },
      },
      required: ['session_id', 'kind', 'said'],
    },
  },
  {
    type: 'function',
    name: 'run_snippet',
    description: '在某個 Session 執行一個 Snippet 或 Playbook：Snippet 是把它的文字送進那個 Session；Playbook 是在這個畫面打開它並按下開始。只在使用者明確要你執行、而且確認過 Session 與名稱之後呼叫。',
    parameters: {
      type: 'object',
      properties: {
        session_id: { type: 'string', description: 'list_sessions 回傳的 id（含開頭的 % 符號）或 Session 完整名稱' },
        session_label: { type: 'string', description: '你跟使用者講的這個 Session 的名稱，必須就是這個 id 的 Session' },
        name: { type: 'string', description: 'list_snippets 回傳的 Snippet 或 Playbook 完整名稱，一字不差照抄' },
        switch_confirmed: { type: 'boolean', description: '要動的不是目前正在討論的 Session，而使用者已明確確認要改到這個時才填 true' },
      },
      required: ['session_id', 'session_label', 'name'],
    },
  },
  {
    type: 'function',
    name: 'clawdline_help',
    description: 'Clawdline 使用說明。使用者問 Clawdline 怎麼用、某個功能在哪、怎麼設定時呼叫：第一次只填 question，會拿到說明目錄（contents，每行是 id、頁面與標題，多半是英文）；再依問題的意思從目錄挑最多三個 id，填進 sections 呼叫第二次，拿到那幾段的內容，只依內容回答。',
    parameters: {
      type: 'object',
      required: ['question'],
      properties: {
        question: { type: 'string', description: '使用者的問題，照他的意思寫成一句' },
        sections: { type: 'array', items: { type: 'string' }, description: '從 contents 挑出的 id（例如 s12），最多三個；第一次呼叫不填' },
      },
    },
  },
  {
    type: 'function',
    name: 'get_devstack_links',
    description: '某個專案的 Dev Stack 連結清單：每個連結的名稱、種類（網站、部署、測試、本機伺服器）、狀態與網址。使用者問某專案有哪些連結、網站或伺服器時呼叫；open 填 true 會同時在目前的畫面上跳出那個專案的 Dev Stack 視窗（不換頁）。',
    parameters: {
      type: 'object',
      required: ['project'],
      properties: {
        project: { type: 'string', description: 'list_projects 回傳的專案名稱或 id，一字不差照抄' },
        open: { type: 'boolean', description: '使用者要你在畫面上打開 Dev Stack 列表時填 true' },
      },
    },
  },
  {
    type: 'function',
    name: 'set_speaking_speed',
    description: '調整你講話的速度，這通電話馬上生效，也存成下次通話的設定。使用者說「講慢一點」「快一點」「恢復正常速度」時呼叫。',
    parameters: {
      type: 'object',
      properties: {
        speed: { type: 'string', enum: ['slower', 'faster', 'normal', '0.8', '0.9', '1.0', '1.1'], description: 'slower／faster 往下或往上調一格；normal 是 1.0；也可以直接給數值' },
      },
      required: ['speed'],
    },
  },
  {
    type: 'function',
    name: 'set_answer_length',
    description: '切換簡短回答：brief 為 true 時一般問答最多三句，false 時完整回答。這通電話馬上生效，也存成下次通話的設定。使用者說「簡短一點」「講詳細一點」時呼叫。',
    parameters: {
      type: 'object',
      properties: { brief: { type: 'boolean', description: 'true 簡短、false 詳細' } },
      required: ['brief'],
    },
  },
  {
    type: 'function',
    name: 'get_call_status',
    description: '查這通電話自己的狀況：用的是哪個語音系統、已經打了多久（秒）、到目前為止花了多少錢（美元）。使用者問「打多久了」「花了多少錢」時呼叫。',
    parameters: { type: 'object', properties: {} },
  },
  {
    type: 'function',
    name: 'end_call',
    description: '依整段對話判斷使用者要結束這通語音電話時呼叫。說完一句簡短道別後，系統會掛斷。',
    parameters: { type: 'object', properties: {} },
  },
  {
    type: 'function',
    name: 'smart_rename_sessions',
    description: '用 Clawdline 的「智慧命名」替 Session 重新取名：機器上的助理依每個 Session 的對話內容各取一個新名稱並直接套用，每個要幾秒。只有在你已經用名稱唸出要改哪幾個、使用者說好之後才呼叫，並帶 confirmed: true。',
    parameters: {
      type: 'object',
      properties: {
        sessions: { type: 'array', items: { type: 'string' }, description: '要重新命名的 Session 完整名稱（label）或 id，一字不差照抄清單或摘要裡的；最多 6 個' },
        confirmed: { type: 'boolean', description: '使用者已經聽過要改哪幾個並說好時填 true' },
      },
      required: ['sessions', 'confirmed'],
    },
  },
  {
    type: 'function',
    name: 'close_session',
    description: '關閉一個 Session。只在使用者明確要求關閉、而且你已經問過「確定要關閉某某嗎」並得到肯定回答之後呼叫。機器判斷還不能安全關閉時不會關，會回報原因。結果有 needs_confirmation 時，使用者聽過原因、仍明確說要關閉，才帶 force_confirmed: true 和原樣照抄的 closeability_version 再呼叫。',
    parameters: {
      type: 'object',
      properties: {
        session_id: { type: 'string', description: 'list_sessions 回傳的 id，或 Session 完整名稱' },
        session_label: { type: 'string', description: '你跟使用者講的這個 Session 的名稱，必須就是這個 id 的 Session' },
        switch_confirmed: { type: 'boolean', description: '要動的不是目前正在討論的 Session，而使用者已明確確認要改到這個時才填 true' },
        force_confirmed: { type: 'boolean', description: '你已經把「還不能安全關閉」的原因告訴使用者，而他明確說還是要關閉時才填 true' },
        closeability_version: { type: 'string', description: '強制關閉時照抄使用者剛確認的那次 close_session 工具結果所回傳的 closeability_version' },
      },
      required: ['session_id', 'session_label'],
    },
  },
  {
    type: 'function',
    name: 'list_machines',
    description: '列出可以開新 Session 的機器（名稱、在不在線、是不是目前這個畫面讀的那台）。使用者要開新 Session、但沒說哪台機器時先呼叫。',
    parameters: { type: 'object', properties: {} },
  },
  {
    type: 'function',
    name: 'list_projects',
    description: '列出某台機器上的專案（名稱與 id）、已安裝的助理，以及各助理的預設模型與可選模型。開新 Session 前用來確認專案、助理和模型。',
    parameters: {
      type: 'object',
      properties: { machine_id: { type: 'string', description: 'list_machines 回傳的 id；省略就是目前這台' } },
    },
  },
  {
    type: 'function',
    name: 'start_session',
    description: '在指定機器的指定專案開一個新的 AI 程式開發 Session。只有在機器、專案、助理都確定、模型也確定（或使用者同意用預設），而且你已經念出完整內容、使用者說好之後才呼叫。',
    parameters: {
      type: 'object',
      properties: {
        project_id: { type: 'string', description: 'list_projects 回傳的專案 id' },
        project_label: { type: 'string', description: '你跟使用者講的專案名稱，必須就是這個 id 的專案' },
        assistant: { type: 'string', description: 'list_projects 回傳的助理 id，例如 claude、codex、antigravity、grok' },
        model: { type: 'string', description: 'list_projects 回傳的模型 value；用預設模型就省略' },
        machine_id: { type: 'string', description: 'list_machines 回傳的機器 id；省略就是目前這台' },
      },
      required: ['project_id', 'project_label', 'assistant'],
    },
  },
  {
    type: 'function',
    name: 'send_message_to_session',
    description: 'Send one message after you have read the full recipient and message to the person and obtained their agreement. You judge confirmation from the conversation, including natural language; do not call before agreement or ask again for unchanged approved content. Tools do not re-check transcript wording or playback timing. 送出前由你先念完整收件對象與內容、詢問並等使用者同意；由你判斷是否已確認，已同意的相同內容不要重問。',
    parameters: {
      type: 'object',
      properties: {
        session_id: { type: 'string', description: '清單裡那個 Session 的完整名稱（label），一字不差照抄；或它的 id' },
        message: { type: 'string', description: '要傳送給該 Session 的文字內容' },
        session_label: { type: 'string', description: '你跟使用者講的這個 Session 的名稱，必須就是這個 id 的 Session' },
        switch_confirmed: { type: 'boolean', description: '要動的不是目前正在討論的 Session，而使用者已明確確認要改到這個時才填 true' },
      },
      required: ['session_id', 'message', 'session_label'],
    },
  },
] as const

/** A tool's name as the definitions spell it: the keys `TOOL_ROUTE` must cover, no more, no fewer. */
export type CopilotToolName = (typeof COPILOT_TOOLS)[number]['name']

/**
 * How a managed call (`workEnabled`) treats each tool:
 *
 * - `read`: answered at once; the closed immediate read path.
 * - `action`: view navigation and conversational messages, run at once.
 * - `board`: the Session message board's call-local plan, offered to the
 *   call and applied by `CopilotSessionBoards`, never immediate.
 * - `work`: every other mutation, refused at once and submitted through the
 *   durable work list, where it is confirmed.
 */
export type ToolRoute = 'read' | 'action' | 'board' | 'work'

/**
 * Every tool's route. A tool added to `COPILOT_TOOLS` without a route here,
 * or a route for a tool that is not defined, fails the type check at this
 * table, so a new tool cannot fall into the work list by omission. The route
 * lives beside the definitions, not in them: `COPILOT_TOOLS` is sent as it is
 * to the Realtime API and to the machine as tool contracts.
 */
const TOOL_ROUTE = {
  list_session_boards: 'read',
  get_session_board: 'read',
  prepare_session_board: 'board',
  confirm_session_board: 'board',
  get_session_github_changes: 'read',
  get_status_briefing: 'read',
  list_sessions: 'read',
  get_sessions_summary: 'read',
  get_session_recap: 'read',
  get_session_summary: 'read',
  get_session_activity: 'read',
  explain_session_reply: 'read',
  get_session_screen: 'read',
  open_session: 'action',
  answer_session_question: 'action',
  get_session_updates: 'read',
  get_session_notes: 'read',
  list_snippets: 'read',
  open_snippets: 'action',
  run_snippet: 'work',
  clawdline_help: 'read',
  // Opening a Project's Dev Stack tab with `open: true` is not a read (`immediateVoiceRead`).
  get_devstack_links: 'read',
  set_speaking_speed: 'work',
  set_answer_length: 'work',
  get_call_status: 'read',
  end_call: 'action',
  smart_rename_sessions: 'work',
  close_session: 'work',
  list_machines: 'read',
  list_projects: 'read',
  start_session: 'work',
  send_message_to_session: 'action',
} as const satisfies Record<CopilotToolName, ToolRoute>

/** The route of a tool the model named; undefined for a name no definition has. */
function routeOf(name: string): ToolRoute | undefined {
  return Object.hasOwn(TOOL_ROUTE, name) ? TOOL_ROUTE[name as CopilotToolName] : undefined
}

/** Closed immediate read path. Changes stay owned by the durable executor. */
export function immediateVoiceRead(name:string,args:Record<string,unknown>):boolean {
  return routeOf(name)==='read' && !(name==='get_devstack_links' && args.open===true)
}
/** View navigation and conversational messages run directly; other mutations use the work list. */
export function immediateVoiceAction(name:string):boolean { return routeOf(name)==='action' }
export const CALL_WORK_TOOLS = [
  ...COPILOT_TOOLS.filter(tool=>TOOL_ROUTE[tool.name]==='board'),
  ...COPILOT_TOOLS.filter(tool=>TOOL_ROUTE[tool.name]==='read'||TOOL_ROUTE[tool.name]==='action'),
  {type:'function',name:'get_voice_work',description:'Read the saved voice requests, pending tasks and planning errors. Use this before discussing work progress or retrying a failed request.',parameters:{type:'object',properties:{}}},
  {type:'function',name:'queue_voice_work',description:'Submit saved input IDs as continuing work when the person asks for an action, a multi-step task, or ongoing tracking. Do not queue an ordinary question that immediate read tools can answer. Use only the exact input IDs supplied by the application; never invent or rewrite the request. Mutations still require confirmation in the work list.',parameters:{type:'object',properties:{input_ids:{type:'array',items:{type:'string'}}},required:['input_ids']}},
  {type:'function',name:'retry_voice_work',description:'Retry the exact failed saved input IDs only when the person explicitly asks to retry. Read get_voice_work first. Never retry automatically or approve a mutation.',parameters:{type:'object',properties:{input_ids:{type:'array',items:{type:'string'}}},required:['input_ids']}},
]
