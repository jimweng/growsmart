package video

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func respond(code int, body string, gotURL *string) *http.Client {
	return &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		*gotURL = r.URL.String()
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
}

func entry(id, path, published string) string {
	return `<entry><yt:videoId>` + id + `</yt:videoId><title>A &amp; B</title>` +
		`<link rel="alternate" href="https://www.youtube.com` + path + `"/><published>` + published + `</published></entry>`
}

func feedXML(entries ...string) string {
	return `<feed xmlns:yt="http://www.youtube.com/xml/schemas/2015" xmlns="http://www.w3.org/2005/Atom">` +
		strings.Join(entries, "") + `</feed>`
}

func TestParseFeedKeepsOnlyPublishedLongVideos(t *testing.T) {
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	items, err := ParseFeed([]byte(feedXML(
		entry("aaaaaaaaaaa", "/watch?v=aaaaaaaaaaa", "2026-12-12T10:00:00+00:00"),
		entry("bbbbbbbbbbb", "/shorts/bbbbbbbbbbb", "2026-12-12T10:00:00+00:00"),
		entry("ccccccccccc", "/watch?v=ccccccccccc", "2026-12-20T10:00:00+00:00"),
	)), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].YouTubeID != "aaaaaaaaaaa" || items[0].Title != "A & B" || items[0].PublishedAt.IsZero() {
		t.Errorf("got %+v", items)
	}
}

func TestFetchFeedUsesLongVideoPlaylist(t *testing.T) {
	var got string
	if _, err := FetchFeed(context.Background(), respond(200, feedXML(), &got), "UCabc"); err != nil {
		t.Fatal(err)
	}
	if got != "https://www.youtube.com/feeds/videos.xml?playlist_id=UULFabc" {
		t.Errorf("requested %s", got)
	}
	if _, err := FetchFeed(context.Background(), respond(404, "", &got), "UCabc"); err == nil {
		t.Error("404 was not reported")
	}
}

func TestFetchInfo(t *testing.T) {
	var got string
	title, channel, err := FetchInfo(context.Background(), respond(200, `{"title":"t","author_name":"c"}`, &got), "aaaaaaaaaaa")
	if err != nil || title != "t" || channel != "c" {
		t.Errorf("got %q %q %v", title, channel, err)
	}
}

func TestParseVideoID(t *testing.T) {
	for _, u := range []string{
		"https://www.youtube.com/watch?v=TUy6P_kZehw&t=10", "https://youtu.be/TUy6P_kZehw?si=x",
		"https://m.youtube.com/watch?v=TUy6P_kZehw", "https://www.youtube.com/live/TUy6P_kZehw",
	} {
		if id, err := ParseVideoID(u); err != nil || id != "TUy6P_kZehw" {
			t.Errorf("%s: %q %v", u, id, err)
		}
	}
	for _, u := range []string{
		"", "https://example.com/watch?v=TUy6P_kZehw", "https://youtu.be/short",
		"https://www.youtube.com/shorts/TUy6P_kZehw", // Shorts are not analyzed
	} {
		if _, err := ParseVideoID(u); err == nil {
			t.Errorf("%s: accepted", u)
		}
	}
}
