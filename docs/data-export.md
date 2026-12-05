# 資料匯出與匯入

Famo 可以把本機資料匯出成兩種檔案：

| 格式 | 內容 | 用途 |
| --- | --- | --- |
| JSON（`famo-export` 第 1 版） | 任務、Project、Board 和設定 | 完整備份，可匯入另一台 Famo |
| CSV | 任務 | 在 Excel、Numbers 或 Google 試算表檢視、篩選 |

兩者都可選擇是否包含「最近刪除」的任務（刪除後 7 天內、仍可還原的任務）。已超過 7 天的任務不會匯出。

## 匯出方式

- 設定 → 一般 → 本機資料 → 「匯出資料…」：選擇格式及是否包含最近刪除。桌面版會開啟 macOS 儲存視窗，瀏覽器版直接下載檔案。
- 命令列：`famo export --db PATH --format json|csv -o FILE [--include-deleted]`。`-o -` 輸出到標準輸出。檔案先寫入同資料夾的暫存檔，成功後才取代目標，失敗不會留下不完整的檔案，檔案權限為 `0600`。
- HTTP（僅網頁／桌面介面使用的本機 API，Agent API 不提供）：`GET /api/export?format=json|csv&include_deleted=true|false`，回應為 `Content-Disposition: attachment` 的串流下載。

匯出以分頁讀取任務，記憶體用量不隨任務數量成長，匯出期間也不會阻塞其他操作。結果不是單一時間點的快照：匯出期間新增或修改的任務可能出現，也可能沒有。

檔案不含同步網址、帳號、Access 憑證、Agent API 開關或任何 token。檔案**包含**任務內容，以及 Project 與 Agent 工作區的本機資料夾路徑，請像備份一樣妥善保管。

## JSON 格式

```json
{
  "format": "famo-export",
  "version": 1,
  "app_version": "1a2b3c4",
  "exported_at": "2026-12-05T01:02:03.456Z",
  "includes": { "deleted": false },
  "settings": { "agent_workspace": { "dir": "/Users/me/work", "prompt": "…" } },
  "projects": [
    { "id": "…", "name": "Work", "color": "#4F87CC", "position": 0, "workspace_dir": "", "workspace_prompt": "", "version": 3 }
  ],
  "boards": [
    { "id": "…", "name": "Everything", "icon": "star", "project_ids": ["…"], "version": 1 }
  ],
  "tasks": [
    {
      "id": "…", "title": "Write report", "scheduled_date": "2026-12-01", "project_id": "…",
      "description": "Markdown notes", "completed_at": null, "deleted_at": null,
      "created_at": "2026-11-30T09:00:00Z", "updated_at": "2026-11-30T09:00:00Z",
      "version": 2, "links": [{ "url": "https://example.com" }]
    }
  ]
}
```

- `format` 固定為 `famo-export`。不相容的變更會提高 `version`；匯入端遇到不認得的版本會拒絕。同一版內只會新增欄位，匯入端應忽略不認得的欄位。
- `app_version` 是產生檔案的 Famo 版本（發行版本或 Git 修訂，找不到時為 `dev`），僅供參考。
- `tasks` 依手動排序，每個物件與同步協定 v1 的任務文件相同。`scheduled_date` 為 `YYYY-MM-DD` 或空字串，沒有 Project 時省略 `project_id`，時間為 RFC 3339。`deleted_at` 不為 `null` 的任務在最近刪除中。`links` 一定是陣列。
- `projects` 依使用者排序，`position` 為 0 起算的順序。`id`、`name`、`color`、`position` 與同步集合文件相同，另外保留 `workspace_dir`、`workspace_prompt` 和 `version`。
- `boards` 的 `project_ids` 引用 `projects`，`icon` 為內建圖示名稱。
- `settings.agent_workspace` 是「設定 → Agents」的工作區路徑與指引。
- 各物件的 `version` 是本機樂觀鎖計數，匯入時會重設為 1（見下）。

### 與 `famo-sync-export` 的關係

同步 Worker 的 `famo-sync-export` 第 1 版是另一個檔案：它屬於一個同步帳號，每個任務包在 `{ "sequence", "task" }` 裡，並帶有 `account_id`；Project 與 Board 放在 `collections`，只含各裝置共用的欄位。本機匯出沒有帳號和變更序號，卻要保留 Project 的工作區欄位和設定，因此沒有沿用同一個外框，而是定義獨立、各自編號的 `famo-export`。

兩者的內容刻意一致，轉換只是搬欄位：

| `famo-sync-export` | `famo-export` |
| --- | --- |
| `tasks[].task` | `tasks[]`（同一份任務文件，丟棄 `sequence`） |
| `collections.projects[]` | `projects[]`（補上 `workspace_dir`、`workspace_prompt`、`version`，或留空） |
| `collections.boards[]` | `boards[]`（同欄位，補上 `version`） |
| `account_id`、`collections.version`、`sequence` | 不轉換 |

## CSV 格式

UTF-8 並以 BOM 開頭，讓 Excel 正確辨識中文。第一列是欄位名稱，之後每件任務一列，換行用 `\n`：

| 欄位 | 說明 |
| --- | --- |
| `id` | 任務 ID |
| `title` | 標題 |
| `notes` | 備註（Markdown 原文，可含換行） |
| `date` | `YYYY-MM-DD`，未排日期時為空 |
| `project` | Project 名稱，未分類時為空 |
| `completed_at` | 完成時間（UTC，RFC 3339），未完成時為空 |
| `created_at`、`updated_at` | 建立與更新時間（UTC，RFC 3339） |
| `links` | 相關連結，多個以換行分隔 |
| `deleted_at` | 刪除時間；只有包含最近刪除時才可能有值 |

含逗號、引號或換行的欄位會依 RFC 4180 加上引號並跳脫。為避免 CSV 公式注入，開頭是 `=`、`+`、`-`、`@`、Tab 或 CR 的欄位會加上前導的 `'`，試算表會把它當成文字標記而不顯示。因此以 `-` 開頭的標題（例如 `-5 度`）在 CSV 內會是 `'-5 度`。CSV 只用於檢視，無法匯入；需要完整備份請用 JSON。

## 匯入 JSON

目前提供命令列：

```sh
famo import --db PATH --file famo-export.json [--mode merge|new] [--settings] [--dry-run]
```

整個檔案在單一交易內匯入，任何錯誤都不會寫入任何資料。`--dry-run` 只顯示結果。輸出是 JSON 摘要，列出 Project、Board、任務各自新增與已存在的數量。建議先結束 Famo 或確認它沒有正在大量寫入。

- `merge`（預設）：以 ID 比對。已存在的任務、Project、Board 保持原樣並略過，所以重複匯入同一個檔案不會產生重複，也不會蓋掉本機後來的修改。Project 與 Board 的名稱不可重複，ID 不同但名稱相同（不分大小寫）時視為同一個，檔案中的任務會歸入既有的 Project。
- `new`：任務、Project、Board 一律使用新的 ID，同一個檔案匯入兩次會有兩份任務。名稱相同的 Project 與 Board 仍會共用既有的。
- 匯入的任務保留標題、備註、日期、連結、完成與刪除狀態、建立與更新時間，以及檔案中的排序（接在現有任務之後）。版本一律從 1 開始：同步協定要求新任務的版本為 1，而版本只是本機的併發計數，不是內容。
- `--settings` 才會還原 Agent 工作區設定；檔案中的資料夾在本機不存在時沿用現有路徑，只還原指引。Agent API 開關和同步設定不會被匯入。
- 檔案內容不合法（格式或版本不符、ID 空白或重複、標題空白、日期或連結無效、引用不存在的 Project）時會回報錯誤並結束。未知的欄位會被忽略。檔案大小上限 256 MB。

TODO：Todoist 匯入器（PR #68）合併後，將本匯入器改為其 `Source`，讓介面提供含預覽的單一匯入流程。
