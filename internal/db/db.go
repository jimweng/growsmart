package db

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/lib/pq"
)

// ErrChildNotFound means the child does not exist or belongs to another user.
var ErrChildNotFound = errors.New("child not found")

// DB wraps the connection pool.
type DB struct {
	pool *sql.DB
}

// User represents an OAuth-authenticated user.
type User struct {
	ID        string `json:"id"`
	Provider  string `json:"provider"`
	Email     string `json:"email"`
	Name      string `json:"name"`
	AvatarURL string `json:"avatarUrl"`
}

// Child represents a child record.
type Child struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Gender       string   `json:"gender"`
	BirthDate    string   `json:"birthDate"` // YYYY-MM-DD
	FatherHeight *float64 `json:"fatherHeight"`
	MotherHeight *float64 `json:"motherHeight"`
}

// Measurement represents a single measurement record.
type Measurement struct {
	ID          string   `json:"id"`
	ChildID     string   `json:"childId"`
	MeasureDate string   `json:"date"` // YYYY-MM-DD
	HeightCm    *float64 `json:"height"`
	WeightKg    *float64 `json:"weight"`
}

// VisionRecord represents a single eye exam record.
type VisionRecord struct {
	ID        string   `json:"id"`
	ChildID   string   `json:"childId"`
	ExamDate  string   `json:"date"` // YYYY-MM-DD
	LeftSph   *float64 `json:"leftSph"`
	LeftCyl   *float64 `json:"leftCyl"`
	RightSph  *float64 `json:"rightSph"`
	RightCyl  *float64 `json:"rightCyl"`
	Note      string   `json:"note"`
}

// VideoSummary represents an AI-generated summary of a parenting/pediatric YouTube video.
type VideoSummary struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Channel     string `json:"channel"`
	URL         string `json:"url"`
	Category    string `json:"category"`
	SummaryMD   string   `json:"summaryMd"`
	AgeStages   []string `json:"ageStages"`
	PublishedAt string   `json:"publishedAt"`
	CreatedAt   string   `json:"createdAt"`
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// Connect opens and verifies a PostgreSQL connection.
func Connect() (*DB, error) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		dsn = fmt.Sprintf(
			"host=%s port=%s user=%s password=%s dbname=%s sslmode=disable",
			getenv("DB_HOST", "localhost"),
			getenv("DB_PORT", "5432"),
			getenv("DB_USER", "growsmart"),
			getenv("DB_PASSWORD", "growsmart"),
			getenv("DB_NAME", "growsmart"),
		)
	}
	pool, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	if err := pool.Ping(); err != nil {
		return nil, fmt.Errorf("ping db: %w", err)
	}
	return &DB{pool: pool}, nil
}

// Migrate creates tables if they don't exist.
// Each statement is a separate Exec so errors surface individually.
func (d *DB) Migrate() error {
	stmts := []string{
		`CREATE EXTENSION IF NOT EXISTS pgcrypto`,
		`CREATE TABLE IF NOT EXISTS children (
			id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			name       TEXT NOT NULL,
			gender     TEXT NOT NULL CHECK (gender IN ('male','female')),
			birth_date DATE NOT NULL,
			created_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS measurements (
			id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			child_id     UUID NOT NULL REFERENCES children(id) ON DELETE CASCADE,
			measure_date DATE NOT NULL,
			height_cm    NUMERIC(5,1),
			weight_kg    NUMERIC(5,2),
			created_at   TIMESTAMPTZ DEFAULT NOW(),
			UNIQUE (child_id, measure_date)
		)`,
		`CREATE TABLE IF NOT EXISTS ai_conversations (
			id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			child_id   UUID NOT NULL REFERENCES children(id) ON DELETE CASCADE,
			role       TEXT NOT NULL CHECK (role IN ('user','assistant')),
			content    TEXT NOT NULL,
			created_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`ALTER TABLE children ADD COLUMN IF NOT EXISTS father_height NUMERIC(5,1)`,
		`ALTER TABLE children ADD COLUMN IF NOT EXISTS mother_height NUMERIC(5,1)`,
		`CREATE TABLE IF NOT EXISTS users (
			id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			provider    TEXT NOT NULL,
			provider_id TEXT NOT NULL,
			email       TEXT,
			name        TEXT,
			avatar_url  TEXT,
			created_at  TIMESTAMPTZ DEFAULT NOW(),
			UNIQUE (provider, provider_id)
		)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			token      TEXT PRIMARY KEY,
			user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			created_at TIMESTAMPTZ DEFAULT NOW(),
			expires_at TIMESTAMPTZ NOT NULL
		)`,
		`ALTER TABLE children ADD COLUMN IF NOT EXISTS user_id UUID REFERENCES users(id)`,
		`CREATE TABLE IF NOT EXISTS vision_records (
			id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			child_id   UUID NOT NULL REFERENCES children(id) ON DELETE CASCADE,
			exam_date  DATE NOT NULL,
			left_sph   NUMERIC(5,2),
			left_cyl   NUMERIC(5,2),
			right_sph  NUMERIC(5,2),
			right_cyl  NUMERIC(5,2),
			note       TEXT,
			created_at TIMESTAMPTZ DEFAULT NOW(),
			UNIQUE (child_id, exam_date)
		)`,
		`CREATE TABLE IF NOT EXISTS video_summaries (
			id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			title        TEXT NOT NULL,
			channel      TEXT,
			url          TEXT NOT NULL,
			category     TEXT,
			summary_md   TEXT NOT NULL,
			published_at DATE,
			created_at   TIMESTAMPTZ DEFAULT NOW()
		)`,
		`ALTER TABLE video_summaries ADD COLUMN IF NOT EXISTS age_stages TEXT[] DEFAULT '{}'`,
		`CREATE TABLE IF NOT EXISTS identities (
			id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			provider    TEXT NOT NULL,
			provider_id TEXT NOT NULL,
			email       TEXT,
			name        TEXT,
			avatar_url  TEXT,
			created_at  TIMESTAMPTZ DEFAULT NOW(),
			UNIQUE (provider, provider_id)
		)`,
		`INSERT INTO identities (user_id, provider, provider_id, email, name, avatar_url)
		 SELECT id, provider, provider_id, email, name, avatar_url FROM users
		 ON CONFLICT (provider, provider_id) DO NOTHING`,
	}
	for _, s := range stmts {
		if _, err := d.pool.Exec(s); err != nil {
			return fmt.Errorf("migrate %q: %w", s[:min(len(s), 40)], err)
		}
	}
	return nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ─── AI Conversations ──────────────────────────────────────────────────────────

// ConversationMessage is a single AI chat turn stored in the DB.
type ConversationMessage struct {
	ID        string `json:"id"`
	ChildID   string `json:"childId"`
	Role      string `json:"role"`
	Content   string `json:"content"`
	CreatedAt string `json:"createdAt"`
}

func (d *DB) SaveAIMessage(childID, role, content string) error {
	_, err := d.pool.Exec(
		`INSERT INTO ai_conversations (child_id, role, content) VALUES ($1,$2,$3)`,
		childID, role, content,
	)
	return err
}

// ListAIConversation returns all messages for a child, oldest first.
func (d *DB) ListAIConversation(childID string) ([]ConversationMessage, error) {
	rows, err := d.pool.Query(
		`SELECT id, child_id, role, content, TO_CHAR(created_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"')
		 FROM ai_conversations WHERE child_id=$1 ORDER BY created_at`,
		childID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var msgs []ConversationMessage
	for rows.Next() {
		var m ConversationMessage
		if err := rows.Scan(&m.ID, &m.ChildID, &m.Role, &m.Content, &m.CreatedAt); err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
	}
	if msgs == nil {
		msgs = []ConversationMessage{}
	}
	return msgs, nil
}

func (d *DB) ClearAIConversation(childID string) error {
	_, err := d.pool.Exec(`DELETE FROM ai_conversations WHERE child_id=$1`, childID)
	return err
}

// ─── Users & Sessions ────────────────────────────────────────────────────────

// Identity represents one OAuth provider linked to a user account.
type Identity struct {
	Provider  string `json:"provider"`
	Name      string `json:"name"`
	AvatarURL string `json:"avatarUrl"`
	CreatedAt string `json:"createdAt"`
}

// FindIdentityUser returns the user_id owning this (provider, providerID), or "" if unbound.
func (d *DB) FindIdentityUser(provider, providerID string) (string, error) {
	var userID string
	err := d.pool.QueryRow(
		`SELECT user_id FROM identities WHERE provider=$1 AND provider_id=$2`,
		provider, providerID,
	).Scan(&userID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return userID, err
}

// CreateUserWithIdentity creates a brand-new user account plus its first identity.
func (d *DB) CreateUserWithIdentity(provider, providerID, email, name, avatarURL string) (User, error) {
	tx, err := d.pool.Begin()
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()

	var u User
	if err := tx.QueryRow(
		`INSERT INTO users (provider, provider_id, email, name, avatar_url)
		 VALUES ($1,$2,$3,$4,$5)
		 RETURNING id, provider, COALESCE(email,''), COALESCE(name,''), COALESCE(avatar_url,'')`,
		provider, providerID, email, name, avatarURL,
	).Scan(&u.ID, &u.Provider, &u.Email, &u.Name, &u.AvatarURL); err != nil {
		return User{}, err
	}
	if _, err := tx.Exec(
		`INSERT INTO identities (user_id, provider, provider_id, email, name, avatar_url) VALUES ($1,$2,$3,$4,$5,$6)`,
		u.ID, provider, providerID, email, name, avatarURL,
	); err != nil {
		return User{}, err
	}
	return u, tx.Commit()
}

// LinkIdentity attaches a new OAuth provider to an already-existing user account.
func (d *DB) LinkIdentity(userID, provider, providerID, email, name, avatarURL string) error {
	_, err := d.pool.Exec(
		`INSERT INTO identities (user_id, provider, provider_id, email, name, avatar_url)
		 VALUES ($1,$2,$3,$4,$5,$6)
		 ON CONFLICT (provider, provider_id) DO UPDATE
		   SET email=$4, name=$5, avatar_url=$6`,
		userID, provider, providerID, email, name, avatarURL,
	)
	return err
}

// CountIdentities returns how many providers are linked to a user account.
func (d *DB) CountIdentities(userID string) (int, error) {
	var n int
	err := d.pool.QueryRow(`SELECT COUNT(*) FROM identities WHERE user_id=$1`, userID).Scan(&n)
	return n, err
}

// DeleteIdentity unlinks a provider from a user account.
func (d *DB) DeleteIdentity(userID, provider string) error {
	_, err := d.pool.Exec(`DELETE FROM identities WHERE user_id=$1 AND provider=$2`, userID, provider)
	return err
}

// ListIdentities returns all providers linked to a user account.
func (d *DB) ListIdentities(userID string) ([]Identity, error) {
	rows, err := d.pool.Query(
		`SELECT provider, COALESCE(name,''), COALESCE(avatar_url,''), TO_CHAR(created_at,'YYYY-MM-DD')
		 FROM identities WHERE user_id=$1 ORDER BY created_at`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []Identity
	for rows.Next() {
		var i Identity
		if err := rows.Scan(&i.Provider, &i.Name, &i.AvatarURL, &i.CreatedAt); err != nil {
			return nil, err
		}
		ids = append(ids, i)
	}
	if ids == nil {
		ids = []Identity{}
	}
	return ids, nil
}

func (d *DB) CreateSession(userID string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := hex.EncodeToString(b)
	expires := time.Now().Add(30 * 24 * time.Hour)
	_, err := d.pool.Exec(
		`INSERT INTO sessions (token, user_id, expires_at) VALUES ($1,$2,$3)`,
		token, userID, expires,
	)
	return token, err
}

func (d *DB) GetSessionUser(token string) (User, error) {
	var u User
	err := d.pool.QueryRow(
		`SELECT u.id, u.provider, COALESCE(u.email,''), COALESCE(u.name,''), COALESCE(u.avatar_url,'')
		 FROM sessions s JOIN users u ON s.user_id = u.id
		 WHERE s.token=$1 AND s.expires_at > NOW()`,
		token,
	).Scan(&u.ID, &u.Provider, &u.Email, &u.Name, &u.AvatarURL)
	if err == sql.ErrNoRows {
		return u, fmt.Errorf("session not found or expired")
	}
	return u, err
}

func (d *DB) DeleteSession(token string) error {
	_, err := d.pool.Exec(`DELETE FROM sessions WHERE token=$1`, token)
	return err
}

// ClaimUnownedChildren assigns all children without an owner to the given user.
// Called once for the first user who logs in, to preserve existing data.
func (d *DB) ClaimUnownedChildren(userID string) error {
	_, err := d.pool.Exec(`UPDATE children SET user_id=$1 WHERE user_id IS NULL`, userID)
	return err
}

// MergeUsers folds dropID's account into keepID's: all children (and their
// measurements/vision/AI history via FK) and identities move to keepID, then
// the now-empty dropID account is deleted. Used when a user binds a provider
// from settings that already has its own separate account from a past login.
func (d *DB) MergeUsers(keepID, dropID string) error {
	if keepID == dropID {
		return nil
	}
	tx, err := d.pool.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE children SET user_id=$1 WHERE user_id=$2`, keepID, dropID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE identities SET user_id=$1 WHERE user_id=$2`, keepID, dropID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM users WHERE id=$1`, dropID); err != nil {
		return err
	}
	return tx.Commit()
}

// ─── Children ────────────────────────────────────────────────────────────────

const childSelect = `id, name, gender, TO_CHAR(birth_date,'YYYY-MM-DD'), father_height, mother_height`

func scanChild(row interface{ Scan(...any) error }) (Child, error) {
	var c Child
	err := row.Scan(&c.ID, &c.Name, &c.Gender, &c.BirthDate, &c.FatherHeight, &c.MotherHeight)
	return c, err
}

func (d *DB) ListChildren(userID string) ([]Child, error) {
	rows, err := d.pool.Query(
		`SELECT `+childSelect+` FROM children WHERE user_id=$1 ORDER BY created_at`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var children []Child
	for rows.Next() {
		c, err := scanChild(rows)
		if err != nil {
			return nil, err
		}
		children = append(children, c)
	}
	if children == nil {
		children = []Child{}
	}
	return children, nil
}

func (d *DB) GetChild(id, userID string) (Child, error) {
	row := d.pool.QueryRow(
		`SELECT `+childSelect+` FROM children WHERE id=$1 AND user_id=$2`,
		id, userID,
	)
	c, err := scanChild(row)
	if err == sql.ErrNoRows {
		return c, ErrChildNotFound
	}
	return c, err
}

func (d *DB) CreateChild(name, gender, birthDate string, fatherHeight, motherHeight *float64, userID string) (Child, error) {
	row := d.pool.QueryRow(
		`INSERT INTO children (name, gender, birth_date, father_height, mother_height, user_id)
		 VALUES ($1,$2,$3,$4,$5,$6) RETURNING `+childSelect,
		name, gender, birthDate, fatherHeight, motherHeight, userID,
	)
	return scanChild(row)
}

func (d *DB) UpdateChild(id, name, gender, birthDate string, fatherHeight, motherHeight *float64, userID string) (Child, error) {
	row := d.pool.QueryRow(
		`UPDATE children SET name=$1, gender=$2, birth_date=$3, father_height=$4, mother_height=$5
		 WHERE id=$6 AND user_id=$7 RETURNING `+childSelect,
		name, gender, birthDate, fatherHeight, motherHeight, id, userID,
	)
	c, err := scanChild(row)
	if err == sql.ErrNoRows {
		return c, fmt.Errorf("child not found")
	}
	return c, err
}

func (d *DB) DeleteChild(id, userID string) error {
	res, err := d.pool.Exec(`DELETE FROM children WHERE id=$1 AND user_id=$2`, id, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("child not found")
	}
	return nil
}

// ─── Measurements ─────────────────────────────────────────────────────────────

func (d *DB) ListMeasurements(childID string) ([]Measurement, error) {
	rows, err := d.pool.Query(
		`SELECT id, child_id, TO_CHAR(measure_date,'YYYY-MM-DD'), height_cm, weight_kg FROM measurements WHERE child_id=$1 ORDER BY measure_date`,
		childID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ms []Measurement
	for rows.Next() {
		var m Measurement
		if err := rows.Scan(&m.ID, &m.ChildID, &m.MeasureDate, &m.HeightCm, &m.WeightKg); err != nil {
			return nil, err
		}
		ms = append(ms, m)
	}
	if ms == nil {
		ms = []Measurement{}
	}
	return ms, nil
}

func (d *DB) AddMeasurement(childID, date string, heightCm, weightKg *float64) (Measurement, error) {
	var m Measurement
	err := d.pool.QueryRow(
		`INSERT INTO measurements (child_id, measure_date, height_cm, weight_kg)
		 VALUES ($1,$2,$3,$4)
		 ON CONFLICT (child_id, measure_date) DO UPDATE SET height_cm=$3, weight_kg=$4
		 RETURNING id, child_id, TO_CHAR(measure_date,'YYYY-MM-DD'), height_cm, weight_kg`,
		childID, date, heightCm, weightKg,
	).Scan(&m.ID, &m.ChildID, &m.MeasureDate, &m.HeightCm, &m.WeightKg)
	return m, err
}

func (d *DB) DeleteMeasurement(childID, measureID string) error {
	res, err := d.pool.Exec(`DELETE FROM measurements WHERE id=$1 AND child_id=$2`, measureID, childID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("measurement not found")
	}
	return nil
}

// ─── Vision records ───────────────────────────────────────────────────────────

func (d *DB) ListVisionRecords(childID string) ([]VisionRecord, error) {
	rows, err := d.pool.Query(
		`SELECT id, child_id, TO_CHAR(exam_date,'YYYY-MM-DD'), left_sph, left_cyl, right_sph, right_cyl, COALESCE(note,'')
		 FROM vision_records WHERE child_id=$1 ORDER BY exam_date`,
		childID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var vs []VisionRecord
	for rows.Next() {
		var v VisionRecord
		if err := rows.Scan(&v.ID, &v.ChildID, &v.ExamDate, &v.LeftSph, &v.LeftCyl, &v.RightSph, &v.RightCyl, &v.Note); err != nil {
			return nil, err
		}
		vs = append(vs, v)
	}
	if vs == nil {
		vs = []VisionRecord{}
	}
	return vs, nil
}

func (d *DB) AddVisionRecord(childID, date string, leftSph, leftCyl, rightSph, rightCyl *float64, note string) (VisionRecord, error) {
	var v VisionRecord
	err := d.pool.QueryRow(
		`INSERT INTO vision_records (child_id, exam_date, left_sph, left_cyl, right_sph, right_cyl, note)
		 VALUES ($1,$2,$3,$4,$5,$6,$7)
		 ON CONFLICT (child_id, exam_date) DO UPDATE SET left_sph=$3, left_cyl=$4, right_sph=$5, right_cyl=$6, note=$7
		 RETURNING id, child_id, TO_CHAR(exam_date,'YYYY-MM-DD'), left_sph, left_cyl, right_sph, right_cyl, COALESCE(note,'')`,
		childID, date, leftSph, leftCyl, rightSph, rightCyl, note,
	).Scan(&v.ID, &v.ChildID, &v.ExamDate, &v.LeftSph, &v.LeftCyl, &v.RightSph, &v.RightCyl, &v.Note)
	return v, err
}

// ListVideoSummaries returns parenting/pediatric video summaries, newest first.
// This is public content (not user-scoped) — curated by admin via scripts/analyze-video.sh.
func (d *DB) ListVideoSummaries() ([]VideoSummary, error) {
	rows, err := d.pool.Query(
		`SELECT id, title, COALESCE(channel,''), url, COALESCE(category,''), summary_md, age_stages,
		        COALESCE(TO_CHAR(published_at,'YYYY-MM-DD'),''), TO_CHAR(created_at,'YYYY-MM-DD')
		 FROM video_summaries ORDER BY COALESCE(published_at, created_at::date) DESC, created_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var vs []VideoSummary
	for rows.Next() {
		var v VideoSummary
		if err := rows.Scan(&v.ID, &v.Title, &v.Channel, &v.URL, &v.Category, &v.SummaryMD, pq.Array(&v.AgeStages), &v.PublishedAt, &v.CreatedAt); err != nil {
			return nil, err
		}
		vs = append(vs, v)
	}
	if vs == nil {
		vs = []VideoSummary{}
	}
	return vs, nil
}

func (d *DB) DeleteVisionRecord(childID, recordID string) error {
	res, err := d.pool.Exec(`DELETE FROM vision_records WHERE id=$1 AND child_id=$2`, recordID, childID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("vision record not found")
	}
	return nil
}
