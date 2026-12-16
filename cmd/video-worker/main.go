// video-worker summarizes and classifies parenting videos for review.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/jimweng/growsmart/internal/db"
	"github.com/jimweng/growsmart/internal/video"
)

const usage = `用法：
  video-worker run [--limit N]     掃描並分析；N 為每個頻道的上限，0 為全部
  video-worker add <youtube_url>   加入或重新分析一支影片，下次 run 時處理
  video-worker reclassify          用目前的 prompt 重新分類
  video-worker review              列出待審內容
  video-worker approve <analysis_id>
  video-worker reject <analysis_id>
  video-worker hide <youtube_url>  將影片下架`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		log.Printf("失敗：%v", err)
		if len(os.Args) > 1 && os.Args[1] == "run" {
			notify()
		}
		os.Exit(1)
	}
}

// notify shows a desktop alert, because scheduled runs have nobody watching.
func notify() {
	if runtime.GOOS == "darwin" {
		exec.Command("osascript", "-e",
			`display notification "請查看 video-worker 紀錄" with title "GrowSmart 影片分析失敗"`).Run()
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("缺少指令\n%s", usage)
	}
	cmd, args := args[0], args[1:]
	limit := 0
	switch cmd {
	case "run":
		fs := flag.NewFlagSet("run", flag.ContinueOnError)
		fs.IntVar(&limit, "limit", 0, "每個頻道的上限")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if limit < 0 || fs.NArg() > 0 {
			return fmt.Errorf("參數錯誤\n%s", usage)
		}
	case "reclassify", "review":
		if len(args) != 0 {
			return fmt.Errorf("參數錯誤\n%s", usage)
		}
	case "add", "hide", "approve", "reject":
		if len(args) != 1 {
			return fmt.Errorf("參數錯誤\n%s", usage)
		}
	default:
		return fmt.Errorf("未知指令 %q\n%s", cmd, usage)
	}

	// The worker account may not create tables; the web server runs migrations.
	database, err := db.Connect()
	if err != nil {
		return err
	}
	store := video.NewStore(database.SQL())
	client := &http.Client{Timeout: 30 * time.Second}
	p := &video.Pipeline{
		Store:      store,
		Summarizer: video.NotebookLM{Run: video.Exec},
		Classifier: video.ClaudeCLI{Run: video.Exec},
		Feed: func(ctx context.Context, channelID string) ([]video.FeedItem, error) {
			return video.FetchFeed(ctx, client, channelID)
		},
	}

	switch cmd {
	case "run":
		return p.Run(ctx, limit)
	case "reclassify":
		return p.Reclassify(ctx)
	case "review":
		return review(ctx, store)
	case "approve":
		return store.Review(ctx, args[0], "approved")
	case "reject":
		return store.Review(ctx, args[0], "rejected")
	}
	id, err := video.ParseVideoID(args[0])
	if err != nil {
		return err
	}
	if cmd == "hide" {
		return store.Hide(ctx, id)
	}
	title, channel, err := video.FetchInfo(ctx, client, id)
	if err != nil {
		return err
	}
	return store.Requeue(ctx, id, title, channel)
}

func review(ctx context.Context, store *video.Store) error {
	list, err := store.Pending(ctx)
	if err != nil {
		return err
	}
	for _, a := range list {
		c, err := json.MarshalIndent(a.Classification, "", "  ")
		if err != nil {
			return err
		}
		fmt.Printf("════════\nID：%s\n%s（%s）\n%s\n主要主題：%s\n\n%s\n\n%s\n\n",
			a.ID, a.Video.Title, a.Video.Channel, video.WatchURL(a.Video.YouTubeID),
			video.TopicLabels[a.Classification.PrimaryTopic], a.SummaryMD, c)
	}
	fmt.Printf("共 %d 筆待審\n", len(list))
	return nil
}
