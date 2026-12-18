# 開發機交接

更新日期：2026-12-18。開發機是使用者的公司電腦。開始工作時，先讀這份文件，再讀上雲計畫。

## 先讀

1. [上雲計畫](superpowers/plans/2026-12-17-cloud-deployment.md)：架構、階段 0–5、部署流程
2. [商業計畫](growsmart_business_plan.md)：客群、漏斗、變現、90 天驗證
3. [影片設計](superpowers/specs/2026-12-16-video-pipeline-design.md)與[影片計畫](superpowers/plans/2026-12-16-video-pipeline.md)

## 已經決定

- 成長追蹤為主，影片為輔；Postgres 是唯一正式資料來源。
- 正式環境：Cloud Run 新加坡 + Neon 新加坡；地圖用 Cloudflare 靜態檔。
- `growsmart` 與 `research-mcp` 分開 repo、分開資料庫。
- 第一版不開放 AI 聊天，百分位用固定說明。
- 家長功能全部免費；主要變現方式是機構付費頁面。不依孩子的資料推銷商品。
- 公司電腦開發 → GitHub → 使用者確認 → 部署。agent 不直接推 `main`，也不從這台電腦部署。
- Oracle 帳號已終止；Mac mini 負責 `twseradar.org`，不再加跑 growsmart。

## 目前進度

| 項目 | 狀態 |
|---|---|
| 影片 pipeline 任務 1–6 | 程式完成；Task 7 真實影片試跑未做，`nlm` 登入狀態未知 |
| 階段 0.1 無主孩子漏洞 | 已修正，有測試 |
| 階段 0.2–0.5 | 未開始 |
| CI、雲端資源、Worker | 未建立 |
| 地圖靜態輸出 `map:export` | 未開始 |

**下一步：** 階段 0.2（關閉 AI 聊天），接著 0.3、0.4、0.5。程式修改先寫會失敗的測試。

## 在公司電腦開始

開工前，使用者已確認公司允許。需要 Git、Go 1.25、Docker、Node 20、`gh`、Claude Code、agy；Windows 在 WSL2 中開發。用私人的 GitHub 帳號與 Claude 訂閱，專案放在和公司程式分開的資料夾。

```bash
git clone https://github.com/jimweng/growsmart.git
cd growsmart && git switch feat/ai-advisor
make test-db   # 暫時的記憶體資料庫，連接埠 55439
make test
go vet ./...
```

`research-mcp` 使用分支 `feat/extraction-validation-monitoring`，執行 `npm ci && npm test`。

## 留在 Mac 的東西

- `engine.db`、`geo.db` 與快取，以及 `research-mcp` 的定時掃描 cron。**不要在開發機再設一份**，避免重複請求學校網站。
- `nlm` 登入與 `video-worker` 的正式執行。
- 正式的 `growsmart-db` 資料。Docker volume 不可刪除，不執行 `docker compose down` 或 `docker volume rm`。
- `.env` 不在 git，由使用者另行處理。

## 限制

- `growsmart` 是公開 repo：不提交密碼、金鑰、真實姓名或孩子的資料。
- 公司電腦不放 `.env`、正式資料庫連線字串、金鑰或備份，只用假資料。不使用公司的 AI 授權，不混入公司程式。
- `research-mcp` 的 `web/` 修改依慣例交給 `agy`，提交前由 Claude 檢查 build、lint、test。
- 對外請求要節省：先用 `--plan-only` 和快取。
