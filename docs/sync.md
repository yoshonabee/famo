# 跨裝置同步

Mac 仍可離線使用 SQLite。設好同步後，Mac 背景會推送任務異動並拉取遠端結果。手機從同一個 HTTPS 網域開啟 Famo，底部可切換 Boards、Projects 和搜尋。點頁首的 Board 名稱可切換清單，或編輯 Board 名稱、圖示和 Project 篩選。點浮動 `+` 可連續記下任務，日期與 Project 選項會沿用目前檢視的脈絡。點任務可在詳情調整或清除日期。Project 編輯使用與 Mac 相同的預設色票。

同步涵蓋任務內容、日期、連結、完成狀態、刪除和還原，也包含 Project 的名稱、顏色、順序及 Board 的名稱、圖示和 Project 篩選。手機網頁使用預設外觀，任務連結仍會保存及同步，可從 Mac 查看。刪除 Project 後，原本的任務會顯示為未分類，相關 Board 會移除該篩選。Mac 的 Project Agent 工作區路徑和提示詞、任務的手動排序、側欄順序和外觀偏好各自留在本機。

啟用同步會把這份 SQLite 中的任務、Project 和 Board 傳到所指定的 Worker 和 D1。D1 保留已接受的任務版本和刪除紀錄，本機「最近刪除」到期後仍可供其他裝置同步。建議先用測試資料庫驗證部署，再設定日常使用的資料庫。同一份資料庫的同步紀錄會綁定網址和帳號。搬到另一個 Worker 或帳號時，用另一份本機資料庫開始。

Mac 程序執行時與手機網頁在前景時，會用 WebSocket 接收遠端異動通知，再透過同步 API 拉取資料。連線建立、重新連線時會補拉，連線正常時每 15 分鐘做一次校對。網頁切到背景時保留 WebSocket，暫停心跳和通知觸發的拉取。回到前景時，若連線仍開啟，網頁會先送一次心跳，收到回覆後依游標補拉。連線已斷開或心跳逾時時，會重連後補拉。前景心跳每 30 秒送一次。WebSocket 不可用時，Mac 活躍期間預設每 30 秒同步一次，閒置 5 分鐘後暫停輪詢。手機網頁在前景每 10 秒拉取一次。Mac 的備援輪詢間隔可在 `famo-sync.json` 設定 `interval_seconds`。本機寫入或按「同步」仍會立即觸發同步。

網頁會在目前分頁保存尚未確認的寫入，重新載入時用相同的操作 ID 重試。新版網頁上線後，開著的分頁會在下一次任務同步時看到重整提示。如果管理者提高最低相容版本，舊分頁會顯示必須重整才能繼續的對話框。網頁的手動任務排序、外觀和語言會保存在瀏覽器。

Mac 主視窗、選單列面板和手機網頁都會顯示同步燈號。首次成功同步前顯示黃燈。成功同步後，若後續同步在 3 秒內完成，燈號會維持綠色。待同步異動或同步作業持續至少 3 秒時，會切換為黃燈。灰燈表示離線，紅燈表示同步失敗或需處理版本衝突；有衝突時燈號旁會顯示衝突數，按下即可開啟「同步衝突」。將滑鼠移到燈號上、用鍵盤聚焦燈號，或在觸控螢幕上點一下，可查看狀態、開啟提示當下距上次成功同步多久，以及待送異動數。沒有衝突時，按燈號可立即同步。

## 資料更新流程

[下載 HTML 流程圖](sync-flow.html)後可直接用瀏覽器開啟。以下以 Mac 修改任務、手機網頁收到異動為例。從手機編輯時，兩個 Client 交換角色。

1. Mac 先將修改存入本機 SQLite，並排入待送佇列，再送出 `POST /api/sync/push`。Cloudflare Access 放行後，Worker 驗證 JWT 和同步帳號。
2. Worker 在 D1 交易中檢查操作 ID 和任務版本。成功時，D1 保存新版本及變更序號。版本衝突會回傳 HTTP 409，該次寫入不會廣播通知。
3. 提交成功後，Worker 回傳 HTTP 200 給 Mac，並在背景呼叫該帳號的 Durable Object。兩個 Client 已透過 Access 建立 WebSocket，Durable Object 沿用這些連線廣播變更類型和序號。
4. 手機收到通知後，以最後已套用的游標呼叫 `GET /api/sync/pull?after=...`。Worker 從 D1 讀取游標之後的變更，手機套用資料並更新畫面和游標。如果回應還有分頁，手機會接著拉取。
5. 如果手機錯過通知，回到前景或重連時會依游標補拉。連線正常時也會每 15 分鐘校對一次。

WebSocket 通知本身不會新增一次進入 Worker 的 HTTP 請求。原始寫入、WebSocket 握手和接收端後續的拉取都會計入 Worker invocations，Worker 呼叫 Durable Object 廣播則使用 Durable Objects 自己的額度。任務批次寫入走 `/api/sync/push-batch` 並送出一則通知。Projects 和 Boards 共用一個集合版本，接收端透過 `GET /api/sync/collections` 讀取最新集合。 網頁成功寫入任務時會用 HTTP 回應立即更新畫面，收到同一筆已確認的通知時會略過重新讀取。任務游標仍由拉取結果推進。

## 本機驗證

準備 Go 1.26.11、Node.js 24 和 Chromium，從專案根目錄執行：

```sh
npm --prefix web ci
npm --prefix sync ci
(cd web && npx playwright install chromium)
npm --prefix sync run typecheck
npm --prefix sync test
npm --prefix web run test:e2e:sync
node scripts/test-sync.mjs
```

整合測試啟動本機 Wrangler、D1、Go 程序和手機尺寸的 Chromium，使用各自的暫存資料庫。驗證桌面離線新增後重啟、回應中斷後重送、手機新增和完成、雙裝置版本衝突、解決衝突及刪除。也驗證離線新增 Project／Board 後上傳、手機改名及更新篩選回到 Mac、刪除後解除關聯，以及本機工作區設定保留。測試也會從手機 Board 連續新增兩筆、改期和清除其中一筆的日期，並在桌面 API 核對兩筆任務的日期及 Project。可將截圖輸出路徑傳給腳本。

要手動操作，先用 `npm --prefix web run build:sync` 建置手機網頁，再從 `sync/` 目錄啟動 Worker。將指令中的測試 token 替換為自選的隨機值：

```sh
npx wrangler d1 migrations apply DB --local --config wrangler.dev.jsonc
npx wrangler dev --local --ip 127.0.0.1 --port 8789 --config wrangler.dev.jsonc --var LOCAL_SYNC_TOKEN:<test-token>
```

在同一台電腦開啟 `http://127.0.0.1:8789`。另以測試資料庫啟動桌面版或命令列版，測試設定檔內容為 `{"url":"http://127.0.0.1:8789","account":"personal","interval_seconds":1}`。在啟動程序的環境中將 `FAMO_SYNC_LOCAL_TOKEN` 設為同一個 token，並用 `-sync-config` 指定測試設定檔。測試模式依賴 loopback 與明確啟用的 token，正式部署使用 Cloudflare Access。

## Cloudflare 設定與部署

1. 建立 D1 資料庫，記下名稱和 database ID；準備 Cloudflare 管理的自訂網域，例如 `sync.example.com`。 [D1 入門](https://developers.cloudflare.com/d1/get-started/)
2. 在 Zero Trust 建立 Self-hosted Access 應用程式，保護該完整主機名及其所有路徑。新增只包含自己完整 email 的 **Allow** 規則，以及只包含專用 token 的 **Service Auth** 規則。記下應用程式 AUD、團隊網址和 service token 的 Client ID；Client Secret 留給 Mac 鑰匙圈。瀏覽器沿用這個應用程式的登入，Worker 驗證 JWT 的簽名、簽發者和 AUD，並將 service token 限制在同步 API。兩種身分都對應同一個內部帳號。 [Service tokens](https://developers.cloudflare.com/cloudflare-one/access-controls/service-credentials/service-tokens/) [JWT 驗證](https://developers.cloudflare.com/cloudflare-one/access-controls/applications/http-apps/authorization-cookie/validating-json/)
3. 從 `sync/` 將 `wrangler.example.jsonc` 複製為 `wrangler.local.jsonc`。填入 D1 名稱與 ID、`routes[0].pattern` 和 `ACCESS_HOST`（同一主機名），以及 `ACCESS_ISSUER`（例如 `https://your-team.cloudflareaccess.com`）、`ACCESS_AUDIENCE`、`ACCESS_EMAIL`、`ACCESS_SERVICE_CLIENT_ID` 和 `ACCESS_ACCOUNT_ID`（自選穩定識別碼，例如 `personal`）。Worker 僅服務指定主機，範本也停用 `workers.dev` 和預覽入口。 [Wrangler 設定](https://developers.cloudflare.com/workers/wrangler/configuration/)
4. 首次部署或版本有新增 D1 migration 時，先用部署設定檔套用 migration：

   ```sh
   (cd sync && npx wrangler d1 migrations apply DB --remote --config wrangler.local.jsonc)
   ```

   從專案根目錄執行 `make deploy-sync`，安裝鎖定的相依套件、建置手機網頁，並使用 `sync/wrangler.local.jsonc` 部署 Worker。

5. 在 Workers 的 **Domains & Routes** 確認只有正式自訂網域啟用。用手機登入測試；以登出或另一個帳號的瀏覽器確認無法取用。同一個 service token 應只可讀寫同步 API，開啟網頁路徑會被拒絕。完成 Mac 設定後，用測試任務跑一次離線新增、手機勾選和 Mac 收到結果的流程。 [Workers 預覽入口](https://developers.cloudflare.com/workers/previews/)

CI 可從乾淨 checkout 執行 `node sync/configure-deploy.mjs` 產生同格式的 `sync/wrangler.local.jsonc`。設定 `FAMO_D1_DATABASE_ID`、`FAMO_SYNC_HOST`、`FAMO_ACCESS_ISSUER`、`FAMO_ACCESS_AUDIENCE`、`FAMO_ACCESS_EMAIL`、`FAMO_ACCESS_SERVICE_CLIENT_ID`、`FAMO_ACCESS_ACCOUNT_ID`，以及選填的 `FAMO_D1_DATABASE_NAME`。若 CI 使用 dotenv 檔，可以 `node --env-file=sync/.env.local sync/configure-deploy.mjs` 明確載入。部署步驟讓 Wrangler 從環境讀取 `CLOUDFLARE_ACCOUNT_ID` 與 `CLOUDFLARE_API_TOKEN`，後者放在 CI secret。部署用 API token 與 Mac 同步用 service token 各自獨立。

### 啟用 WebSocket 與網頁版本門檻

- 用 CI 產生設定的部署會自動加入 `SYNC_EVENTS` binding 和 `sync-events-v1` migration。手動維護 `sync/wrangler.local.jsonc` 的部署，請從範本合併 `durable_objects` 和 `migrations`，保留現有的網域、Access 設定和 D1 binding。執行 `make deploy-sync` 後，Wrangler 會建立 SQLite-backed Durable Object。這次更新使用現有的 D1 schema。 [Durable Object migrations](https://developers.cloudflare.com/durable-objects/reference/durable-objects-migrations/#legacy-migrations)
- 在 Cloudflare 網域的 **Network → WebSockets** 確認開啟。現有整個主機名的 Access 保護也適用於 `/api/sync/events`。如果另外建立了僅供 Mac 使用的路徑政策，確認它涵蓋新端點，且同一端點也允許瀏覽器登入的身分。部署後用新版 Mac 與手機各改一筆任務，確認另一台裝置快速收到更新。 [Cloudflare WebSockets](https://developers.cloudflare.com/network/websockets/)
- `vars.MIN_WEB_PROTOCOL` 預設為 `"0"`。CI 用 `FAMO_MIN_WEB_PROTOCOL` 設定同一個門檻。目前網頁協定版本是 1。先以預設門檻發布本版，讓既有分頁有機會載入支援提示的版本。日後遇到不相容變更，在 `web/src/lib/cloud-version.ts` 提高 `webProtocol`，確認相容的新網頁已可載入，再把最低門檻提高到該版本。低於門檻的網頁讀寫與 WebSocket 握手會收到 HTTP 412。支援提示的分頁會在同步時顯示強制重整，早於本功能的分頁則需手動重整。Mac service token 仍可正常同步。若需要復原門檻，降低變數後部署。

## 驗證模式

Worker 的驗證方式由 `vars.AUTH_MODE` 決定：

| 模式 | 設定 | 說明 |
| --- | --- | --- |
| `access` | `ACCESS_*` 變數 | 預設。Cloudflare Access 保護整個主機名，瀏覽器身分和 service token 都對應 `ACCESS_ACCOUNT_ID` 這一個帳號，並提供手機網頁 |
| `bearer` | `TOKEN_VERIFIER` Service Binding | 由另一個 token 驗證 Worker 決定每個請求屬於哪個帳號，一個部署可服務多個帳號。只提供同步 API，不提供手機網頁 |
| `local` | `LOCAL_SYNC_TOKEN` | 只在 loopback 位址上使用的本機測試模式 |

沒有設定 `AUTH_MODE` 時沿用舊規則：只設定 `LOCAL_SYNC_TOKEN`、沒有任何 `ACCESS_*` 變數時為 `local`，其他情況為 `access`，因此既有部署不需要修改。`AUTH_MODE` 填入其他值，或所選模式缺少必要設定時，Worker 拒絕所有請求。

不論哪種模式，D1 的每個查詢都只能透過 `sync/src/db/` 的資料存取層執行。這一層的每個語句都把帳號 ID 綁定為參數 `?1`，`sync/test/sql-boundary.test.mjs` 會在 CI 檢查 `src/db/` 以外沒有 SQL 或 D1 binding。

WebSocket 訂閱會在身分到期時關閉，關閉碼為 4001。Access 模式以 JWT 到期時間為準，bearer 模式取 token 到期時間和 `sync.until` 中較早的一個。每個帳號的 Durable Object 以 alarm 在到期時關閉連線，不必等到下一則通知。

### Bearer 模式

Bearer 模式讓同步 Worker 接上任何實作下列 RPC 介面的 token 驗證 Worker。用戶端在每個同步請求和 WebSocket 握手都送出 `Authorization: Bearer <token>`。Worker 不接受 cookie、網址參數或 Access 標頭中的 token，token 必須是 RFC 6750 的 b64token 格式，長度不超過 4,096 字元。

```ts
interface TokenVerifier {
  verify(
    token: string,
    audience: 'sync',
  ): Promise<{
    accountID: string // [A-Za-z0-9_-]{1,128}
    sessionID?: string | null // [A-Za-z0-9_-]{1,128}，用來中斷單一裝置的連線
    expiresAt: number // token 到期時間，epoch 毫秒
    sync: { allowed: boolean; until: number | null } // 是否可同步，到何時為止（epoch 毫秒）
  } | null>
}
```

- `verify` 回傳 `null` 代表不接受這個 token（不存在、已過期或已撤銷），Worker 回傳 HTTP 401 `invalid_token` 和 `WWW-Authenticate` 標頭。缺少 `Authorization` 或格式不符時也回傳 401。
- `sync.allowed` 為 false，或 `until` 已過時，`push`、`push-batch`、`pull`、`collections` 和 WebSocket 握手都回傳 HTTP 403 `{code:"sync_not_allowed",until}`。RPC 以 epoch 毫秒傳遞時間，HTTP 回應的 `until` 則和協定中其他時間一樣使用 ISO 8601 UTC 字串，例如 `"2027-01-01T00:00:00Z"`，沒有期限時為 `null`。
- `verify` 丟出錯誤、超過 5 秒未回應、回傳格式不符，或部署沒有 `TOKEN_VERIFIER` binding 時，Worker 回傳 HTTP 503 `auth_unavailable` 並附上 `Retry-After`，不會放行請求。
- 每個請求都會呼叫一次 `verify`，Worker 不快取結果，所以驗證服務撤銷 token 後，下一個 HTTP 請求就會被拒絕。已建立的 WebSocket 可以用下文的 `SyncAdmin.disconnect` 立即中斷。
- `X-Famo-Sync-Account` 仍只用來核對帳號，不能用來選擇帳號。

#### 用範例驗證器自架

`sync/verifier/index.ts` 是一個最小的驗證 Worker：它從 secret `SYNC_TOKENS` 讀取固定的 token 清單，不需要其他服務，也可當作自行實作驗證服務時的參考。清單中只保存 token 的 SHA-256，每次驗證回傳一小時後到期，WebSocket 因此每小時重新驗證一次。

1. 產生 token 和它的 SHA-256。token 給用戶端使用，雜湊放進 secret：

   ```sh
   token=$(openssl rand -hex 32)
   printf %s "$token" | shasum -a 256
   ```

2. 從 `sync/` 部署範例驗證器並設定 secret。內容是 JSON 陣列，`session_id`、`sync_allowed`（預設 true）和 `sync_until`（ISO 8601 時間或 null）可省略。範本已停用 `workers_dev` 和預覽網址，驗證器只能透過 Service Binding 呼叫：

   ```sh
   npx wrangler deploy --config wrangler.verifier.example.jsonc
   npx wrangler secret put SYNC_TOKENS --config wrangler.verifier.example.jsonc
   # 輸入：[{"token_sha256":"<雜湊>","account_id":"personal","session_id":"mac"}]
   ```

3. 在 `wrangler.local.jsonc` 將 `AUTH_MODE` 改為 `"bearer"`，移除 `ACCESS_*` 變數，並加入 binding：

   ```jsonc
   "services": [
     {
       "binding": "TOKEN_VERIFIER",
       "service": "famo-sync-verifier",
       "entrypoint": "StaticTokenVerifier"
     }
   ]
   ```

   Bearer 模式不提供網頁，可以刪除 `assets` 設定。同步 Worker 的主機名不再需要 Access 應用程式保護。部署後用 `curl -H "Authorization: Bearer $token" https://sync.example.com/api/sync/pull` 確認回傳 200，錯誤的 token 回傳 401。

要撤銷 token，從 `SYNC_TOKENS` 刪除對應項目後重新設定 secret。新的 HTTP 請求立即被拒絕，已連線的 WebSocket 最晚在一小時內關閉。

本機可以同時啟動兩個 Wrangler 程序測試，`wrangler dev` 會自動連接兩者的 Service Binding。驗證器的 secret 用 `--env-file` 傳入，同步 Worker 使用另一份把 `AUTH_MODE` 設為 `bearer`、加入上述 `services` 的設定檔。Mac 同步程序在 loopback 網址上會把 `FAMO_SYNC_LOCAL_TOKEN` 當作 bearer token 送出，所以可用同一個 token 測試。

## 管理入口 SyncAdmin

升級到含 bearer 模式與 `SyncAdmin` 的版本時，先套用 D1 migration `0004_task_sequence_index.sql` 再部署 Worker。它為 `sync_tasks.sequence` 建立索引，刪除變更紀錄時的外鍵檢查不必掃描所有任務，壓縮和 `deleteAll` 在資料量大時才不會變慢。

Worker 另外匯出 `SyncAdmin` RPC 入口，給同一個 Cloudflare 帳號中的其他 Worker 透過 Service Binding 呼叫。它沒有 HTTP 路由，無法從網路存取：

```jsonc
"services": [{ "binding": "SYNC_ADMIN", "service": "famo-sync", "entrypoint": "SyncAdmin" }]
```

| 方法 | 說明 |
| --- | --- |
| `disconnect(accountID, sessionID?)` | 關閉該帳號某個 session 的 WebSocket，省略 `sessionID` 時關閉全部，回傳 `{closed}` |
| `deleteAll(accountID, {batchSize?, maxRounds?})` | 先中斷該帳號的連線，再刪除該帳號在 D1 的任務變更、任務、集合和計數。每輪每張表最多刪除 `batchSize`（預設 1,000）列，最多 `maxRounds`（預設 25）輪。回傳 `{done,deleted:{tasks,changes,collections}}`，`done` 為 false 時再呼叫一次即可接續。呼叫前應先停止核發該帳號的 token，否則新的寫入會再建立資料 |
| `export(accountID)` | 回傳 `famo-sync-export` 第 1 版 JSON 的 `ReadableStream`，可用 `new Response(stream).json()` 讀取或直接寫入儲存空間 |

帳號 ID 格式不符時，方法會丟出錯誤。自架時也可以寫一個綁定 `SyncAdmin` 的小 Worker，用來匯出或清除資料。

`famo-sync-export` 第 1 版格式如下。`tasks` 依任務 ID 排序，每個任務只列目前版本，包含仍在保留期內的刪除紀錄（`deleted_at` 不為 null）。`sequence` 是該版本的變更序號，各帳號共用同一個序列。匯出期間如果仍有寫入，結果不保證是同一時間點的快照。

```json
{
  "format": "famo-sync-export",
  "version": 1,
  "account_id": "personal",
  "exported_at": "2026-12-01T12:00:00.000Z",
  "collections": { "version": 1, "projects": [], "boards": [] },
  "tasks": [{ "sequence": 3, "task": { "id": "...", "version": 3 } }]
}
```

`collections` 與 `GET /api/sync/collections` 相同，`task` 與協定 v1 的任務文件相同。之後若有不相容的變更，會提高 `version`。

## Mac 設定與版本衝突

Mac 會立即儲存本機修改，並在第一筆寫入後等待 1 秒，再把任務異動一起送出。按「同步」可以立即送出佇列。

在 Mac 版開啟「設定 → 一般 → 跨裝置同步」，可填寫同步網址、帳號及輪詢間隔。「設定教學」列出 Cloudflare 與鑰匙圈的準備步驟。儲存會以擁有者專用的檔案權限寫入資料庫旁的 `famo-sync.json`，Access 憑證由鑰匙圈保存。

也可手動編輯同一份檔案。預設路徑為 `~/Library/Application Support/Famo/famo-sync.json`，內容如下：

```json
{
  "url": "https://sync.example.com",
  "account": "personal"
}
```

在 macOS「鑰匙圈存取」的登入鑰匙圈分別建立以下兩個一般密碼項目。兩筆的「帳號」都填設定檔的 `account`，並將範例網址換成正式同步來源。

| 鑰匙圈項目名稱 | 密碼 |
| --- | --- |
| `Famo Sync https://sync.example.com Client ID` | Cloudflare Access service token Client ID |
| `Famo Sync https://sync.example.com Client Secret` | Cloudflare Access service token Client Secret |

重啟 Famo 套用設定或更新後的鑰匙圈憑證。要暫停同步，可移開設定檔後重啟。命令列版 `famo` 需傳入 `-sync-config` 才會執行同步。

如果兩台裝置從同一版本修改任務，伺服器先接受的版本保留在遠端；Mac 保存兩個版本供選擇。

### 在 App 中解決衝突

有衝突時，Mac 主視窗、選單列面板和本機網頁的同步燈號會轉紅，並顯示衝突數。命令列版 `famo` 的本機網頁即使未啟用同步，只要資料庫裡有衝突，也會顯示燈號；網頁在前景時每 10 秒檢查一次，切回分頁或視窗取得焦點時立即檢查，切到背景時暫停。按燈號開啟「同步衝突」；從選單列面板按燈號，會開啟或切換到主視窗並在那裡顯示。

- 每項任務並排列出「這台裝置（我的）」與「另一台裝置（伺服器）」的標題、備註、日期、Project、完成狀態和連結，不同的欄位以底色、左側色條和「不同」標籤標示。只存在於伺服器的 Project 會顯示伺服器集合中的名稱；查不到名稱時顯示「Project 尚未同步」。
- 「保留我的版本」以所見的遠端版本為基準重新送出本機版本；「採用另一台裝置的版本」以遠端版本取代本機版本。
- 兩邊都未刪除時，可按「逐欄選擇」，在不同的欄位各選一邊，再按「儲存合併結果」。合併結果會以本機修改儲存，任務的本機版本號加一，再以所見的遠端版本為基準排入同步。全部選同一邊時，結果與整份保留該版本相同。
- 一邊刪除、另一邊修改時，表格第一列顯示刪除狀態，按鈕改為「維持刪除」／「還原另一台裝置的版本」，或「保留我的修改並還原」／「在這台裝置也刪除」。伺服器上已不存在的任務可「重新上傳我的版本」或「從這台裝置移除」。這些情況不提供逐欄合併。
- Projects 和 Boards 列出兩邊的完整清單，標出只在一邊或內容不同的項目，只能整組保留其中一邊。
- 衝突超過一個時，可「全部保留我的版本」或「全部採用另一台裝置的版本」。按下後會先顯示衝突數與所選方式，按「確認」才套用，按「取消」或 Escape 返回。每個衝突仍各自核對版本，若有衝突在解決前又有變動，會保留該項並提示重新檢查。

選擇後，下次同步會上傳結果；Mac 會立即排入一次同步。若衝突在檢視時又被更新，對話框會載入最新版本並請你重新選擇。對話框可用 Tab 和方向鍵操作，Escape 關閉；解決一項後，焦點移到下一個衝突。

本機網頁 API 提供相同功能，供本機視窗使用，不在 Agent API 上提供：`GET /api/sync/conflicts` 列出衝突與兩個版本，`POST /api/sync/conflicts/tasks/{id}/resolve` 接收 `{choice,local_version,remote_version,fields}`，`choice` 為 `local`、`remote` 或 `merge`，`fields` 將 `title`、`notes`、`date`、`project`、`completed`、`links` 對應到 `local` 或 `remote`。`POST /api/sync/conflicts/collections/resolve` 接收 `{choice,local_token,remote_version}`，`POST /api/sync/conflicts/resolve-all` 接收 `{choice,tasks,collections}`。版本不符回傳 `409`，找不到衝突回傳 `404`。這些端點與下方 CLI 指令使用同一套解決邏輯。

![同步衝突對話框（淺色）](screenshots/sync-conflicts-light.png)
![同步衝突對話框（深色）](screenshots/sync-conflicts-dark.png)

### 用 CLI 解決衝突

CLI 仍可使用。用 CLI 查看兩個版本，再將所見的版本號傳給 `resolve`。請將範例的 `3`、`3` 和任務 ID 換成實際值；若遠端版本為 `null`，傳 `0`。也可用 `bin/Famo.app/Contents/MacOS/famo-desktop sync` 執行相同指令。

```sh
db="$HOME/Library/Application Support/Famo/famo.db"
./bin/famo sync status -db "$db"
./bin/famo sync resolve -db "$db" -choice local -local-version 3 -remote-version 3 <task-id>
./bin/famo sync resolve -db "$db" -choice remote -local-version 3 -remote-version 3 <task-id>
```

`status` 的 `rejections` 列出被 Worker 拒絕的任務、HTTP 狀態碼和協定錯誤代碼 `code`。例如 HTTP 413 表示任務過大，HTTP 422 搭配 `limit_exceeded` 表示欄位超過長度上限，搭配 `quota_exceeded` 表示帳號已達配額。在 Mac 編輯該任務並儲存即可送出新版本，其他任務會繼續同步。達到配額時，先刪除不需要的任務，再編輯被拒絕的任務重送。Project 和 Board 被拒絕時，`collections.rejection` 和 `collections.rejection_code` 記錄同樣的資訊。Mac 同步燈號的提示會依代碼說明欄位超過上限、已達配額或其他拒絕原因。

Project 和 Board 共用一個集合版本，讓 Board 的篩選關聯可與 Project 一起更新。即使是修改不同的 Project 或 Board，兩台裝置從同一集合版本送出異動時，仍可能出現衝突。手機會載入最新集合並保留編輯中的表單，確認內容後可重送。Mac 會保留本機和遠端集合，任務仍繼續同步。

也可在 App 的「同步衝突」中處理。用 CLI 時，以 `famo sync status` 讀取 `collections.conflict`。將其中的 `local_token` 和 `remote.version` 傳給 `resolve-collections`。選 `local` 會以所見的遠端版本為基準，送出整份本機集合。選 `remote` 會採用遠端集合。

```sh
./bin/famo sync resolve-collections -db "$db" -choice local -local-token <local_token> -remote-version <remote_version>
./bin/famo sync resolve-collections -db "$db" -choice remote -local-token <local_token> -remote-version <remote_version>
```

升級時先套用 D1 migration `0002_collections.sql` 並部署更新後的 Worker，再更新 Mac。若遠端集合尚未建立，現有 Mac 的 Project 與 Board 會在第一次同步時上傳。若 Mac 和遠端各有不同資料，Mac 會保留兩份集合供選擇。

## 限制、配額與壓縮

欄位上限定義在 [protocol-v1.json](../sync/protocol-v1.json) 的 `limits`，Worker、Mac 同步程序、本機任務 API 和 iOS 用戶端使用同一組數值。長度以 Unicode code point 計算：任務名稱 500、說明 50,000、每個任務最多 100 個連結、每個連結網址 4,096、Project 與 Board 名稱各 80。本機建立或修改任務時就會檢查，因此 Mac 不會產生同步端拒絕的資料。早期版本留下的超長欄位在未變更時仍可編輯其他欄位；同步程序遇到這類任務會在本機標為 HTTP 422 `limit_exceeded`，不會送出。

每個帳號有以下配額，可在 `wrangler.local.jsonc` 的 `vars` 調整，填 `"0"` 表示不限制：

| 變數 | 預設 | 說明 |
| --- | --- | --- |
| `SYNC_MAX_TASKS` | `50000` | 未刪除的任務數 |
| `SYNC_MAX_PROJECTS` | `500` | Project 數 |
| `SYNC_MAX_BOARDS` | `200` | Board 數 |
| `SYNC_MAX_STORED_BYTES` | `268435456` | D1 保存的任務變更總位元組數（256 MiB） |

刪除任務一律接受，讓帳號超過配額時仍能釋放空間。批次寫入以整批計算淨增加的任務數。

同步 API（`push`、`push-batch`、`pull`、`collections`）使用 [Workers Rate Limiting](https://developers.cloudflare.com/workers/runtime-apis/bindings/rate-limit/) binding 限速：`SYNC_ACCOUNT_RATE_LIMITER` 依帳號計數，預設每 60 秒 600 次；`SYNC_IP_RATE_LIMITER` 依用戶端 IP 計數，預設每 60 秒 1,200 次，並在驗證身分前檢查。這個 binding 在各 Cloudflare 據點分別計數，屬於近似限制，不必為每個請求多呼叫一次 Durable Object。超過時回傳 HTTP 429、`Retry-After`（`SYNC_RATE_LIMIT_RETRY_AFTER`，預設 60 秒）和 `{code:"rate_limited"}`。Mac 會在等待期間停止所有同步請求，包括本機寫入和 WebSocket 通知觸發的同步；回應沒有 `Retry-After` 時，從 5 秒起倍增，最多 5 分鐘。iOS 用戶端同樣在 `Retry-After` 期間不送出請求，手動同步也一樣。範本中的 `namespace_id` 在同一個 Cloudflare 帳號內需唯一。移除 binding 即停用該項限制。CI 可用 `FAMO_SYNC_ACCOUNT_RATE_LIMIT`、`FAMO_SYNC_IP_RATE_LIMIT` 調整次數（`0` 表示移除），並用 `FAMO_SYNC_MAX_TASKS` 等 `FAMO_` 前綴變數覆寫上表設定。

`sync_changes` 會定期壓縮。帳號每次寫入成功後，Worker 在背景檢查距上次壓縮是否已超過 `SYNC_COMPACTION_INTERVAL_SECONDS`（預設一天）：

- 已被同一任務較新版本取代的變更，在 `SYNC_CHANGE_RETENTION_DAYS`（預設 30 天）後刪除。之後才拉取的裝置仍會收到任務目前版本，結果一致，只是略過中間版本。
- 已刪除任務的最新版本（tombstone）保留 `SYNC_TOMBSTONE_RETENTION_DAYS`（預設 180 天，且不短於前一項），讓離線裝置仍能收到刪除結果。到期後連同任務紀錄一起清除，帳號的壓縮水位 `compacted_through` 記錄被清除的最高序號。
- Projects 和 Boards 只保留最近 50 個集合版本。

游標低於壓縮水位的裝置可能錯過了已清除的刪除紀錄。`pull` 會回傳 HTTP 410 `{code:"resync_required",horizon}`，裝置需從游標 0 完整重新下載。Mac 會保留待送異動，重設游標後逐頁拉取全部任務，到達最後一頁時，把先前從伺服器收過、但伺服器已不再有的任務移到「最近刪除」。這些任務若仍有待送異動或未解決的衝突，則照常走推送和衝突流程。每次完成重新下載，Mac 會記錄移到「最近刪除」的任務數和完成時間，`famo sync status` 的 `last_resync` 會列出 `moved_to_recently_deleted` 和 `finished_at`，同步紀錄也會寫入一行訊息。數量大於 0 時，Mac 同步燈號的提示會顯示「重新同步時，已將 N 個伺服器上已不存在的任務移到『最近刪除』」，可在 7 天內從「最近刪除」還原。手機網頁收到 410 時同樣從頭下載並替換任務清單。iOS 用戶端的處理與 Mac 相同，數量大於 0 時會在同步設定中顯示同樣的訊息。超過壓縮保留期才重送的舊操作 ID 不再能比對原始回應，會依版本檢查回傳 409。

升級到含這些功能的版本時，先套用 D1 migration `0003_limits.sql`，它會為既有資料建立時間戳和帳號計數，再部署 Worker。手動維護 `wrangler.local.jsonc` 的部署，請從範本合併 `ratelimits` 和新的 `SYNC_*` 變數；未設定的變數使用上表預設值，沒有 `ratelimits` 時不限速。

## 協定 v1

- `POST /api/sync/push` 接收 `operation_id`、`task_id`、`base_version` 和完整 `task`。新任務的 base version 為 0，其餘操作以最後讀到的版本為 base，提交版本為 base + 1。請求上限為 2 MiB，單筆任務文件上限為 1.5 MiB。重送同一個操作 ID 及內容會得到原本的 `{change:{sequence,task}}`。版本衝突回傳 HTTP 409 與 `{current}`，不新增變更或確認紀錄。
- `POST /api/sync/push-batch` 接收 `{operations:[...]}`，一次提交多筆上述操作。批次內的任務 ID 和操作 ID 各自必須唯一。整批成功時，按原請求順序回傳 `{changes:[...]}`，完整重送會取得原本的結果。版本衝突或只有部分操作已有紀錄時，整批回傳 HTTP 409。請求上限為 2,000,000 位元組，單筆任務仍適用 1.5 MiB 上限。 [D1 限制](https://developers.cloudflare.com/d1/platform/limits/)
- `GET /api/sync/pull?after=0` 依序回傳 `{changes,cursor,has_more}`，下一頁從回傳的 cursor 繼續。通常單頁最多 20 筆。網頁首次載入或重整時用 `limit=1000` 批次拉取任務異動，後續的增量同步沿用預設值。API 接受 1 到 1,000 的整數 `limit`，每頁仍最多回傳 4 MiB 的任務內容。Projects 和 Boards 另走 `/collections`。刪除以包含 `deleted_at` 的任務快照傳送，清空欄位代表還原。
- `GET /api/sync/collections` 讀取 `{version,projects,boards}`。用 `POST` 送出 `{operation_id,base_version,projects,boards}` 原子更新集合，衝突回傳 `409 {current}`，重送同一操作會得到原始回應。
- 錯誤回應包含 `error` 說明，協定錯誤另有 `code`：HTTP 422 `limit_exceeded` 附 `field` 與 `limit`；HTTP 422 `quota_exceeded` 附 `quota`（`tasks`、`projects`、`boards`、`stored_bytes`）與 `limit`；HTTP 429 `rate_limited` 附 `Retry-After` 標頭；`pull` 的 HTTP 410 `resync_required` 附 `horizon`。Bearer 模式另有 HTTP 401 `invalid_token`、HTTP 403 `sync_not_allowed`（附 ISO 8601 UTC 的 `until` 或 `null`）和 HTTP 503 `auth_unavailable`（附 `Retry-After`），見[驗證模式](#bearer-模式)。Access 和本機模式拒絕身分時維持 HTTP 403 `{error:"Access denied"}`。欄位檢查在大小檢查之前，請求本體超過上限時仍回傳 413。
- `X-Famo-Sync-Account` 可用來核對伺服器解析的內部帳號。Go、TypeScript 與 Swift（`apple/FamoKit`）的共用案例見 [protocol-v1.json](../sync/protocol-v1.json)，其中 `limits` 是欄位上限，`limit_cases` 是所有用戶端都必須通過的邊界案例，`errors` 列出各錯誤的範例回應，`auth_cases` 列出 bearer 模式下驗證服務的各種回應應對應的 HTTP 結果。
