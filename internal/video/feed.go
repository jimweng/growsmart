package video

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// WatchURL returns the public page of a video.
func WatchURL(id string) string { return "https://www.youtube.com/watch?v=" + id }

// FeedItem is one video found in a channel feed.
type FeedItem struct {
	YouTubeID   string
	Title       string
	PublishedAt time.Time
}

// ParseFeed returns the published long videos in a YouTube feed.
func ParseFeed(data []byte, now time.Time) ([]FeedItem, error) {
	var feed struct {
		Entries []struct {
			ID        string    `xml:"videoId"`
			Title     string    `xml:"title"`
			Published time.Time `xml:"published"`
			Link      struct {
				Href string `xml:"href,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	if err := xml.Unmarshal(data, &feed); err != nil {
		return nil, fmt.Errorf("parse feed: %w", err)
	}
	var items []FeedItem
	for _, e := range feed.Entries {
		u, err := url.Parse(e.Link.Href)
		if err != nil || u.Path != "/watch" || e.ID == "" || e.Published.After(now) {
			continue
		}
		items = append(items, FeedItem{e.ID, e.Title, e.Published})
	}
	return items, nil
}

func get(ctx context.Context, client *http.Client, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: status %d", u, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 5<<20))
}

// FetchFeed reads a channel's latest long videos. The UULF playlist leaves out
// Shorts, which otherwise take up most of the 15 entries in the channel feed.
func FetchFeed(ctx context.Context, client *http.Client, channelID string) ([]FeedItem, error) {
	data, err := get(ctx, client, "https://www.youtube.com/feeds/videos.xml?playlist_id=UULF"+strings.TrimPrefix(channelID, "UC"))
	if err != nil {
		return nil, err
	}
	return ParseFeed(data, time.Now())
}

// FetchInfo looks up the title and channel of a single video.
func FetchInfo(ctx context.Context, client *http.Client, youtubeID string) (title, channel string, err error) {
	data, err := get(ctx, client, "https://www.youtube.com/oembed?format=json&url="+url.QueryEscape(WatchURL(youtubeID)))
	if err != nil {
		return "", "", err
	}
	var info struct {
		Title  string `json:"title"`
		Author string `json:"author_name"`
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return "", "", err
	}
	if info.Title == "" {
		return "", "", fmt.Errorf("no title for video %s", youtubeID)
	}
	return info.Title, info.Author, nil
}

var videoIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

// ParseVideoID extracts the video ID from a YouTube URL. Shorts are refused.
func ParseVideoID(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(u.Path, "/shorts/") {
		return "", fmt.Errorf("不分析 Shorts：%s", raw)
	}
	id := ""
	switch u.Hostname() {
	case "youtu.be":
		id = strings.Trim(u.Path, "/")
	case "youtube.com", "www.youtube.com", "m.youtube.com":
		id = u.Query().Get("v")
		for _, p := range []string{"/live/", "/embed/"} {
			if rest, ok := strings.CutPrefix(u.Path, p); ok {
				id = strings.Trim(rest, "/")
			}
		}
	}
	if !videoIDPattern.MatchString(id) {
		return "", fmt.Errorf("not a YouTube video URL: %q", raw)
	}
	return id, nil
}
