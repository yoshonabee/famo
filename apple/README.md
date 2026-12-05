# Famo iOS App

原生 SwiftUI App，資料存在裝置上的 SQLite（GRDB），離線時可照常新增和完成任務，連上同步 Worker 後在背景送出待送佇列並拉取遠端異動。目前是開發中的基礎版本：今日清單（含收合的先前未完成與未指定日期）、快速新增、完成／取消完成、滑動操作、任務詳情（備註、日期、Project）、Projects 列表，以及同步設定。

## 結構

```text
apple/
  project.yml              XcodeGen 專案定義（產生 Famo.xcodeproj，不提交）
  Config/Base.xcconfig     Bundle ID 與簽章設定，唯一需要改 Bundle ID 的地方
  App/                     App 進入點、資產與 String Catalog（Localizable.xcstrings）
  FamoKit/                 Swift package
    Sources/FamoKit/       資料模型、GRDB schema 與 migration、repository、同步 client
    Sources/FamoUI/        SwiftUI 畫面與產生的 L10n 存取器
    Tests/FamoKitTests/    單元測試、共用協定案例、可選的本機 Worker 測試
  scripts/generate-strings.mjs  從 web/src/lib/messages.ts 產生字串
```

FamoKit 對應 `internal/tasks` 與 `internal/syncclient`：任務以 JSON 文件保存，欄位與 Go 版相同；每次寫入都要帶上讀到的版本號，版本不符時回報衝突。待送佇列由 SQLite trigger 在同一個交易中寫入 `sync_outbox`，所以 App 結束或當機也不會遺失異動。同步規則見 [docs/sync.md](../docs/sync.md)。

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

啟動參數加上 `-FamoDemoData` 會使用記憶體中的示範資料，不寫入模擬器的資料庫。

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
- 離線佇列在重開資料庫後仍保留、遺失回應時以相同操作 ID 重送、HTTP 429 依 `Retry-After` 暫停、批次送出、分頁拉取、拒絕單筆任務不阻擋其他任務，以及 Project 與 Board 集合的同步與衝突。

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

腳本會產生 `App/Localizable.xcstrings`（英文與繁體中文）和 `FamoKit/Sources/FamoUI/L10n.generated.swift`。`{1}`、`{2}` 轉成 `%1$@`、`%2$@`。`make test` 與 CI 會執行 `--check`，產生的檔案與 messages 不一致時失敗。程式中以 `L10n.today` 這類存取器使用字串，使用不存在的 key 會在編譯時失敗。

## 為什麼用 XcodeGen

`project.yml` 只有幾十行，review 時看得懂，也不會出現 `project.pbxproj` 的合併衝突。Tuist 也能做到，但需要另一套工具鏈與 Swift manifest；目前只有一個 App target，XcodeGen 已足夠。共用邏輯放在 Swift package，所以不需 Xcode 也能用 `swift build`／`swift test` 編譯與測試。

## CI

`.github/workflows/apple.yml` 在 `apple/**`、`sync/protocol-v1.json` 或 `web/src/lib/messages.ts` 變更時於 macOS runner 執行：FamoKit 測試、字串檢查、產生 Xcode 專案、不簽章的模擬器建置，並把示範資料的模擬器截圖上傳為 artifact。
