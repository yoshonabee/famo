# Famo iOS App

原生 SwiftUI App，資料存在裝置上的 SQLite（GRDB），離線時可照常新增和完成任務，連上同步 Worker 後在背景送出待送佇列並拉取遠端異動。目前是開發中的版本，分頁包含：

- 今日：今日清單（含收合的先前未完成與未指定日期）、快速新增、完成／取消完成、滑動操作，以及任務詳情（備註、日期、Project）。
- Boards：新增、改名、編輯圖示與顯示的 Project、刪除，點進去是該 Board 的今日清單。
- Projects：新增與編輯名稱和顏色、拖曳排序、刪除，點進去是該 Project 的任務。
- 搜尋：依標題與備註搜尋全部任務，結果依逾期、未完成、已完成分組。
- 設定：同步設定、同步衝突、統計（各狀態數量、最近 7 天完成數、各 Project 任務數，使用 Swift Charts），以及最近刪除（可復原並顯示剩餘天數）。

今日、Board 與 Project 清單都可以按「選取」多選任務，批次指定 Project、排到今天、完成或刪除；批次操作在同一個交易中進行，任一任務版本不符時全部不儲存。完成任務時有觸覺回饋。所有列都有 VoiceOver 標籤，文字跟隨動態字級。

## 結構

```text
apple/
  project.yml              XcodeGen 專案定義（產生 Famo.xcodeproj，不提交）
  Config/Base.xcconfig     Bundle ID 與簽章設定，唯一需要改 Bundle ID 的地方
  App/                     App 進入點、資產與 String Catalog（Localizable.xcstrings）
  FamoKit/                 Swift package
    Sources/FamoKit/       資料模型、GRDB schema 與 migration、repository、同步 client
    Sources/FamoModel/     畫面狀態（AppModel）、示範資料與產生的 L10n 存取器，不依賴 SwiftUI
    Sources/FamoUI/        SwiftUI 畫面
    Tests/FamoKitTests/    單元測試、共用協定案例、可選的本機 Worker 測試
  scripts/generate-strings.mjs  從 web/src/lib/messages.ts 產生字串
```

FamoKit 對應 `internal/tasks` 與 `internal/syncclient`：任務以 JSON 文件保存，欄位與 Go 版相同；每次寫入都要帶上讀到的版本號，版本不符時回報衝突。待送佇列由 SQLite trigger 在同一個交易中寫入 `sync_outbox`，所以 App 結束或當機也不會遺失異動。同步規則見 [docs/sync.md](../docs/sync.md)。

## 同步衝突

衝突畫面列出每個衝突任務，並排顯示這台裝置與伺服器的差異。可以保留我的版本、採用另一台裝置的版本，或逐欄選擇後儲存合併結果；也可以一次全部保留同一邊（同時處理 Project 與 Board 的衝突）。文字與選項和 Mac、網頁版的衝突對話框相同。

解決規則移植自 Go 的 `Store.ResolveTaskConflict`（`internal/tasks/sync_resolve.go`），由 `FamoStore.resolveTaskConflict` 實作：

- 保留自己的版本：以檢視過的遠端版本為基準重新排入待送佇列。採用遠端版本：直接寫入遠端快照；伺服器沒有這個任務時從這台裝置移除。
- 逐欄合併：可選欄位為標題（`title`）、備註（`description`）、日期（`scheduled_date`）、Project（`project_id`）、完成（`completed_at`，比較是否完成以及完成的時間點）與連結（整個 `links` 清單）。沒有選擇的欄位保留本機的值。合併結果當作本機修改儲存（本機版本號加一），再以檢視過的遠端版本為基準送出，所以遠端再次修改時仍會產生新的衝突。
- 合併結果的內容和某一邊完全相同時，改走保留該版本的路徑。
- 任一邊刪除了任務，或伺服器沒有這個任務時，只能保留整個版本，合併會回報 `FamoError.invalid`。衝突不存在時回報 `FamoError.notFound`，檢視後衝突有變動時回報 `FamoError.conflict`。

## 需求

- macOS 與 Xcode 16 以上（含 iOS 17 以上的模擬器）
- [XcodeGen](https://github.com/yonaskolb/XcodeGen)：`brew install xcodegen`
- Node.js 24（只有修改字串時需要）

## 在模擬器執行

```sh
cd apple
xcodegen generate
open Famo.xcodeproj
```

在 Xcode 選擇 `Famo` scheme 與任一 iPhone 模擬器，按 ⌘R。模擬器不需要 Apple Developer 帳號或簽章。

命令列建置：

```sh
xcodebuild build -project apple/Famo.xcodeproj -scheme Famo \
  -destination 'generic/platform=iOS Simulator' CODE_SIGNING_ALLOWED=NO
```

啟動參數加上 `-FamoDemoData` 會使用記憶體中的示範資料（包含 Boards、最近刪除的任務與一個同步衝突），不寫入模擬器的資料庫。再加上 `-FamoScreen <名稱>` 可直接開啟某個畫面，名稱見 `RootView.swift` 的 `LaunchScreen`，例如 `board`、`statistics`、`conflict`。

## 在自己的 iPhone 執行（免費 Apple ID）

1. 在 Xcode「Settings → Accounts」加入你的 Apple ID，記下 Personal Team 的 Team ID。
2. 複製 `Config/Local.xcconfig.example` 為 `Config/Local.xcconfig`（不會提交），填入 `DEVELOPMENT_TEAM`，並把 `FAMO_BUNDLE_ID` 改成沒人用過的值，例如 `com.example.yourname.famo`。
3. 重新執行 `xcodegen generate`，用 USB 連接 iPhone，在 Xcode 選擇該裝置後執行。
4. 第一次安裝後，在 iPhone 開啟「設定 → 一般 → VPN 與裝置管理」信任你的開發者憑證；iOS 16 以上也要在「設定 → 隱私權與安全性」開啟「開發者模式」。

免費帳號簽出的 App 約 7 天後失效，重新從 Xcode 執行即可續期。

## 同步設定

在 App 的「設定」分頁填寫同步網址與帳號，格式與 Mac 的 `famo-sync.json` 相同。

- 已部署的 Worker：填入 Cloudflare Access service token 的 Client ID 與 Client Secret，憑證存在這台裝置的鑰匙圈。
- 本機開發：網址使用 `http://127.0.0.1:<port>` 時，改為填寫 Worker 的 `LOCAL_SYNC_TOKEN`。模擬器可直接連到 Mac 上的 `wrangler dev`（啟動方式見 [docs/sync.md](../docs/sync.md#本機驗證)）。

同步 client 透過 `SyncAuthorizer` 協定加入憑證，目前提供 Access service token 與 bearer token 兩種實作。

## 測試

```sh
swift test --package-path apple/FamoKit
```

測試直接讀取 `sync/protocol-v1.json`，與 Go 和 Worker 測試使用同一份共用案例，不另外複製 fixture。內容包含：

- 每筆操作與變更都能用 Swift 型別往返序列化。
- 本機新增、完成、刪除會產生與 fixture 相同的操作，最後的變更紀錄與 fixture 一致。
- 舊版本的修改會與遠端完成及刪除衝突，解決後採用遠端的刪除紀錄。
- 衝突的逐欄解決：差異欄位、合併後以遠端版本為基準送出並同步到另一台裝置、過期的檢視被拒絕、全部解決。
- 搜尋分組、Board 篩選、統計與網頁版一致、最近刪除的剩餘天數、批次操作全有或全無，以及 `AppModel` 的批次、Board、Project 排序、復原與觸覺回饋。
- 離線佇列在重開資料庫後仍保留、遺失回應時以相同操作 ID 重送、HTTP 429 依 `Retry-After` 暫停、批次送出、分頁拉取、拒絕單筆任務不阻擋其他任務，以及 Project 與 Board 集合的同步與衝突。
- `limits` 與 `limit_cases` 的欄位上限套用到本機寫入；超過上限的舊任務在本機標為 `limit_exceeded` 而不送出；`errors` 中各錯誤回應的處理：保留拒絕代碼、429 暫停，以及 410 `resync_required` 時從頭重新下載，並把伺服器已不存在的任務移到最近刪除。

也可以對本機 Worker 跑雙裝置整合測試。從 `sync/` 依 [docs/sync.md](../docs/sync.md#本機驗證) 啟動 `wrangler dev` 後：

```sh
FAMO_SYNC_TEST_URL=http://127.0.0.1:8789 FAMO_SYNC_TEST_TOKEN=<test-token> \
  swift test --package-path apple/FamoKit
```

此測試只接受 loopback 網址。

## 字串

`web/src/lib/messages.ts` 是唯一的字串來源。修改後執行：

```sh
node apple/scripts/generate-strings.mjs
```

腳本會產生 `App/Localizable.xcstrings`（英文與繁體中文）和 `FamoKit/Sources/FamoModel/L10n.generated.swift`。`{1}`、`{2}` 轉成 `%1$@`、`%2$@`。`make test` 與 CI 會執行 `--check`，產生的檔案與 messages 不一致時失敗。程式中以 `L10n.today` 這類存取器使用字串，使用不存在的 key 會在編譯時失敗。

## 為什麼用 XcodeGen

`project.yml` 只有幾十行，review 時看得懂，也不會出現 `project.pbxproj` 的合併衝突。Tuist 也能做到，但需要另一套工具鏈與 Swift manifest；目前只有一個 App target，XcodeGen 已足夠。共用邏輯放在 Swift package，所以不需 Xcode 也能用 `swift build`／`swift test` 編譯與測試。

## CI

`.github/workflows/apple.yml` 在 `apple/**`、`sync/protocol-v1.json` 或 `web/src/lib/messages.ts` 變更時於 macOS runner 執行：FamoKit 測試、字串檢查、產生 Xcode 專案、不簽章的模擬器建置，並把示範資料下每個畫面的模擬器截圖（英文、繁體中文，以及最大動態字級）上傳為 `ios-simulator-screenshots` artifact。
