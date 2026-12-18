-- Limited account for cmd/video-worker. Safe to run again.
-- Set its password afterwards in psql: \password growsmart_video_worker
DO $$
BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'growsmart_video_worker') THEN
    CREATE ROLE growsmart_video_worker LOGIN;
  END IF;
END
$$;
GRANT SELECT ON video_channels TO growsmart_video_worker;
GRANT SELECT, INSERT, UPDATE ON videos, video_analyses TO growsmart_video_worker;
