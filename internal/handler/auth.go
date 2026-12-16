package handler

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jimweng/growsmart/internal/db"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

type contextKey string

const userContextKey contextKey = "user"

func baseURL() string {
	if v := os.Getenv("BASE_URL"); v != "" {
		return v
	}
	return "https://growsmarter.cc"
}

func googleConfig() *oauth2.Config {
	return &oauth2.Config{
		ClientID:     os.Getenv("GOOGLE_CLIENT_ID"),
		ClientSecret: os.Getenv("GOOGLE_CLIENT_SECRET"),
		RedirectURL:  baseURL() + "/auth/google/callback",
		Scopes:       []string{"openid", "email", "profile"},
		Endpoint:     google.Endpoint,
	}
}

func facebookConfig() *oauth2.Config {
	return &oauth2.Config{
		ClientID:     os.Getenv("FACEBOOK_CLIENT_ID"),
		ClientSecret: os.Getenv("FACEBOOK_CLIENT_SECRET"),
		RedirectURL:  baseURL() + "/auth/facebook/callback",
		Scopes:       []string{"email", "public_profile"},
		Endpoint: oauth2.Endpoint{
			AuthURL:  "https://www.facebook.com/v18.0/dialog/oauth",
			TokenURL: "https://graph.facebook.com/v18.0/oauth/access_token",
		},
	}
}

func lineConfig() *oauth2.Config {
	return &oauth2.Config{
		ClientID:     os.Getenv("LINE_CLIENT_ID"),
		ClientSecret: os.Getenv("LINE_CLIENT_SECRET"),
		RedirectURL:  baseURL() + "/auth/line/callback",
		Scopes:       []string{"profile", "openid", "email"},
		Endpoint: oauth2.Endpoint{
			AuthURL:  "https://access.line.me/oauth2/v2.1/authorize",
			TokenURL: "https://api.line.me/oauth2/v2.1/token",
		},
	}
}

func randomState() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// stateSecret signs OAuth CSRF state tokens. Generated once per process — restarting
// the server invalidates any in-flight login, which is an acceptable tradeoff for
// avoiding a cookie round-trip through the OAuth provider's domain (cookies set right
// before a cross-site redirect get dropped by some browsers' anti-tracking protections,
// e.g. Safari/WebKit ITP and LINE's in-app browser — this broke LINE login in practice).
var stateSecret = func() []byte {
	b := make([]byte, 32)
	rand.Read(b)
	return b
}()

// makeState returns a self-verifying CSRF token: nonce.timestamp.hmac.
// No cookie is needed — the OAuth provider echoes this value back verbatim
// in the callback's "state" query param, and we verify the signature here.
func makeState() string {
	nonce := randomState()
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	payload := nonce + "." + ts
	mac := hmac.New(sha256.New, stateSecret)
	mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))
	return payload + "." + sig
}

func verifyState(state string) bool {
	parts := strings.SplitN(state, ".", 3)
	if len(parts) != 3 {
		return false
	}
	nonce, ts, sig := parts[0], parts[1], parts[2]
	mac := hmac.New(sha256.New, stateSecret)
	mac.Write([]byte(nonce + "." + ts))
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(expected)) {
		return false
	}
	tsInt, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	return time.Now().Unix()-tsInt <= 600 // 10 min expiry
}

// AuthMiddleware validates the session cookie and injects the user into context.
// Returns 401 if not authenticated.
func (h *Handler) AuthMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie("gs_session")
		if err != nil {
			writeError(w, 401, "unauthorized")
			return
		}
		user, err := h.db.GetSessionUser(cookie.Value)
		if err != nil {
			writeError(w, 401, "unauthorized")
			return
		}
		ctx := context.WithValue(r.Context(), userContextKey, user)
		next(w, r.WithContext(ctx))
	}
}

func userFromCtx(r *http.Request) (db.User, bool) {
	u, ok := r.Context().Value(userContextKey).(db.User)
	return u, ok
}

// ─── /auth/me ────────────────────────────────────────────────────────────────

func (h *Handler) handleMe(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie("gs_session")
	if err != nil {
		writeError(w, 401, "unauthorized")
		return
	}
	user, err := h.db.GetSessionUser(cookie.Value)
	if err != nil {
		writeError(w, 401, "unauthorized")
		return
	}
	writeJSON(w, 200, user)
}

// ─── /auth/logout ────────────────────────────────────────────────────────────

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie("gs_session")
	if err == nil {
		h.db.DeleteSession(cookie.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:    "gs_session",
		Value:   "",
		Path:    "/",
		Expires: time.Unix(0, 0),
		MaxAge:  -1,
	})
	http.Redirect(w, r, "/", http.StatusFound)
}

// ─── Google OAuth ─────────────────────────────────────────────────────────────

func (h *Handler) handleGoogleLogin(w http.ResponseWriter, r *http.Request) {
	cfg := googleConfig()
	if cfg.ClientID == "" {
		writeError(w, 503, "Google OAuth not configured")
		return
	}
	http.Redirect(w, r, cfg.AuthCodeURL(makeState(), oauth2.AccessTypeOnline), http.StatusFound)
}

func (h *Handler) handleGoogleCallback(w http.ResponseWriter, r *http.Request) {
	cfg := googleConfig()
	if !verifyState(r.URL.Query().Get("state")) {
		writeError(w, 400, "invalid OAuth state")
		return
	}
	token, err := cfg.Exchange(r.Context(), r.URL.Query().Get("code"))
	if err != nil {
		writeError(w, 400, fmt.Sprintf("token exchange failed: %v", err))
		return
	}
	userInfo, err := fetchGoogleUserInfo(token.AccessToken)
	if err != nil {
		writeError(w, 500, "failed to fetch user info")
		return
	}
	h.finishLogin(w, r, "google", userInfo["id"], userInfo["email"], userInfo["name"], userInfo["picture"])
}

func fetchGoogleUserInfo(accessToken string) (map[string]string, error) {
	req, _ := http.NewRequest("GET", "https://www.googleapis.com/oauth2/v2/userinfo", nil)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var data map[string]any
	json.Unmarshal(body, &data)
	get := func(k string) string {
		if v, ok := data[k]; ok {
			return fmt.Sprint(v)
		}
		return ""
	}
	return map[string]string{
		"id":      get("id"),
		"email":   get("email"),
		"name":    get("name"),
		"picture": get("picture"),
	}, nil
}

// ─── Facebook OAuth ───────────────────────────────────────────────────────────

func (h *Handler) handleFacebookLogin(w http.ResponseWriter, r *http.Request) {
	cfg := facebookConfig()
	if cfg.ClientID == "" {
		writeError(w, 503, "Facebook OAuth not configured")
		return
	}
	http.Redirect(w, r, cfg.AuthCodeURL(makeState(), oauth2.AccessTypeOnline), http.StatusFound)
}

func (h *Handler) handleFacebookCallback(w http.ResponseWriter, r *http.Request) {
	cfg := facebookConfig()
	if !verifyState(r.URL.Query().Get("state")) {
		writeError(w, 400, "invalid OAuth state")
		return
	}
	token, err := cfg.Exchange(r.Context(), r.URL.Query().Get("code"))
	if err != nil {
		writeError(w, 400, fmt.Sprintf("token exchange failed: %v", err))
		return
	}
	userInfo, err := fetchFacebookUserInfo(token.AccessToken)
	if err != nil {
		writeError(w, 500, "failed to fetch user info")
		return
	}
	h.finishLogin(w, r, "facebook", userInfo["id"], userInfo["email"], userInfo["name"], userInfo["picture"])
}

func fetchFacebookUserInfo(accessToken string) (map[string]string, error) {
	url := "https://graph.facebook.com/me?fields=id,email,name,picture.type(large)&access_token=" + accessToken
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var data map[string]any
	json.Unmarshal(body, &data)
	get := func(k string) string {
		if v, ok := data[k]; ok {
			return fmt.Sprint(v)
		}
		return ""
	}
	picture := ""
	if pic, ok := data["picture"].(map[string]any); ok {
		if picData, ok := pic["data"].(map[string]any); ok {
			if url, ok := picData["url"].(string); ok {
				picture = url
			}
		}
	}
	return map[string]string{
		"id":      get("id"),
		"email":   get("email"),
		"name":    get("name"),
		"picture": picture,
	}, nil
}

// ─── LINE OAuth ───────────────────────────────────────────────────────────────

func (h *Handler) handleLineLogin(w http.ResponseWriter, r *http.Request) {
	cfg := lineConfig()
	if cfg.ClientID == "" {
		writeError(w, 503, "LINE OAuth not configured")
		return
	}
	http.Redirect(w, r, cfg.AuthCodeURL(makeState()), http.StatusFound)
}

func (h *Handler) handleLineCallback(w http.ResponseWriter, r *http.Request) {
	cfg := lineConfig()
	if !verifyState(r.URL.Query().Get("state")) {
		writeError(w, 400, "invalid OAuth state")
		return
	}
	token, err := cfg.Exchange(r.Context(), r.URL.Query().Get("code"))
	if err != nil {
		writeError(w, 400, fmt.Sprintf("token exchange failed: %v", err))
		return
	}
	userInfo, err := fetchLINEUserInfo(token.AccessToken)
	if err != nil {
		writeError(w, 500, "failed to fetch user info")
		return
	}
	h.finishLogin(w, r, "line", userInfo["id"], userInfo["email"], userInfo["name"], userInfo["picture"])
}

func fetchLINEUserInfo(accessToken string) (map[string]string, error) {
	req, _ := http.NewRequest("GET", "https://api.line.me/v2/profile", nil)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var data map[string]any
	json.Unmarshal(body, &data)
	get := func(k string) string {
		if v, ok := data[k]; ok {
			return fmt.Sprint(v)
		}
		return ""
	}
	return map[string]string{
		"id":      get("userId"),
		"email":   "",
		"name":    get("displayName"),
		"picture": get("pictureUrl"),
	}, nil
}

// ─── Guest login ────────────────────────────────────────────────────────────

func (h *Handler) handleGuestLogin(w http.ResponseWriter, r *http.Request) {
	h.finishLogin(w, r, "guest", randomState(), "", "訪客", "")
}

// ─── /api/identities ──────────────────────────────────────────────────────────

func (h *Handler) handleIdentities(w http.ResponseWriter, r *http.Request) {
	user, _ := userFromCtx(r)
	ids, err := h.db.ListIdentities(user.ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, ids)
}

func (h *Handler) handleDeleteIdentity(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeError(w, 405, "DELETE only")
		return
	}
	user, _ := userFromCtx(r)
	provider := strings.TrimPrefix(r.URL.Path, "/api/identities/")
	if provider == "" {
		writeError(w, 400, "missing provider")
		return
	}
	count, err := h.db.CountIdentities(user.ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if count <= 1 {
		writeError(w, 400, "至少需保留一個登入方式")
		return
	}
	if err := h.db.DeleteIdentity(user.ID, provider); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ─── Shared login finisher ────────────────────────────────────────────────────

// finishLogin resolves (provider, providerID) to a user account and starts a session.
//
// Three cases:
//  1. This identity is already bound to a user -> log into that account.
//  2. This identity is new, but the browser already has a valid session
//     (e.g. a guest, or someone binding a second provider from settings) ->
//     attach the new identity to the currently logged-in account. If that
//     identity already owns a different (older, separate-login) account,
//     merge that account's data into the current one instead of switching
//     into it — otherwise "綁定" would silently log the user into their old
//     account and hide whatever they'd built up under the current session.
//  3. Otherwise -> create a brand-new account.
func (h *Handler) finishLogin(w http.ResponseWriter, r *http.Request, provider, providerID, email, name, avatarURL string) {
	existingUserID, err := h.db.FindIdentityUser(provider, providerID)
	if err != nil {
		writeError(w, 500, "lookup failed: "+err.Error())
		return
	}

	var cur db.User
	var loggedIn bool
	if cookie, cerr := r.Cookie("gs_session"); cerr == nil {
		if u, uerr := h.db.GetSessionUser(cookie.Value); uerr == nil {
			cur, loggedIn = u, true
		}
	}

	targetUserID := existingUserID
	if loggedIn {
		switch {
		case existingUserID == "":
			// New identity, already logged in -> bind it to the current account.
			if err := h.db.LinkIdentity(cur.ID, provider, providerID, email, name, avatarURL); err != nil {
				writeError(w, 500, "failed to link account: "+err.Error())
				return
			}
			targetUserID = cur.ID
		case existingUserID != cur.ID:
			// Identity belongs to a different, separate account -> merge it
			// into the current session's account rather than switching login.
			if err := h.db.MergeUsers(cur.ID, existingUserID); err != nil {
				writeError(w, 500, "failed to merge accounts: "+err.Error())
				return
			}
			if err := h.db.LinkIdentity(cur.ID, provider, providerID, email, name, avatarURL); err != nil {
				writeError(w, 500, "failed to link account: "+err.Error())
				return
			}
			targetUserID = cur.ID
		}
	}

	if targetUserID == "" {
		user, err := h.db.CreateUserWithIdentity(provider, providerID, email, name, avatarURL)
		if err != nil {
			writeError(w, 500, "failed to save user: "+err.Error())
			return
		}
		targetUserID = user.ID
	}

	// Assign any pre-existing unowned children to this user (first-login migration)
	h.db.ClaimUnownedChildren(targetUserID)

	token, err := h.db.CreateSession(targetUserID)
	if err != nil {
		writeError(w, 500, "failed to create session")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "gs_session",
		Value:    token,
		Path:     "/",
		MaxAge:   30 * 24 * 3600,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/", http.StatusFound)
}
