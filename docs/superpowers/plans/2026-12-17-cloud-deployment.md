# GrowSmart 上雲計畫（含與 research-mcp 的合作方式）

日期：2026-12-17
狀態：草稿，待確認。尚未建立任何雲端資源；程式只完成 0.1。

> **給執行者：** 這是總計畫。每個階段開始前，先依本文件寫出該階段的細部步驟；程式修改一律先寫會失敗的測試。標示 **[使用者]** 的步驟需要帳號、付款或 DNS 權限，由使用者操作或明確同意後才執行。

## 1. 目標

- `growsmarter.cc` 不再依賴家裡的 Mac mini 2014。
- 孩子的資料放在有備份的 Postgres。
- 家長在同一個產品裡，能看成長紀錄、育兒影片，以及學校與安親班地圖。
- 低流量時，正式環境每月固定費用約 US$1–5；開發用公司電腦，不另付費。
- 開發機與正式環境分開：程式推上 GitHub，經使用者確認後自動部署。

**第一版原則：** 少收孩子的資料、不開放 AI 聊天、孩子的資料不用於廣告或商品推薦。

**這次不做：** 家長上傳簡章（LINE/LIFF）、搬移 stock analysis、影片摘要改用雲端 API、新北市地圖。

## 2. 決定：產品整合，程式和資料庫分開

對家長來說是一個產品；對開發來說仍是兩個 repo。

| 面向 | 決定 | 原因 |
|---|---|---|
| 入口 | 整合：GrowSmart 選單加「安親地圖」 | 使用者是同一群家長 |
| repo | 分開 | 語言不同（Go／TypeScript），工作性質也不同（網站／資料蒐集） |
| 資料庫 | 分開 | 一邊是孩子的隱私資料，一邊是可公開、可重建的資料，不應共用權限 |
| 部署 | 分開 | 地圖更新或出錯，不影響成長紀錄 |
| 銜接方式 | `research-mcp` 發布靜態檔，GrowSmart 只放連結 | 不用多養一個 API 或資料庫 |

**各自負責**

| | growsmart | research-mcp |
|---|---|---|
| 資料 | 帳號、孩子、測量、影片分析 | 學校、立案機構、簡章、接送名單、來源證據 |
| 正式資料來源 | Neon Postgres | Mac 上的 `engine.db`（SQLite） |
| 對外提供 | `growsmarter.cc` | `map.growsmarter.cc` 的靜態頁與 JSON |
| 執行位置 | Cloud Run | 資料蒐集留在 Mac；成品放 Cloudflare |

**為什麼地圖可以是靜態檔：** 地圖 API 唯讀、免登入，只支援臺北市 12 區。2026-12-17 實測，中正區約 261 KB（壓縮後 35 KB），大安區約 338 KB（壓縮後 48 KB）。資料最多每兩週更新，所以預先輸出 12 個檔案即可。

**為什麼用子網域，而不是 `growsmarter.cc/map`：** 地圖會顯示第三方資料。放在不同網域，地圖頁若有漏洞，也不能以同源身分讀取孩子的資料。登入 cookie 沒有設定 `Domain`，不會送到子網域，這點必須維持。

**什麼時候才重新考慮合併資料庫：** 需要在 GrowSmart 內依登入者儲存學校或候選機構時。屆時也只在 growsmart 存學校名稱或 `provider_ref`，不搬整個 `engine.db`。

## 3. 架構

```
家長
 ├─ growsmarter.cc      → Cloudflare Worker → Cloud Run（新加坡）→ Neon（新加坡）
 └─ map.growsmarter.cc  → Cloudflare 靜態檔（地圖頁 + 12 區 JSON）

開發機：公司電腦（關機不影響網站）
 └─ Claude Code、agy → push 分支 → GitHub 測試 → 使用者合併 → Cloud Run

Mac（關機不影響網站）
 ├─ video-worker：nlm 摘要 → claude 分類 → 以限權帳號直連 Neon
 └─ research-mcp：蒐集 → engine.db → 輸出並檢查 JSON → 發布到 Cloudflare
```

| 項目 | 設定 |
|---|---|
| Cloud Run | `asia-southeast1`，1 vCPU／512 MB，最少 0、最多 2 個執行個體 |
| Neon | `aws-ap-southeast-1`，Postgres 16；測試用免費版，放正式資料前升級 Launch |
| 連線 | Neon **直連**網址，每個執行個體最多 5 條連線 |
| 密鑰 | Google Secret Manager，固定版本號，不放映像檔或 git |
| 帳號 | 用使用者自己的 Google 帳號建立 GCP 專案和帳單帳戶 |

**為什麼不用 Neon 的連線池網址：** 它採 transaction 模式，不支援 `video-worker` 用來防止重複執行的 session advisory lock；`lib/pq` 的參數查詢也可能受影響。連線數很少，直連就夠。

**對影片設計文件的修改：** `2026-12-16-video-pipeline-design.md` 第 10 節原本規劃本機 worker 經匯入 API 上傳。改為以 `growsmart_video_worker` 直接連 Neon，因為帳號已限權，能少寫並少維護一個 API。

### 開發與部署流程

| 步驟 | 在哪裡做 | 內容 |
|---|---|---|
| 1. 開發 | 開發機 | 用 Claude Code、agy 修改程式，以假資料測試 |
| 2. 推送 | GitHub | 只推功能分支並開 PR，不直接推 `main` |
| 3. 測試 | GitHub Actions | 執行 `go vet ./...`、測試與映像檔建置；不提供任何正式環境憑證 |
| 4. 確認 | 使用者 | 檢查差異後合併 |
| 5. 測試環境 | GitHub Actions → Cloud Run | `main` 更新後自動部署 staging |
| 6. 正式環境 | GitHub Actions → Cloud Run | 使用者在 GitHub 核准後，部署**同一個**已測試的映像檔 |

安親地圖例外：`engine.db` 不在 git，資料仍由 Mac 輸出、檢查差異後發布到 Cloudflare。影片用的 `nlm` 也留在 Mac。

### 開發機

使用公司電腦開發，不另租主機。程式都在 GitHub，日後更換開發機不影響網站。

**開工前提：** 公司已同意在公司電腦開發這個個人專案，且勞動合約沒有讓公司取得程式權利的條款（智慧財產、兼職、設備使用）。最好有書面確認。不允許或不確定時，改用備案。

- [ ] **[使用者]** 確認公司規定與合約，保留同意紀錄。
- [ ] **[使用者]** 安裝 Git、Go 1.25、Docker、Node 20、`gh`、Claude Code、agy。Windows 在 WSL2 中開發。
- [ ] 私人與公司完全分開：自己的 GitHub 帳號、自己的 Claude 訂閱，不用公司的 AI 授權；專案放在獨立資料夾，不和公司程式混用。
- [ ] 使用訂閱登入，不設定 `ANTHROPIC_API_KEY`；usage credits 關閉或設定每月上限。以 `/status` 確認。
- [ ] **不放**正式資料庫連線字串、加密金鑰、`.env`、備份或孩子的資料，只用假資料。
- [ ] 不從公司電腦直接部署；部署只經 GitHub Actions 與使用者核准。
- [ ] 每天 push 工作分支。電腦收回或更換時，撤銷該電腦上的 GitHub token 與登入。
- [ ] 遵守公司上班時間的規定。

**備案（公司不允許時）：**

| 選項 | 規格 | 每月估算 | 說明 |
|---|---|---:|---|
| OVH VPS-3 新加坡，月繳 | 6 核心、12 GB | 約 US$12.3，未稅 | 固定月費，忘記關機不會多收；客服慢、CPU 可能不穩；取消要在後台正式取消 |
| GCP `e2-standard-2` 新加坡 | 2 核心、8 GB | 每月 154 小時約 $19 | 按小時計費，要記得關機 |
| GitHub Codespaces 2 核心 | 2 核心、8 GB | 前 60 小時免費，之後每小時 $0.18 | 閒置 30 分鐘關機，最長 12 小時 |

Oracle 帳號已被終止，不再使用。Mac mini 負責 `twseradar.org` 正式環境，負載已高，不再加跑 growsmart 的容器。使用雲端主機時，只經 Tailscale 連入，不對外開放 22 port，以一般使用者執行 agent，長時間工作放在 `tmux`。

### 部署權限

- 給 agent 的 GitHub token 只限指定的 repo，只能讀寫程式內容與 PR；不給管理、Actions、Workflows 或部署核准權限。修改 workflow 檔由使用者自己推送。
- `main` 啟用分支保護：必須經過 PR、測試必須通過、禁止強制推送。
- GitHub 以 Workload Identity Federation 取得 Google Cloud 短期憑證，不保存服務帳號金鑰。只接受 `jimweng/growsmart` 的 `main` 分支。
- 部署用服務帳號與網站執行用服務帳號分開。部署帳號只能上傳映像檔和更新指定服務，不能讀取密鑰內容。
- `growsmart` 是公開 repo：外部 PR 不得取得密鑰，不使用 `pull_request_target` 執行外部程式碼。不提交 `.env`、金鑰或真實資料。

## 4. 階段 0：上線前的程式修改（growsmart）

以下都能在本機完成，不需要雲端帳號。**0.1 到 0.5 未完成，不得對外開放。**

### 0.1 移除「第一個登入者領走無主孩子資料」（程式已於 2026-12-17 修正）

原本每次登入（包含訪客）都會執行 `ClaimUnownedChildren`，把沒有擁有者的孩子指派給當下的登入者。已移除該函式，並以 `TestLoginDoesNotClaimUnownedChildren` 防止再發生。**仍在執行舊版的服務必須更新後才算修好。**

- [x] 測試：資料庫有一筆無主孩子，訪客登入後看不到，擁有者也維持空白。
- [x] 移除呼叫與函式。
- [ ] 既有的無主資料改在階段 2 搬移時，由使用者確認後手動指定擁有者。

### 0.2 第一版關閉 AI 聊天，改用固定說明

身高體重的百分位和趨勢由程式計算，說明文字預先寫好。這樣孩子的資料不會傳給 AI 公司，也沒有被陌生人濫用而產生的費用。

- [ ] 新增 `AI_CHAT_ENABLED`，預設關閉。關閉時 `/api/ai/ask` 回 404，前端不顯示 AI 分頁。測試：關閉時不會呼叫任何 AI。
- [ ] 依百分位區間與變化趨勢寫固定說明。單次測量不下結論，提醒確認測量方式；明顯變化時建議諮詢兒科醫師。**不做診斷、不推薦保健品。**
- [ ] **[使用者]** 說明文字請兒科醫師或具資格的人審閱，並附依據。
- [ ] 舊的 AI 對話不搬到雲端；刪除前由使用者決定是否保留備份。

日後若要重新開放 AI，必須另外徵求同意、不傳姓名與生日，並設定個人與全站的每日上限。

### 0.3 登入與對外安全

- [ ] OAuth 簽章改讀 `OAUTH_STATE_SECRET`（至少 32 bytes）。正式環境缺少時拒絕啟動；本機可隨機產生。測試：用相同密鑰的兩個程序能互相驗證。
- [ ] 登入憑證在資料庫只存 SHA-256 雜湊值，不存原文。上線時全部重新登入。
- [ ] `BASE_URL` 為 `https://` 時，`gs_session` 加上 `Secure`，登出清除 cookie 時同步處理；不設定 `Domain`。
- [ ] 500 錯誤只回固定訊息，細節寫入 log。目前有 26 處直接使用 `err.Error()`，逐一檢查。
- [ ] 新增 `ORIGIN_KEY`：有設定時，只接受 Worker 帶來的正確標頭，避免繞過 Cloudflare 直連 Cloud Run。`/healthz` 除外。

### 0.4 孩子個資保護

順序是：少收、隔開、加密、刪除。

**少收**
- [ ] 孩子名稱欄改為「暱稱」，提示不要填真實全名。
- [ ] 生日改為只收出生年月，以當月 15 日計算月齡，誤差約半個月。未滿一歲的百分位標示為約略值。
- [ ] 既有完整生日在搬移時只保留年月；轉換前先備份並由使用者確認。
- [ ] 不保存登入服務提供的大頭照；Email 只在確有用途時保存。
- [ ] 視力紀錄預設關閉。驗光結果可能屬於健康檢查個資，法律確認和單獨的書面（可用電子方式）同意完成前，不對外開放。
- [ ] 訪客資料只存在瀏覽器，不建立雲端帳號。登入並同意同步後才上傳，同時說明清除瀏覽器資料會遺失紀錄。

**隔開**
- [ ] 維持程式的擁有者檢查，並在孩子相關資料表加上 Postgres Row Level Security。每次交易設定目前使用者，未設定時預設看不到任何資料。
- [ ] 網站使用以 SQL 建立的 `growsmart_app`，不能有 `BYPASSRLS`，也不能是資料表擁有者。
- [ ] 測試：A 帳號對 B 的孩子、測量、視力紀錄做讀取、修改、刪除，全部失敗；故意略過程式檢查時，資料庫仍會擋下。
- [ ] 帳號合併、登入和刪除帳號是跨使用者操作，逐一定義最小權限並測試。

**加密**
- [ ] 暱稱、出生年月、視力紀錄在程式內以 AES-256-GCM 加密後再存入資料庫。每筆使用不同 nonce，綁定紀錄 ID，並記錄金鑰版本。
- [ ] 金鑰放在 Secret Manager，另存一份離線備份。**金鑰遺失，資料就無法復原**，所以要實際演練還原。
- [ ] 金鑰不與資料庫備份放在一起。log 不得出現孩子資料、連線字串或登入憑證。

**刪除與應變**
- [ ] 家長可以自行匯出全部資料、刪除單一孩子、刪除帳號。
- [ ] 24 個月未使用，先通知，30 天後刪除。沒有 Email 的帳號在登入畫面事先說明。
- [ ] 設定異常警示：短時間大量讀取、登入錯誤、權限錯誤、資料庫流量突增。
- [ ] 寫外洩應變步驟：停用服務、撤銷登入與金鑰、保存紀錄、評估範圍、通知家長與主管機關。公開前演練一次。
- [ ] **[使用者]** Google、Neon、Cloudflare、GitHub 帳號使用 passkey 或雙重驗證，並保存復原碼。

**隱私權政策與同意**
- [ ] 說明收集項目、用途、保存期限、刪除方式，以及資料放在新加坡，並使用 Google Cloud、Neon、Cloudflare。
- [ ] 建立孩子資料前，由家長或法定代理人確認並同意；保留同意版本和時間。
- [ ] 孩子的資料不出售、不分享給廣告商，也不依百分位、體重、視力推銷商品。有孩子資料的頁面不放第三方廣告或追蹤碼。
- [ ] **[使用者]** 公開前請熟悉台灣個資法的人確認，特別是視力紀錄、同意方式和通報義務。個資法 2025 年修正條文的施行日期，上線前再查一次。

### 0.5 雲端執行

- [ ] 新增 `cmd/migrate`。正式網站啟動時不執行 migration，避免拖慢冷啟動或同時執行；本機維持自動執行。
- [ ] 資料庫連線池：最多 5 條、閒置 2 條，並設定閒置回收時間。測試休眠後的第一次查詢。
- [ ] `lib/pq` 1.10.9 的原始碼裡沒有 `channel_binding`。使用 Neon 連線字串時移除該參數，並改用 `sslmode=verify-full`。
- [ ] 新增 `/healthz`，只檢查程序，不查資料庫，以免一直喚醒 Neon。
- [ ] 收到 `SIGTERM` 時停止接受新請求，在 10 秒內結束。
- [ ] 新增 `.dockerignore` 與 `.gcloudignore`，排除 `.env`、`.git`、本機執行檔。
- [ ] `alpine:3.19` 更新到仍受支援的版本。

**完成標準：** `make test`、`go vet ./...` 通過；跨帳號存取測試全部被擋下；訪客操作後，資料庫沒有新增資料；映像檔內找不到 `.env`。

## 5. 階段 1：建立測試環境

- [ ] 將 `feat/ai-advisor` 與階段 0 的修改合併到 `main`。
- [ ] **[使用者]** 建立 GCP 專案、帳單帳戶和 Neon 專案。
- [ ] **[使用者]** 設定 GCP 預算通知：$5、$10、$20。通知**不會**自動停止服務，因此仍要限制執行個體數。
- [ ] Neon 設定最大運算規格與閒置休眠；建立測試 branch，只放假資料。
- [ ] 建立三個資料庫角色，後兩個以 SQL 建立，避免自動取得 `neon_superuser`：
  - 擁有者：只供 migration、備份
  - `growsmart_app`：網站使用，只能讀寫資料，不能改表
  - `growsmart_video_worker`：沿用 `scripts/video-worker-role.sql`，不能讀取 `children`
- [ ] 建立 Cloud Run 測試服務，使用專屬服務帳號，只授權讀取需要的密鑰。
- [ ] 設定第 3 節「部署權限」列出的分支保護、GitHub token 與 Workload Identity Federation。**[使用者]** 核准權限設定。
- [ ] 新增 `.github/workflows/ci.yml`：PR 時執行 `go vet`、測試（使用暫時的 Postgres 16）與映像檔建置。
- [ ] 新增 `.github/workflows/deploy.yml`：
  - `main` 更新後建置 `linux/amd64` 映像檔，以 commit SHA 標記，上傳 Artifact Registry。**不從開發機直接上傳正式映像檔。**
  - 以 Cloud Run Job 執行 `cmd/migrate`，成功才部署 staging；GitHub 不接觸資料庫密碼。
  - 正式環境使用 GitHub Environment，由使用者核准後才執行正式 migration 與部署。
  - 同一環境一次只執行一個部署。先部署不接流量的新版本，檢查 `/healthz` 後才切換。
- [ ] migration 必須與前一版程式相容：先新增欄位，確認新版穩定後，再於之後的版本刪除舊欄位。
- [ ] Artifact Registry 只保留最近 5 個映像檔，避免儲存費用累積。
- [ ] 以 `staging.growsmarter.cc` 部署 Worker：

```js
export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    const publicHost = url.host;
    url.protocol = "https:";
    url.host = env.ORIGIN_HOST; // Cloud Run 的 run.app 主機名稱
    const upstream = new Request(url, request);
    upstream.headers.set("X-Origin-Key", env.ORIGIN_KEY);
    upstream.headers.set("X-Forwarded-Host", publicHost);
    // OAuth 的轉址和 Set-Cookie 必須原樣交給瀏覽器，不能由 Worker 跟隨。
    return fetch(upstream, { redirect: "manual" });
  },
};
```

- [ ] **[使用者]** 在 Google、Facebook、LINE 後台加入測試環境的 callback 網址。

**完成標準**

| 測試 | 通過條件 |
|---|---|
| 訪客本機紀錄登入後同步 | 只同步一次，且只進入自己的帳號 |
| Google、Facebook、LINE 登入與綁定 | 全部成功，cookie 有 `Secure` |
| 手機 LINE 內建瀏覽器登入 | 成功 |
| 登入途中換成另一個執行個體 | 仍能完成 |
| 直接開啟 `run.app` 網址 | 被拒絕 |
| 閒置 10 分鐘後第一次開啟 | 能成功載入，並記錄秒數 |
| 以 `growsmart_video_worker` 讀取 `children` | 權限不足 |
| 呼叫 `/api/ai/ask` | 404 |
| 以 agent 的 token 直接推 `main` | 被拒絕 |
| 測試失敗或 migration 失敗 | 不會部署，原版本繼續服務 |
| 切回 Cloud Run 前一版 | 5 分鐘內完成，網站正常 |
| 開發機關機 | staging 仍可使用 |
| 以 `growsmart_app` 讀取，但未設定使用者 | 看不到任何孩子資料 |
| 查看資料庫原始內容 | 暱稱、出生年月、視力皆為密文 |

## 6. 階段 2：搬移資料與正式切換

- [ ] **[使用者]** Neon 升級 Launch，確認還原期限設為 7 天。
- [ ] 啟動 Mac 的 `growsmart-db`，先用 `pg_dump` 備份到 Mac 以外的位置，並試還原一次。**不刪除、不重建原有 volume。**
- [ ] 列出無主孩子的筆數，由使用者確認屬於哪個帳號；不能確認的先不匯入。
- [ ] 先在 Neon 的 branch 演練還原與 migration，再對正式資料庫執行。
- [ ] 核對每張表的筆數，並抽查孩子與測量紀錄。`sessions` 和 AI 對話不搬，所有人重新登入。
- [ ] 經 GitHub 核准後部署正式 Cloud Run 服務，以 `run.app` 網址加 `ORIGIN_KEY` 先檢查。
- [ ] **[使用者同意後]** 將 Worker route 設為 `growsmarter.cc/*`。現有 Tunnel 的 DNS 紀錄保留。
- [ ] 實測三種登入、新增測量、匯出、刪除、影片頁。
- [ ] 每週以 `pg_dump` 加密備份到 Neon 以外，保留 8 份（約兩個月，隱私權政策要寫明）；每季試還原一次。

**復原方式：** 切換後若在開放使用前發現問題，移除 Worker route 就會回到原本的 Tunnel。因為 `growsmart-app` 目前停止，切換前要先確認它能啟動。**一旦有人在新站寫入資料，就不能直接切回 Mac，必須先匯出新增資料**；此時優先回復 Cloud Run 前一版。

觀察兩週後，再決定是否從 Tunnel 移除 `growsmarter.cc`。同一個 Tunnel 還服務 `twseradar.org`，**不能停用整個 Tunnel**。

## 7. 階段 3：發布安親地圖（research-mcp）

可在階段 0 之後獨立進行，不必等階段 2。

### 3.1 資料約定

```
/data/v1/manifest.json
/data/v1/districts/<行政區>.json
```

- 行政區檔案的內容與 `contracts/map-api.md` 的 `GET /api/map` 回應相同。
- `manifest.json`：`schema_version`、`generated_at`、各區檔名、筆數與 SHA-256。
- 只新增欄位時維持 `v1`；刪除或改變欄位意義時改用 `v2`。

### 3.2 工作

- [ ] 新增 `npm run map:export`：呼叫現有的 `districtMap()`，輸出 12 區到暫存目錄，完整通過檢查後才取代上一版。不發出任何網路請求。
- [ ] 輸出檢查：12 區齊全、JSON 可解析、學校與機構數大於 0；機構數比上一版少 10% 以上就中止，等待人工確認。
- [ ] 檢查內容只有公開資料：不含本機路徑、上傳資料、個人手機號碼或待審核項目。
- [ ] 前端增加靜態模式，地圖改讀上述 JSON；本機開發仍可使用 API。依現有分工，`web/` 修改交給 `agy`。
- [ ] 公開版只部署地圖頁，不部署 `review`、`upload` 和示範課程頁。
- [ ] 從 Cloudflare 部署靜態檔到 `map.growsmarter.cc`，同時保留上一版供回復。
- [ ] 頁面顯示資料日期、Overture 來源標示，以及「沒有紀錄不代表沒有服務」。
- [ ] **公開前確認國土測繪中心 EMAP 底圖的使用條件**，這是 `TODO.md` 的未完成項目。無法確認時，改用條件明確的底圖。
- [ ] 提供資料錯誤回報方式。

### 3.3 更新流程

`scan:feeds` → 人工整理簡章 → `map:export` → 預覽差異 → 發布。先手動發布，穩定後再考慮自動化。

### 3.4 GrowSmart 入口

- [ ] 選單新增「安親地圖」，以新分頁開啟 `map.growsmarter.cc`。
- [ ] 連結不附孩子姓名、年齡、生日或帳號代碼。
- [ ] 之後再評估：孩子接近小一年齡時，在首頁提示查看學區資訊。年齡判斷只在 GrowSmart 內進行，不傳給地圖。

**完成標準：** Mac 關機時，12 區地圖仍能開啟；JSON 與本機 API 的內容一致，`generated_at` 除外；GrowSmart 故障不影響地圖，反之亦然。

## 8. 階段 4：影片 pipeline 連到雲端

- [ ] 先完成影片計畫的 Task 7 試跑，結果只寫入測試資料庫。**未通過品質標準，不寫入正式環境。**
- [ ] 在 Mac 的 Keychain 保存 worker 的 Neon 連線字串，不寫入 repo 或排程檔。
- [ ] 以 `video-worker run --limit 1` 寫入測試 branch，確認 lock、重試與審核。
- [ ] 改連正式資料庫，每週執行一次。公開前仍由人工核准。
- [ ] 登入過期時通知使用者，不影響網站。

若 `nlm` 經常失效，再以實際失敗率決定是否改用 Gemini API。

## 9. 階段 5：育兒問題找影片

AI 不回答育兒問題，只幫家長找到已審核的影片。

**第一步：不用 AI**
- [ ] 依年齡階段推薦 2–3 支影片，加上主題按鈕與關鍵字搜尋。
- [ ] 顯示重點摘要、講者、醫療警語與原片連結。
- [ ] 找不到時直接說明「目前沒有適合的內容」。只記錄主題與是否找到，不記錄搜尋原文。

**第二步：自由提問（第一步有足夠影片和使用者後再決定）**

```
提問 → 緊急或疑似生病 → 就醫／119 固定提示，不推影片
     → 身高體重       → 程式計算 + 固定說明
     → 其他           → 分類主題、年齡階段 → 標籤與摘要排序 → 最多 3 支
     → 信心不足或沒有 → 直接說沒有
```

- [ ] 使用 `claude-haiku-5-5` 與影片 pipeline 相同的主題代碼，最多兩個主題。只傳問題和年齡階段，不傳帳號、孩子或測量資料。
- [ ] 送出前提醒不要填寫姓名、病歷等資料，並說明問題會傳給 Anthropic；問題原文預設不保存。
- [ ] 緊急問題由關鍵字規則和模型各自判斷，任一成立就顯示就醫提示。
- [ ] 必須登入；每人每日 20 次，全站 200 次。先扣次數再呼叫，超過時回 429。
- [ ] 以 50 題常見問題驗收：前 3 支至少 1 支切題達 80%；緊急問題漏判 0；回傳的影片全部存在且已核准。

公開營運前，確認影片摘要的使用方式取得頻道同意。

## 10. 之後再做：家長上傳

- 放在 **growsmart**，因為它管理帳號、同意與刪除。沿用 `research-mcp/contracts/upload-api.md` 的檔案檢查、去除 EXIF、撤回即刪除等規則。
- 紀錄存 Neon，照片存私人物件儲存空間，不存 Cloud Run。
- `research-mcp` 以限權帳號取得待處理檔案，只回寫處理狀態，不能讀取孩子資料。
- 先決定照片保存期限與 LINE channel，再寫設計。`uploads.db` 在此時才搬到 Postgres。

## 11. 費用

| 項目 | 每月估算 | 說明 |
|---|---|---|
| Cloud Run | 約 $0 | 低流量預期在免費額度內 |
| Neon Launch | $1–5 | 依運算時間和容量；若整天不休眠，約 $20 |
| GitHub Actions | 約 $0 | 公開 repo 使用標準執行環境免費 |
| Artifact Registry | 約 $0 | 只保留最近 5 個映像檔；超過免費容量才計費 |
| Cloudflare | $0 | Worker 免費版每日 100,000 次；靜態檔請求不另計 |
| Claude API | $0 | 第一版不使用；影片分類在 Mac 執行。開放自由提問後再估算 |

**正式環境合計約 US$1–5。** 開發用公司電腦，不另付費；備案 OVH 約 $12.3／月。Claude Code 與 agy 共用現有訂閱額度。

Cloud Run 超過免費額度會開始收費，不會自動停止。不含稅、網域續約與異地備份空間。上線一個月後以實際帳單修正。

## 12. 主要風險

| 風險 | 處理 |
|---|---|
| 孩子資料被陌生人取得 | 階段 0.1、0.4 的少收、RLS、欄位加密，以及上線前重跑權限測試 |
| 加密金鑰遺失或外洩 | 離線備份、限制存取、金鑰版本與更換演練 |
| 管理帳號被盜 | passkey 或雙重驗證、限權服務帳號、異常警示 |
| agent 誤改或部署錯誤程式 | 只能推分支、測試必過、使用者核准、保留前一版 |
| 開發機被入侵或被收回 | 不放正式資料與金鑰；工作每天推到 GitHub；收回時撤銷 token |
| 公司主張程式權利 | 開工前確認合約與公司同意；帳號、資料夾與公司工作分開 |
| 影片太少或找錯內容 | 先用按鈕和搜尋，記錄缺少的主題；不用 AI 補答案 |
| Neon 休眠造成首次開啟較慢 | 測試環境先量測；無法接受時才關閉休眠 |
| 地圖資料過期或比對錯誤 | 顯示日期和來源、保留證據連結、提供回報 |
| Mac 故障 | 網站不受影響；`engine.db` 每日備份要改存到 Mac 以外 |
| 單一供應商出問題 | 標準 Docker 與 Postgres，加上異地備份，可搬到其他平台 |

## 13. 執行順序與開放條件

1. 階段 0：上線前修改，在公司電腦進行
2. 階段 3：發布地圖，風險最低，可以先熟悉 Cloudflare 部署
3. 階段 1：測試環境
4. 階段 2：搬移與切換
5. 階段 4：影片 pipeline
6. 階段 5：影片推薦；自由提問另行決定

| 開放範圍 | 條件 |
|---|---|
| 只給自己家使用 | 階段 0、1、2 完成 |
| 小範圍邀請 | 匯出、刪除、警示與還原演練完成；隱私權政策定稿 |
| 公開 | 法律確認、外洩演練、跨帳號安全測試通過；影片與地圖底圖授權確認 |

## 14. 參考

- [Neon 連線池限制](https://neon.com/docs/connect/connection-pooling)、[Neon 角色](https://neon.com/docs/manage/roles)、[Neon 價格](https://neon.com/pricing)
- [Cloud Run 密鑰](https://docs.cloud.google.com/run/docs/configuring/services/secrets)、[容器關閉行為](https://docs.cloud.google.com/run/docs/reference/container-contract)、[Cloud Run 價格](https://cloud.google.com/run/pricing)
- [Cloudflare Workers 價格](https://developers.cloudflare.com/workers/platform/pricing/)、[靜態檔計費](https://developers.cloudflare.com/workers/static-assets/billing-and-limitations/)
- [個人資料保護法](https://law.moj.gov.tw/LawClass/LawAll.aspx?PCode=I0050021)、[施行細則](https://law.moj.gov.tw/LawClass/LawAll.aspx?PCode=I0050022)、[OWASP 多租戶安全](https://cheatsheetseries.owasp.org/cheatsheets/Multi_Tenant_Security_Cheat_Sheet.html)
- [OVHcloud VPS](https://www.ovhcloud.com/asia/vps/)、[Codespaces 計費](https://docs.github.com/en/billing/concepts/product-billing/github-codespaces)、[GCP VM 第三方價格](https://gcloud-compute.com/e2-standard-2.html)
- [Claude Code 登入方式](https://code.claude.com/docs/en/authentication)、[Claude Code 費用管理](https://code.claude.com/docs/en/costs)、[agy 安裝與登入](https://antigravity.google/docs/cli/install)
