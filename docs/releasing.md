# macOS 發行與自動更新

本文件說明 Famo Mac App 的建置參數、GitHub Actions 發行流程，以及 Sparkle 自動更新的設定方式。自行建置或另行發行的人，也可以照同樣方式指向自己的更新來源。

## 建置參數

`make desktop` 會呼叫 `scripts/build-macos.sh`。未設定任何參數時，產生 ad-hoc 簽章、不含自動更新的 `bin/Famo.app`。下列環境變數可在建置時調整：

| 變數 | 用途 | 預設 |
| --- | --- | --- |
| `ARCH` | `arm64`、`amd64` 或 `universal` | 目前 Mac 的架構 |
| `FAMO_VERSION` | `CFBundleShortVersionString`，顯示給使用者的版本 | `build/macos/Info.plist` |
| `FAMO_BUILD_NUMBER` | `CFBundleVersion`，Sparkle 用來比較新舊版本 | 有 `FAMO_VERSION` 時與其相同 |
| `FAMO_BUNDLE_ID` | `CFBundleIdentifier`；也決定單一執行個體的識別碼 | `io.github.yoshonabee.famo` |
| `FAMO_UPDATE_FEED_URL` | Sparkle appcast 網址（`SUFeedURL`） | 未設定，不啟用更新 |
| `FAMO_UPDATE_PUBLIC_KEY` | Sparkle EdDSA（Ed25519）公鑰（`SUPublicEDKey`） | 未設定，不啟用更新 |
| `FAMO_CODESIGN_IDENTITY` | `codesign` 身分；非 `-` 時啟用 hardened runtime 與 timestamp | `-`（ad-hoc） |
| `SPARKLE_DIR` | 使用已解開的 Sparkle 發行檔，不另外下載 | 下載固定版本 |

`FAMO_UPDATE_FEED_URL` 與 `FAMO_UPDATE_PUBLIC_KEY` 必須同時設定。設定後，建置腳本會以 `scripts/fetch-sparkle.sh` 下載固定版本的 Sparkle、核對 SHA-256，將 `Sparkle.framework` 放進 `Contents/Frameworks/`，並把兩個值寫入 App 的 `Info.plist`。程式在執行時才載入 Sparkle，因此一般開發建置與 `go test` 不需要這個 framework。

例如建置一個指向自己更新來源的版本：

```sh
FAMO_VERSION=1.2.0 \
FAMO_UPDATE_FEED_URL=https://example.com/famo/appcast.xml \
FAMO_UPDATE_PUBLIC_KEY=<generate_keys -p 印出的公鑰> \
make desktop ARCH=universal
sh scripts/package-macos.sh   # 產生 bin/dist/Famo-1.2.0.zip 與 .dmg
```

## App 內的更新功能

只有同時具備 `SUFeedURL`、`SUPublicEDKey` 與內含的 `Sparkle.framework` 時，App 才會啟用更新：

- App 選單出現「檢查更新…」，由 Sparkle 顯示檢查進度、更新說明與安裝畫面。
- 「設定 → 一般 → 更新」顯示目前版本，可開關「自動檢查更新」，或立即檢查。這個偏好由 Sparkle 存在 App 的 user defaults。
- 啟用更新的建置會在 `Info.plist` 設定 `SUEnableAutomaticChecks`，預設自動檢查，Sparkle 不會另外詢問；使用者可在設定中關閉。

未啟用更新的建置不會顯示選單項目，設定頁會說明此版本未設定自動更新。

Sparkle 只安裝 EdDSA 簽章符合 `SUPublicEDKey` 的更新檔。目前使用 Ed25519。公鑰與更新來源都只存在 `Info.plist`，程式碼沒有寫死，因此可以透過新版 App 更換：用舊私鑰簽署一個內含新公鑰的版本，使用者更新後，後續版本改用新私鑰簽署。

## 發行流程

`.github/workflows/release.yml` 在推送 `v<major>.<minor>.<patch>` 格式的 tag（可加 `-beta.1` 等後綴）時執行：

1. 在 macOS runner 建置 Universal `Famo.app`，版本取自 tag。
2. 有簽章憑證時以 Developer ID 簽署；否則使用 ad-hoc 簽章。
3. 有簽章憑證與 App Store Connect API key 時，公證並 staple App，再公證並 staple dmg。
4. 打包 `Famo-<版本>.zip`（更新用）與 `Famo-<版本>.dmg`（首次安裝用）。
5. 同時有 Sparkle 私鑰與 Developer ID 簽章時，App 啟用自動更新，並產生已簽章的 `appcast.xml`。只有 Sparkle 私鑰時會略過更新並顯示警告。
6. 建立 **草稿** GitHub Release，附上 zip、dmg、`appcast.xml` 與 `SHA256SUMS.txt`。

修改發行流程相關檔案的 pull request 會執行 dry run：不使用任何 secrets，以臨時產生的金鑰跑完整流程，產物上傳為 workflow artifact，不建立 Release。

### 發行步驟

1. 確認 `main` 的 CI 通過。
2. 建立並推送 tag：

   ```sh
   git tag -a v1.2.0 -m "Famo 1.2.0"
   git push origin v1.2.0
   ```

3. 等待「Release」workflow 完成，查看 job summary 確認簽章、公證與更新來源。
4. 檢查草稿 Release 的說明與附件，可下載 dmg 試裝。
5. 發布草稿。預設更新來源是 `https://github.com/<owner>/<repo>/releases/latest/download/appcast.xml`，發布後已安裝的 App 就會從這個網址看到新版。

含 `-` 的 tag 會標成 pre-release。GitHub 的 `latest` 不包含 pre-release，因此預設更新來源不會把 pre-release 推給使用者。

重新執行同一個 tag 的 workflow 時，會覆蓋該 Release 的同名附件。

## Secrets 與 variables

在 GitHub repository 的 Settings → Secrets and variables → Actions 設定。所有項目都是選填；缺少某一組時，對應步驟會略過，workflow 仍會產生 ad-hoc 簽章的產物。

| 名稱 | 類型 | 內容 | 用於 |
| --- | --- | --- | --- |
| `MACOS_CERTIFICATE_P12` | secret | Developer ID Application 憑證與私鑰匯出的 `.p12`，以 base64 編碼 | 簽章 |
| `MACOS_CERTIFICATE_PASSWORD` | secret | `.p12` 的密碼 | 簽章 |
| `MACOS_SIGNING_IDENTITY` | variable | 選填，例如 `Developer ID Application: Name (TEAMID)`；未設定時取 `.p12` 中第一個 Developer ID Application 身分 | 簽章 |
| `APPLE_API_KEY_P8` | secret | App Store Connect API key（`AuthKey_<id>.p8`）的完整內容 | 公證 |
| `APPLE_API_KEY_ID` | secret | 上述 key 的 Key ID | 公證 |
| `APPLE_API_ISSUER_ID` | secret | App Store Connect 的 Issuer ID | 公證 |
| `SPARKLE_ED_PRIVATE_KEY` | secret | `generate_keys -x` 匯出的 Ed25519 私鑰 | 更新與 appcast |
| `SPARKLE_ED_PUBLIC_KEY` | variable | 選填，`generate_keys -p` 印出的公鑰；設定時 workflow 會確認與私鑰相符 | 更新 |
| `UPDATE_FEED_URL` | variable | 選填，自訂 appcast 網址；未設定時使用 GitHub Releases 的 `latest` 網址 | 更新 |

公證與自動更新都需要 Developer ID 簽章，因此只有 `.p12` 也設定時才會執行。沒有 Developer ID 時，Release 只包含 ad-hoc 簽章、不含自動更新的 zip 與 dmg；首次安裝時 Gatekeeper 會擋下未公證的 App，使用者需要在 Finder 按右鍵選「打開」。要求 Developer ID 也確保每個可自動更新的版本都使用同一個 Apple 簽章身分。

### 一次性準備

**Developer ID 憑證**

1. 需要 Apple Developer Program 帳號。在 Xcode → Settings → Accounts → Manage Certificates，或在 developer.apple.com 建立「Developer ID Application」憑證。
2. 在「鑰匙圈存取」中選取該憑證（含私鑰），匯出為 `.p12` 並設定密碼。
3. `base64 -i DeveloperID.p12 | pbcopy`，貼到 `MACOS_CERTIFICATE_P12`；密碼存到 `MACOS_CERTIFICATE_PASSWORD`。之後刪除本機的 `.p12` 匯出檔。

**公證用 API key**

1. 在 App Store Connect → Users and Access → Integrations → App Store Connect API 建立 key，角色選 Developer。
2. 下載 `AuthKey_<id>.p8`（只能下載一次），將檔案內容存到 `APPLE_API_KEY_P8`，Key ID 與 Issuer ID 分別存到 `APPLE_API_KEY_ID`、`APPLE_API_ISSUER_ID`。

**Sparkle 金鑰**

1. 取得 Sparkle 工具：`sh scripts/fetch-sparkle.sh` 會印出解開的目錄，工具位於其中的 `bin/`。
2. 執行 `<目錄>/bin/generate_keys`。私鑰會存進目前使用者的登入鑰匙圈，並印出公鑰。
3. 執行 `<目錄>/bin/generate_keys -x sparkle-private.txt` 匯出私鑰，將內容存到 `SPARKLE_ED_PRIVATE_KEY`，然後刪除匯出檔。
4. 將公鑰（`generate_keys -p`）存到 variable `SPARKLE_ED_PUBLIC_KEY`。
5. 另外安全備份私鑰。遺失私鑰後，已安裝的 App 無法再接受新的更新，使用者只能手動下載安裝。

## 注意事項

- 維持相同的簽章身分。Sparkle 會比對新舊版本的 Apple 簽章；從 Developer ID 版本改成 ad-hoc 等簽章身分變動，可能使更新被拒絕。更換 Developer ID 或 EdDSA 金鑰時，一次只換一個。
- 不要把任何私鑰、`.p12`、`.p8` 或密碼加入版本控制。
- Sparkle 版本固定在 `scripts/fetch-sparkle.sh`；升級時一併更新版本號與 SHA-256。
- 不需要沙盒，因此建置時會移除 Sparkle 的 XPC services。

## 之後可改進

- appcast 目前只列出最新版本，也不產生 delta 更新；每次更新都下載完整 zip。之後可保留歷史 appcast，讓 `generate_appcast` 產生 delta。
- 目前沒有 pre-release 更新頻道。之後可用 Sparkle channel 讓測試者收到 pre-release。

## 本機驗證更新流程

不需要 Apple 憑證也能驗證更新流程。請使用另一個 bundle identifier 與臨時資料目錄，避免影響正在使用的 Famo：

1. 在 repository 以外的臨時目錄產生一組臨時 Ed25519 金鑰，例如 `openssl genpkey -algorithm ed25519`，再取出 32 位元組的私鑰種子與公鑰，以 base64 編碼。`scripts/sparkle-public-key.sh` 可由私鑰算出公鑰。
2. 以 `FAMO_BUNDLE_ID=<測試用 ID>`、`FAMO_UPDATE_FEED_URL=http://127.0.0.1:<port>/appcast.xml` 與臨時公鑰，分別建置 `FAMO_VERSION=0.0.1` 與 `0.0.2`，保留舊版的 App。
3. 對新版執行 `scripts/package-macos.sh`，將 zip 放進一個目錄，執行 `generate_appcast --ed-key-file <私鑰檔> --download-url-prefix http://127.0.0.1:<port>/ <目錄>`，再以 `python3 -m http.server <port>` 提供該目錄。
4. 先讓測試用 App 固定使用臨時資料，這樣 Sparkle 重新開啟 App 後也不會改用預設資料：`defaults write <測試用 ID> FamoDatabasePath <臨時目錄>/famo.db`，以及 `defaults write <測試用 ID> FamoAPIInfoPath <臨時目錄>/agent-api.json`。
5. 開啟舊版，從選單「檢查更新…」確認看到 0.0.2，再選擇安裝並重新開啟。也可執行 `defaults write <測試用 ID> SUAutomaticallyUpdate -bool YES`，讓 Sparkle 在背景下載，結束 App 時安裝。
6. 確認 App 的 `CFBundleShortVersionString` 變成 0.0.2。完成後以 `defaults delete <測試用 ID>` 清除測試設定。
