package db_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jimweng/growsmart/internal/db"
	"github.com/jimweng/growsmart/internal/testdb"
)

func mustExec(t *testing.T, d *db.DB, q string, args ...any) {
	t.Helper()
	if _, err := d.SQL().Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func find(t *testing.T, d *db.DB, youtubeID string) *db.VideoSummary {
	t.Helper()
	vs, err := d.ListVideoSummaries()
	if err != nil {
		t.Fatal(err)
	}
	for i := range vs {
		if strings.HasSuffix(vs[i].URL, "="+youtubeID) {
			return &vs[i]
		}
	}
	return nil
}

func addAnalysis(t *testing.T, d *db.DB, youtubeID, summary, review, classification string) {
	t.Helper()
	mustExec(t, d, `INSERT INTO video_analyses
		(video_id, summary_md, summary_model, summary_prompt_version, classification, review_status, created_at)
		SELECT id, $2, 'm', 'v', $4::jsonb, $3, clock_timestamp() FROM videos WHERE youtube_id=$1`,
		youtubeID, summary, review, classification)
}

func TestListVideoSummariesShowsNewestApprovedVersion(t *testing.T) {
	d := testdb.Open(t)
	const id = "public00001"
	mustExec(t, d, `DELETE FROM videos WHERE youtube_id=$1`, id)
	mustExec(t, d, `INSERT INTO videos (youtube_id, title, channel_name) VALUES ($1,'t','c')`, id)
	class := func(relevance string) string {
		return `{"primary_topic":"health_care","secondary_topics":["family"],"age_stages":["國小"],` +
			`"medical_advice":true,"parenting_relevance":"` + relevance + `"}`
	}

	addAnalysis(t, d, id, "pending", "pending", class("high"))
	if find(t, d, id) != nil {
		t.Fatal("pending analysis is public")
	}
	addAnalysis(t, d, id, "approved", "approved", class("high"))
	addAnalysis(t, d, id, "newer pending", "pending", class("high"))
	v := find(t, d, id)
	if v == nil || v.SummaryMD != "approved" {
		t.Fatalf("want the approved version, got %+v", v)
	}
	if v.Category != "健康與日常照顧" || len(v.SecondaryTopics) != 1 || v.SecondaryTopics[0] != "家庭關係與分工" ||
		!v.MedicalAdvice || len(v.AgeStages) != 1 {
		t.Errorf("classification not exposed: %+v", v)
	}
	mustExec(t, d, `UPDATE videos SET hidden=TRUE WHERE youtube_id=$1`, id)
	if find(t, d, id) != nil {
		t.Error("hidden video is public")
	}
	mustExec(t, d, `UPDATE videos SET hidden=FALSE WHERE youtube_id=$1`, id)
	addAnalysis(t, d, id, "irrelevant", "approved", class("low"))
	if find(t, d, id) != nil {
		t.Error("low relevance video is public")
	}
}

func TestMigrateImportsLegacySummariesOnce(t *testing.T) {
	d := testdb.Open(t)
	const id = "legacy_0-01"
	mustExec(t, d, `DELETE FROM videos WHERE youtube_id=$1`, id)
	mustExec(t, d, `DELETE FROM video_summaries`)
	mustExec(t, d, `INSERT INTO video_summaries (title, channel, url, category, summary_md, age_stages)
		VALUES ('t','c',$1,'近視','old',ARRAY['國小']), ('bad','c','https://example.com/','x','y','{}')`,
		"https://youtu.be/"+id+"?t=3")
	for range 2 {
		if err := d.Migrate(); err != nil {
			t.Fatal(err)
		}
	}
	v := find(t, d, id)
	if v == nil || v.Category != "近視" || v.SummaryMD != "old" || len(v.AgeStages) != 1 {
		t.Fatalf("legacy row not imported: %+v", v)
	}
	var n int
	d.SQL().QueryRow(`SELECT COUNT(*) FROM video_analyses a JOIN videos v ON v.id=a.video_id WHERE v.youtube_id=$1`, id).Scan(&n)
	if n != 1 {
		t.Errorf("imported %d times", n)
	}
}

func TestWorkerRoleCannotReadChildren(t *testing.T) {
	d := testdb.Open(t)
	script, err := os.ReadFile("../../scripts/video-worker-role.sql")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // must be safe to run again
		mustExec(t, d, string(script))
	}
	ctx := context.Background()
	conn, err := d.SQL().Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SET ROLE growsmart_video_worker`); err != nil {
		t.Fatal(err)
	}
	defer conn.ExecContext(ctx, `RESET ROLE`)
	for _, table := range []string{"users", "identities", "sessions", "children", "measurements", "vision_records"} {
		if _, err := conn.ExecContext(ctx, `SELECT 1 FROM `+table+` LIMIT 1`); err == nil {
			t.Errorf("worker can read %s", table)
		}
	}
	for _, table := range []string{"video_channels", "videos", "video_analyses"} {
		if _, err := conn.ExecContext(ctx, `SELECT 1 FROM `+table+` LIMIT 1`); err != nil {
			t.Errorf("worker cannot read %s: %v", table, err)
		}
	}
}
