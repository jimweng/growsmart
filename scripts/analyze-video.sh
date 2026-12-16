#!/usr/bin/env bash
# analyze-video.sh — 用 NotebookLM 摘要一支育兒/兒科衛教 YouTube 影片，寫入 growsmart DB
#
# Usage:
#   ./scripts/analyze-video.sh <youtube_url> <category> [channel_name]
#
#   category: 近視 | 疫苗 | 發展里程碑 | 睡眠 | 一般育兒 (自由文字皆可)
#
# 流程仿照 ~/Desktop/stock analysis/scripts/video-analysis/scan-and-analyze.sh
# 的 analyze_video_nlm()：建立 notebook → 餵入 YouTube 來源 → 用客製 prompt 問問題。
# 這裡拿掉了原腳本的 RSS 掃描、Google Drive 同步、策略 session 等股票專案專屬流程，
# 只保留「nlm 摘要 → 存 DB」這條最小路徑，供管理者手動逐支影片執行。

set -euo pipefail

NLM_TIMEOUT="${NLM_TIMEOUT:-600}"
DB_CONTAINER="${DB_CONTAINER:-growsmart-db}"
DB_USER="${DB_USER:-growsmart}"
DB_NAME="${DB_NAME:-growsmart}"

RED='\033[0;31m'; GREEN='\033[0;32m'; CYAN='\033[0;36m'; NC='\033[0m'
info()    { echo -e "${CYAN}[INFO]${NC} $*" >&2; }
success() { echo -e "${GREEN}[OK]${NC} $*" >&2; }
error()   { echo -e "${RED}[ERROR]${NC} $*" >&2; }

if [[ $# -lt 2 ]]; then
  error "用法: $0 <youtube_url> <category> [channel_name]"
  exit 1
fi

URL="$1"
CATEGORY="$2"
CHANNEL="${3:-}"

command -v nlm  &>/dev/null || { error "找不到 nlm CLI（NotebookLM CLI）"; exit 1; }
command -v docker &>/dev/null || { error "找不到 docker"; exit 1; }

PROMPT='你是兒科衛教內容編輯，任務是把這支影片整理成給家長看的重點摘要。
你的讀者群橫跨 0-18 歲孩子的家長，同一支影片內容可能只適用某個年齡階段，也可能跨多個階段，請務必標明清楚，不要假設讀者都懂。

四個年齡階段定義（之後分類與篩選都用這四個標籤）：
- 嬰幼兒（0-2歲）
- 幼兒園（2-6歲）
- 國小（6-12歲）
- 青春期（12-18歲）

【硬性規則】
- 禁止開場白或結語，直接以 ## 開頭輸出。
- 禁止引用標記（如 [1]）。
- 主講人未提及的資訊不得自行補充，標記「（影片未提及）」。
- 全部使用繁體中文。
- 「適用階段」只能用上面四個標籤，不得自創名稱。

## 影片主題
一句話描述這支影片在講什麼。

## 適用階段
列出這支影片內容適用的階段（可多選，從上面四個標籤中選），並各用一句話說明為什麼適用該階段。若只適用單一階段，仍要明確指出是哪一個。

## 重點摘要
條列 3-6 點主講人的核心觀點，每點 1-2 句話。若某一點只適用特定階段而非全部適用階段，在句尾用「（適用：國小）」之類標註。

## 各階段對應建議
針對「適用階段」中列出的每個階段，分別給 1-2 句具體可執行的建議（同一支影片若不同階段做法不同，要分開寫；若做法相同可註明「同上」）。

## 家長可採取的行動
條列 2-4 個家長可以實際採取的具體行動，不分階段、所有適用階段家長都能照做的通用行動。

## 注意事項
若內容涉及醫療判斷，加一句「本摘要僅供衛教參考，請以醫師臨床診斷為準」。'

info "建立 NotebookLM 筆記本..."
NB_TITLE=$(printf '[GrowSmart] %s' "$URL" | tr '\r\n\t' '   ')
NB_ID=$(nlm notebook create "$NB_TITLE" | grep -oE "[0-9a-f-]{36}" | head -1)
if [[ -z "$NB_ID" ]]; then
  error "建立 notebook 失敗"
  exit 1
fi

info "載入影片內容..."
nlm source add "$NB_ID" --youtube "$URL" --wait >/dev/null

info "取得影片標題..."
VIDEO_TITLE=$(nlm notebook get "$NB_ID" 2>/dev/null | grep -oE '"title"\s*:\s*"[^"]*"' | head -1 | sed -E 's/.*"title"\s*:\s*"([^"]*)"/\1/' || true)
[[ -z "$VIDEO_TITLE" ]] && VIDEO_TITLE="$URL"

info "NotebookLM 分析中（最多 ${NLM_TIMEOUT}s）..."
RAW=$( [[ -x "$(command -v gtimeout)" ]] && gtimeout "$NLM_TIMEOUT" nlm query notebook "$NB_ID" "$PROMPT" || nlm query notebook "$NB_ID" "$PROMPT" )

ANSWER=$(RAW="$RAW" python3 -c "
import json, os, sys

def find_answer(obj):
    if isinstance(obj, str):
        return None
    if isinstance(obj, dict):
        if 'answer' in obj and isinstance(obj['answer'], str):
            return obj['answer']
        for v in obj.values():
            r = find_answer(v)
            if r is not None:
                return r
    if isinstance(obj, list):
        for v in obj:
            r = find_answer(v)
            if r is not None:
                return r
    return None

raw = os.environ.get('RAW', '')
try:
    d = json.loads(raw)
    ans = find_answer(d)
    if ans:
        print(ans)
        sys.exit(0)
except Exception:
    pass
print(raw)
" 2>/dev/null || echo "$RAW")

FILTERED=$(echo "$ANSWER" | sed '1,/^##/ { /^##/! d; }')
if [[ -z "${FILTERED//[$'\t\r\n ']/}" ]]; then
  SUMMARY="$ANSWER"
else
  SUMMARY="$FILTERED"
fi

if [[ -z "${SUMMARY//[$'\t\r\n ']/}" ]]; then
  error "摘要內容為空，中止"
  exit 1
fi

# 從「## 適用階段」區塊偵測四個固定標籤，組成 Postgres TEXT[] 字面值。
# 只認這四個標籤，模型亂寫別的字不會被收進去（前端篩選只認得這四個）。
STAGE_SECTION=$(echo "$SUMMARY" | sed -n '/^## 適用階段/,/^## /p')
AGE_STAGES_ARR="ARRAY[]::TEXT[]"
STAGES=()
for label in "嬰幼兒" "幼兒園" "國小" "青春期"; do
  if echo "$STAGE_SECTION" | grep -q "$label"; then
    STAGES+=("'${label}'")
  fi
done
if [[ ${#STAGES[@]} -gt 0 ]]; then
  AGE_STAGES_ARR="ARRAY[$(IFS=,; echo "${STAGES[*]}")]"
fi

info "寫入資料庫... (適用階段: ${STAGES[*]:-無偵測到})"
ESC_TITLE=$(printf '%s' "$VIDEO_TITLE" | sed "s/'/''/g")
ESC_CHANNEL=$(printf '%s' "$CHANNEL" | sed "s/'/''/g")
ESC_URL=$(printf '%s' "$URL" | sed "s/'/''/g")
ESC_CATEGORY=$(printf '%s' "$CATEGORY" | sed "s/'/''/g")
ESC_SUMMARY=$(printf '%s' "$SUMMARY" | sed "s/'/''/g")

docker exec -i "$DB_CONTAINER" psql -U "$DB_USER" -d "$DB_NAME" <<SQL
INSERT INTO video_summaries (title, channel, url, category, summary_md, age_stages)
VALUES ('${ESC_TITLE}', '${ESC_CHANNEL}', '${ESC_URL}', '${ESC_CATEGORY}', '${ESC_SUMMARY}', ${AGE_STAGES_ARR});
SQL

success "影片摘要已存入: ${VIDEO_TITLE}"
