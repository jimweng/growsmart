package video_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jimweng/growsmart/internal/testdb"
	"github.com/jimweng/growsmart/internal/video"
)

type fakeSummarizer struct {
	checkErr error
	fail     map[string]bool
	calls    int
}

func (f *fakeSummarizer) Check(context.Context) error { return f.checkErr }
func (f *fakeSummarizer) Model() string               { return "fake" }
func (f *fakeSummarizer) Summarize(_ context.Context, v video.Video) (string, error) {
	f.calls++
	if f.fail[v.YouTubeID] {
		return "", errors.New("no transcript")
	}
	return "summary of " + v.YouTubeID, nil
}

type fakeClassifier struct {
	err   error
	model string
}

func (f *fakeClassifier) Model() string { return f.model }
func (f *fakeClassifier) Classify(context.Context, video.Video, string) (video.Classification, error) {
	return video.Classification{PrimaryTopic: "family"}, f.err
}

func setup(t *testing.T, ids ...string) (*sql.DB, *video.Pipeline, *fakeSummarizer, *fakeClassifier) {
	t.Helper()
	pool := testdb.Open(t).SQL()
	if _, err := pool.Exec(`DELETE FROM videos`); err != nil {
		t.Fatal(err)
	}
	s, c := &fakeSummarizer{fail: map[string]bool{}}, &fakeClassifier{model: "m1"}
	p := &video.Pipeline{Store: video.NewStore(pool), Summarizer: s, Classifier: c,
		Feed: func(_ context.Context, channel string) ([]video.FeedItem, error) {
			if channel != "UC78_zNcjHiGzqtHtdx4zgKw" {
				return nil, nil
			}
			var items []video.FeedItem
			for i, id := range ids {
				items = append(items, video.FeedItem{YouTubeID: id, Title: id, PublishedAt: time.Now().Add(-time.Duration(i+1) * time.Hour)})
			}
			return items, nil
		}}
	return pool, p, s, c
}

func status(t *testing.T, pool *sql.DB, id string) (st string, attempts int, wait time.Duration) {
	t.Helper()
	var secs float64
	if err := pool.QueryRow(`SELECT status, attempts, EXTRACT(EPOCH FROM next_attempt_at-NOW()) FROM videos WHERE youtube_id=$1`, id).
		Scan(&st, &attempts, &secs); err != nil {
		t.Fatal(err)
	}
	return st, attempts, time.Duration(secs * float64(time.Second))
}

func TestRunProcessesNewVideosOnceAndKeepsGoingAfterAFailure(t *testing.T) {
	pool, p, s, _ := setup(t, "aaaaaaaaaaa", "bbbbbbbbbbb")
	s.fail["aaaaaaaaaaa"] = true
	ctx := context.Background()
	if err := p.Run(ctx, 0); err == nil {
		t.Error("a failed video must be reported")
	}
	if st, n, wait := status(t, pool, "aaaaaaaaaaa"); st != "discovered" || n != 1 || wait < 50*time.Minute || wait > time.Hour {
		t.Errorf("failed video: %s, %d attempts, retry in %s", st, n, wait)
	}
	if st, _, _ := status(t, pool, "bbbbbbbbbbb"); st != "classified" {
		t.Errorf("second video: %s", st)
	}
	if err := p.Run(ctx, 0); err != nil || s.calls != 2 {
		t.Errorf("second run: %v, %d summaries", err, s.calls)
	}
}

func TestLimitTakesNewestPerChannel(t *testing.T) {
	pool, p, _, _ := setup(t, "aaaaaaaaaaa", "bbbbbbbbbbb")
	if err := p.Run(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := status(t, pool, "aaaaaaaaaaa"); st != "classified" {
		t.Errorf("newest: %s", st)
	}
	if st, _, _ := status(t, pool, "bbbbbbbbbbb"); st != "discovered" {
		t.Errorf("older: %s", st)
	}
}

func TestFourthFailureIsFinal(t *testing.T) {
	pool, p, s, _ := setup(t, "aaaaaaaaaaa")
	s.fail["aaaaaaaaaaa"] = true
	for range 4 {
		p.Run(context.Background(), 0)
		pool.Exec(`UPDATE videos SET next_attempt_at=NOW()`)
	}
	if st, n, _ := status(t, pool, "aaaaaaaaaaa"); st != "failed" || n != 4 {
		t.Errorf("%s after %d attempts", st, n)
	}
}

func TestLoginProblemStopsTheRunWithoutCountingAttempts(t *testing.T) {
	pool, p, s, _ := setup(t, "aaaaaaaaaaa")
	s.checkErr = video.ErrNotLoggedIn
	if err := p.Run(context.Background(), 0); !errors.Is(err, video.ErrNotLoggedIn) {
		t.Errorf("got %v", err)
	}
	if _, n, _ := status(t, pool, "aaaaaaaaaaa"); n != 0 || s.calls != 0 {
		t.Errorf("%d attempts, %d calls", n, s.calls)
	}
}

func TestClassificationRetryKeepsTheSummary(t *testing.T) {
	pool, p, s, c := setup(t, "aaaaaaaaaaa")
	c.err = errors.New("claude down")
	p.Run(context.Background(), 0)
	if st, n, _ := status(t, pool, "aaaaaaaaaaa"); st != "summarized" || n != 1 {
		t.Errorf("%s after %d attempts", st, n)
	}
	pool.Exec(`UPDATE videos SET next_attempt_at=NOW()`)
	c.err = nil
	s.checkErr = video.ErrNotLoggedIn // not needed when only classification is left
	if err := p.Run(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := status(t, pool, "aaaaaaaaaaa"); st != "classified" || s.calls != 1 {
		t.Errorf("%s with %d summaries", st, s.calls)
	}
}

func TestFeedErrorIsReportedButQueueStillRuns(t *testing.T) {
	pool, p, _, _ := setup(t)
	if err := p.Store.Requeue(context.Background(), "aaaaaaaaaaa", "t", "c"); err != nil {
		t.Fatal(err)
	}
	p.Feed = func(context.Context, string) ([]video.FeedItem, error) { return nil, errors.New("feed gone") }
	if err := p.Run(context.Background(), 0); err == nil || !strings.Contains(err.Error(), "feed gone") {
		t.Errorf("got %v", err)
	}
	if st, _, _ := status(t, pool, "aaaaaaaaaaa"); st != "classified" {
		t.Errorf("queued video: %s", st)
	}
}

func TestReviewAndReclassify(t *testing.T) {
	_, p, s, c := setup(t, "aaaaaaaaaaa")
	ctx := context.Background()
	if err := p.Run(ctx, 0); err != nil {
		t.Fatal(err)
	}
	pending, err := p.Store.Pending(ctx)
	if err != nil || len(pending) != 1 || pending[0].Classification.PrimaryTopic != "family" {
		t.Fatalf("pending %+v, %v", pending, err)
	}
	if err := p.Store.Review(ctx, pending[0].ID, "approved"); err != nil {
		t.Fatal(err)
	}
	if err := p.Store.Review(ctx, "00000000-0000-0000-0000-000000000000", "approved"); err == nil {
		t.Error("approved a missing analysis")
	}
	if err := p.Reclassify(ctx); err != nil {
		t.Fatal(err)
	}
	if pending, _ = p.Store.Pending(ctx); len(pending) != 0 {
		t.Error("reclassified although model and prompt are unchanged")
	}
	c.model = "m2"
	if err := p.Reclassify(ctx); err != nil {
		t.Fatal(err)
	}
	if pending, _ = p.Store.Pending(ctx); len(pending) != 1 || s.calls != 1 {
		t.Errorf("%d pending, %d summaries", len(pending), s.calls)
	}
}

func TestOnlyOneWorkerRuns(t *testing.T) {
	_, p, _, _ := setup(t)
	unlock, err := p.Store.Lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background(), 0); !errors.Is(err, video.ErrLocked) {
		t.Errorf("got %v", err)
	}
	unlock()
	if err := p.Run(context.Background(), 0); err != nil {
		t.Errorf("after unlock: %v", err)
	}
}
