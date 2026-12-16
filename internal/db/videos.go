package db

import (
	"database/sql"
	"encoding/json"
	"log"

	"github.com/jimweng/growsmart/internal/video"
)

// SQL exposes the connection pool to packages that own their own tables.
func (d *DB) SQL() *sql.DB { return d.pool }

const legacyVideoID = `substring(url from '(?:[?&]v=|youtu\.be/|/shorts/|/embed/|/live/)([A-Za-z0-9_-]{11})')`

var videoMigrations = []string{
	`CREATE TABLE IF NOT EXISTS video_channels (
		id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		youtube_channel_id TEXT NOT NULL UNIQUE,
		name               TEXT NOT NULL,
		active             BOOLEAN NOT NULL DEFAULT TRUE,
		created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
	)`,
	`INSERT INTO video_channels (youtube_channel_id, name) VALUES
		('UCJU_mEOzlhdKAAUyt08NGog', '親子天下'),
		('UC78_zNcjHiGzqtHtdx4zgKw', '黃瑽寧醫師的暢所育言')
	 ON CONFLICT (youtube_channel_id) DO NOTHING`,
	`CREATE TABLE IF NOT EXISTS videos (
		id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		youtube_id      TEXT NOT NULL UNIQUE,
		channel_id      UUID REFERENCES video_channels(id),
		channel_name    TEXT NOT NULL DEFAULT '',
		title           TEXT NOT NULL,
		published_at    TIMESTAMPTZ,
		status          TEXT NOT NULL DEFAULT 'discovered'
		                CHECK (status IN ('discovered','summarized','classified','failed')),
		hidden          BOOLEAN NOT NULL DEFAULT FALSE,
		attempts        INT NOT NULL DEFAULT 0,
		next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		last_error      TEXT,
		created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
	)`,
	`CREATE TABLE IF NOT EXISTS video_analyses (
		id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		video_id                UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
		summary_md              TEXT NOT NULL,
		summary_model           TEXT NOT NULL,
		summary_prompt_version  TEXT NOT NULL,
		classification          JSONB,
		classify_model          TEXT,
		classify_prompt_version TEXT,
		review_status           TEXT NOT NULL DEFAULT 'pending'
		                        CHECK (review_status IN ('pending','approved','rejected')),
		created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW()
	)`,
	`CREATE INDEX IF NOT EXISTS video_analyses_by_video ON video_analyses (video_id, created_at DESC)`,
	// Import the old manual summaries. They stay public until a newer version is approved.
	`INSERT INTO videos (youtube_id, title, channel_name, published_at, status)
	 SELECT DISTINCT ON (yid) yid, title, COALESCE(channel,''), published_at, 'classified'
	 FROM (SELECT *, ` + legacyVideoID + ` AS yid FROM video_summaries) s
	 WHERE yid IS NOT NULL ORDER BY yid, created_at DESC
	 ON CONFLICT (youtube_id) DO NOTHING`,
	`INSERT INTO video_analyses (video_id, summary_md, summary_model, summary_prompt_version,
	                             classification, classify_model, classify_prompt_version, review_status, created_at)
	 SELECT DISTINCT ON (v.id) v.id, s.summary_md, 'notebooklm', 'legacy-v1',
	        jsonb_build_object('legacy_category', COALESCE(s.category,''), 'age_stages', to_jsonb(COALESCE(s.age_stages,'{}'))),
	        'manual', 'legacy-v1', 'approved', s.created_at
	 FROM (SELECT *, ` + legacyVideoID + ` AS yid FROM video_summaries) s
	 JOIN videos v ON v.youtube_id = s.yid
	 WHERE NOT EXISTS (SELECT 1 FROM video_analyses a WHERE a.video_id = v.id)
	 ORDER BY v.id, s.created_at DESC`,
}

// logSkippedLegacyVideos reports old summaries whose URL has no video ID.
func (d *DB) logSkippedLegacyVideos() error {
	rows, err := d.pool.Query(`SELECT url FROM video_summaries WHERE ` + legacyVideoID + ` IS NULL`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return err
		}
		log.Printf("video_summaries: cannot import %q, no YouTube video ID", u)
	}
	return rows.Err()
}

// VideoSummary is a reviewed summary as returned by /api/video-summaries.
type VideoSummary struct {
	ID              string   `json:"id"`
	Title           string   `json:"title"`
	Channel         string   `json:"channel"`
	URL             string   `json:"url"`
	Category        string   `json:"category"`
	SecondaryTopics []string `json:"secondaryTopics"`
	SummaryMD       string   `json:"summaryMd"`
	CardSummary     string   `json:"cardSummary"`
	AgeStages       []string `json:"ageStages"`
	EvidenceBasis   []string `json:"evidenceBasis"`
	MedicalAdvice   bool     `json:"medicalAdvice"`
	Tags            []string `json:"tags"`
	PublishedAt     string   `json:"publishedAt"`
	CreatedAt       string   `json:"createdAt"`
}

// ListVideoSummaries returns the newest approved version of each video, newest
// video first. This is public content, not user data.
func (d *DB) ListVideoSummaries() ([]VideoSummary, error) {
	rows, err := d.pool.Query(`
		SELECT id, title, channel_name, youtube_id, classification, summary_md,
		       COALESCE(TO_CHAR(published_at AT TIME ZONE 'Asia/Taipei','YYYY-MM-DD'),''),
		       TO_CHAR(created_at AT TIME ZONE 'Asia/Taipei','YYYY-MM-DD')
		FROM (
			SELECT DISTINCT ON (v.id) v.id, v.title, v.channel_name, v.youtube_id, v.published_at,
			       a.classification, a.summary_md, a.created_at
			FROM videos v JOIN video_analyses a ON a.video_id = v.id
			WHERE a.review_status = 'approved' AND a.classification IS NOT NULL AND NOT v.hidden
			ORDER BY v.id, a.created_at DESC
		) x
		WHERE COALESCE(classification->>'parenting_relevance','') <> 'low'
		ORDER BY COALESCE(published_at, created_at) DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VideoSummary{}
	for rows.Next() {
		var v VideoSummary
		var youtubeID string
		var raw []byte
		if err := rows.Scan(&v.ID, &v.Title, &v.Channel, &youtubeID, &raw, &v.SummaryMD, &v.PublishedAt, &v.CreatedAt); err != nil {
			return nil, err
		}
		var c video.Classification
		if err := json.Unmarshal(raw, &c); err != nil {
			return nil, err
		}
		v.URL = video.WatchURL(youtubeID)
		v.Category = video.TopicLabels[c.PrimaryTopic]
		if v.Category == "" {
			v.Category = c.LegacyCategory
		}
		v.SecondaryTopics = []string{}
		for _, t := range c.SecondaryTopics {
			v.SecondaryTopics = append(v.SecondaryTopics, video.TopicLabels[t])
		}
		v.CardSummary, v.AgeStages, v.EvidenceBasis = c.CardSummary, c.AgeStages, c.EvidenceBasis
		v.MedicalAdvice, v.Tags = c.MedicalAdvice, c.Tags
		out = append(out, v)
	}
	return out, rows.Err()
}
