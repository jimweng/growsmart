package video

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Store reads and writes the video tables.
type Store struct{ db *sql.DB }

func NewStore(db *sql.DB) *Store { return &Store{db} }

// ErrLocked means another worker is running.
var ErrLocked = errors.New("another video-worker is running")

const lockID = 7283460129

// Lock makes sure only one worker runs. Call the returned function to release it.
func (s *Store) Lock(ctx context.Context) (func(), error) {
	conn, err := s.db.Conn(ctx) // advisory locks belong to a single connection
	if err != nil {
		return nil, err
	}
	var ok bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, lockID).Scan(&ok); err != nil || !ok {
		conn.Close()
		if err == nil {
			err = ErrLocked
		}
		return nil, err
	}
	return func() {
		conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, lockID)
		conn.Close()
	}, nil
}

// Channel is a followed YouTube channel.
type Channel struct{ ID, YouTubeID, Name string }

func (s *Store) Channels(ctx context.Context) ([]Channel, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, youtube_channel_id, name FROM video_channels WHERE active ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Channel
	for rows.Next() {
		var c Channel
		if err := rows.Scan(&c.ID, &c.YouTubeID, &c.Name); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Discover queues a video from a feed. Known videos only get their title updated.
func (s *Store) Discover(ctx context.Context, c Channel, i FeedItem) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO videos (youtube_id, channel_id, channel_name, title, published_at) VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (youtube_id) DO UPDATE
		SET title=EXCLUDED.title, channel_id=EXCLUDED.channel_id, published_at=EXCLUDED.published_at`,
		i.YouTubeID, c.ID, c.Name, i.Title, i.PublishedAt)
	return err
}

// Requeue adds a video by hand, or analyzes a known one again.
func (s *Store) Requeue(ctx context.Context, youtubeID, title, channel string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO videos (youtube_id, title, channel_name) VALUES ($1,$2,$3)
		ON CONFLICT (youtube_id) DO UPDATE
		SET title=EXCLUDED.title, status='discovered', hidden=FALSE, attempts=0,
		    next_attempt_at=NOW(), last_error=NULL, updated_at=NOW()`,
		youtubeID, title, channel)
	return err
}

// Due returns videos to work on, newest first, at most limit per channel (0 = all).
func (s *Store) Due(ctx context.Context, limit int) ([]Video, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, youtube_id, channel_name, title, status, attempts FROM (
			SELECT *, ROW_NUMBER() OVER (PARTITION BY channel_id ORDER BY published_at DESC NULLS LAST, created_at) AS n
			FROM videos
			WHERE status IN ('discovered','summarized') AND next_attempt_at <= NOW() AND NOT hidden
		) v WHERE $1 = 0 OR n <= $1
		ORDER BY published_at DESC NULLS LAST, created_at`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Video
	for rows.Next() {
		var v Video
		if err := rows.Scan(&v.ID, &v.YouTubeID, &v.Channel, &v.Title, &v.Status, &v.Attempts); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) inTx(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func advance(ctx context.Context, tx *sql.Tx, videoID, status string) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE videos SET status=$2, attempts=0, next_attempt_at=NOW(), last_error=NULL, updated_at=NOW() WHERE id=$1`,
		videoID, status)
	return err
}

func (s *Store) SaveSummary(ctx context.Context, videoID, md, model string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO video_analyses (video_id, summary_md, summary_model, summary_prompt_version) VALUES ($1,$2,$3,$4)`,
			videoID, md, model, SummaryPromptVersion); err != nil {
			return err
		}
		return advance(ctx, tx, videoID, "summarized")
	})
}

// UnclassifiedSummary returns the analysis that still needs a classification.
func (s *Store) UnclassifiedSummary(ctx context.Context, videoID string) (analysisID, md string, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT id, summary_md FROM video_analyses
		WHERE video_id=$1 AND classification IS NULL ORDER BY created_at DESC LIMIT 1`, videoID).Scan(&analysisID, &md)
	return
}

func (s *Store) SaveClassification(ctx context.Context, videoID, analysisID string, c Classification, model string) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			UPDATE video_analyses SET classification=$2, classify_model=$3, classify_prompt_version=$4 WHERE id=$1`,
			analysisID, raw, model, ClassifyPromptVersion); err != nil {
			return err
		}
		return advance(ctx, tx, videoID, "classified")
	})
}

var retryDelays = []time.Duration{time.Hour, 6 * time.Hour, 24 * time.Hour}

// Fail schedules a retry, or gives up after the last one.
func (s *Store) Fail(ctx context.Context, v Video, cause error) error {
	status, delay := "failed", time.Duration(0)
	if v.Attempts < len(retryDelays) {
		status, delay = v.Status, retryDelays[v.Attempts]
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE videos SET status=$2, attempts=attempts+1, last_error=$3,
		       next_attempt_at=NOW() + make_interval(secs => $4), updated_at=NOW() WHERE id=$1`,
		v.ID, status, cause.Error(), delay.Seconds())
	return err
}

// Analysis is one stored version of a video's summary and classification.
type Analysis struct {
	ID, SummaryMD  string
	Video          Video
	Classification Classification
}

func (s *Store) analyses(ctx context.Context, query string, args ...any) ([]Analysis, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Analysis
	for rows.Next() {
		var a Analysis
		var raw []byte
		if err := rows.Scan(&a.ID, &a.SummaryMD, &raw, &a.Video.ID, &a.Video.YouTubeID, &a.Video.Channel, &a.Video.Title); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &a.Classification); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Pending returns analyses waiting for review.
func (s *Store) Pending(ctx context.Context) ([]Analysis, error) {
	return s.analyses(ctx, `
		SELECT a.id, a.summary_md, a.classification, v.id, v.youtube_id, v.channel_name, v.title
		FROM video_analyses a JOIN videos v ON v.id=a.video_id
		WHERE a.review_status='pending' AND a.classification IS NOT NULL AND NOT v.hidden
		ORDER BY a.created_at`)
}

// Outdated returns the latest analysis of each video whose classification came
// from another prompt or model. Rejected ones are left alone.
func (s *Store) Outdated(ctx context.Context, model string) ([]Analysis, error) {
	return s.analyses(ctx, `
		SELECT a.id, a.summary_md, a.classification, v.id, v.youtube_id, v.channel_name, v.title
		FROM videos v JOIN LATERAL (
			SELECT * FROM video_analyses WHERE video_id=v.id AND classification IS NOT NULL
			ORDER BY created_at DESC LIMIT 1
		) a ON TRUE
		WHERE NOT v.hidden AND a.review_status <> 'rejected'
		  AND (a.classify_prompt_version, a.classify_model) IS DISTINCT FROM ($1::text, $2::text)`,
		ClassifyPromptVersion, model)
}

// SaveReclassification adds a new version that reuses an existing summary.
func (s *Store) SaveReclassification(ctx context.Context, analysisID string, c Classification, model string) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO video_analyses (video_id, summary_md, summary_model, summary_prompt_version,
		                            classification, classify_model, classify_prompt_version)
		SELECT video_id, summary_md, summary_model, summary_prompt_version, $2, $3, $4
		FROM video_analyses WHERE id=$1`, analysisID, raw, model, ClassifyPromptVersion)
	return err
}

func one(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, errors.New("not found"))
	}
	return nil
}

// Review approves or rejects an analysis.
func (s *Store) Review(ctx context.Context, analysisID, status string) error {
	return one(s.db.ExecContext(ctx, `
		UPDATE video_analyses SET review_status=$2 WHERE id=$1 AND classification IS NOT NULL`, analysisID, status))
}

// Hide takes a video off the site, including all its older versions.
func (s *Store) Hide(ctx context.Context, youtubeID string) error {
	return one(s.db.ExecContext(ctx, `UPDATE videos SET hidden=TRUE, updated_at=NOW() WHERE youtube_id=$1`, youtubeID))
}
