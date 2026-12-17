package handler

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jimweng/growsmart/internal/db"
)

// These tests need a disposable Postgres. Run them with `make test`; without
// GROWSMART_TEST_DB_PORT they are skipped. The database name is fixed to
// growsmart_test so they can never run against real data.

// fakeOAuth answers the providers' token and profile endpoints, so callbacks can
// run end to end. The OAuth code is used as the access token and provider user ID.
type fakeOAuth struct{}

func (fakeOAuth) RoundTrip(r *http.Request) (*http.Response, error) {
	var body string
	if r.Method == http.MethodPost {
		r.ParseForm()
		b, _ := json.Marshal(map[string]any{
			"access_token": r.PostForm.Get("code"), "token_type": "Bearer", "expires_in": 3600,
		})
		body = string(b)
	} else {
		id := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if id == "" {
			id = r.URL.Query().Get("access_token")
		}
		b, _ := json.Marshal(map[string]any{"id": id, "userId": id, "name": "n", "displayName": "n"})
		body = string(b)
	}
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}, nil
}

func newServer(t *testing.T) http.Handler {
	t.Helper()
	port := os.Getenv("GROWSMART_TEST_DB_PORT")
	if port == "" {
		t.Skip("GROWSMART_TEST_DB_PORT not set; run `make test`")
	}
	t.Setenv("DATABASE_URL", "") // it would override the test database below
	t.Setenv("DB_HOST", "127.0.0.1")
	t.Setenv("DB_PORT", port)
	t.Setenv("DB_USER", "growsmart")
	t.Setenv("DB_PASSWORD", "growsmart")
	t.Setenv("DB_NAME", "growsmart_test")
	for _, p := range []string{"GOOGLE", "FACEBOOK", "LINE"} {
		t.Setenv(p+"_CLIENT_ID", "test")
		t.Setenv(p+"_CLIENT_SECRET", "test")
	}
	database, err := db.Connect()
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	orig := http.DefaultTransport
	http.DefaultTransport = fakeOAuth{}
	t.Cleanup(func() { http.DefaultTransport = orig })

	mux := http.NewServeMux()
	New(database).Register(mux)
	return mux
}

func do(srv http.Handler, method, path, session, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if session != "" {
		req.AddCookie(&http.Cookie{Name: "gs_session", Value: session})
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func sessionOf(rec *httptest.ResponseRecorder) string {
	for _, c := range rec.Result().Cookies() {
		if c.Name == "gs_session" {
			return c.Value
		}
	}
	return ""
}

func guest(t *testing.T, srv http.Handler) string {
	t.Helper()
	s := sessionOf(do(srv, "GET", "/auth/guest", "", ""))
	if s == "" {
		t.Fatal("guest login returned no session")
	}
	return s
}

func startOAuth(t *testing.T, srv http.Handler, provider, session string) string {
	t.Helper()
	rec := do(srv, "GET", "/auth/"+provider, session, "")
	u, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || u.Query().Get("state") == "" {
		t.Fatalf("no OAuth state in redirect: %d %s", rec.Code, rec.Body)
	}
	return u.Query().Get("state")
}

func callback(srv http.Handler, provider, state, session, providerUser string) *httptest.ResponseRecorder {
	q := url.Values{"state": {state}, "code": {providerUser}}
	return do(srv, "GET", "/auth/"+provider+"/callback?"+q.Encode(), session, "")
}

func providers(t *testing.T, srv http.Handler, session string) string {
	t.Helper()
	rec := do(srv, "GET", "/api/identities", session, "")
	if rec.Code != 200 {
		t.Fatalf("list identities: %d %s", rec.Code, rec.Body)
	}
	var ids []db.Identity
	if err := json.Unmarshal(rec.Body.Bytes(), &ids); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, i := range ids {
		names = append(names, i.Provider)
	}
	return strings.Join(names, ",")
}

func userID(t *testing.T, srv http.Handler, session string) string {
	t.Helper()
	var u db.User
	if err := json.Unmarshal(do(srv, "GET", "/auth/me", session, "").Body.Bytes(), &u); err != nil || u.ID == "" {
		t.Fatalf("no user for session: %v", err)
	}
	return u.ID
}

func createID(t *testing.T, srv http.Handler, path, session, body string) string {
	t.Helper()
	rec := do(srv, "POST", path, session, body)
	var v struct{ ID string }
	json.Unmarshal(rec.Body.Bytes(), &v)
	if rec.Code != 201 || v.ID == "" {
		t.Fatalf("POST %s: %d %s", path, rec.Code, rec.Body)
	}
	return v.ID
}

const (
	childBody       = `{"name":"c","gender":"male","birthDate":"2020-01-01"}`
	measurementBody = `{"date":"2026-01-01","height":110,"weight":20}`
	visionBody      = `{"date":"2026-01-01","leftSph":-1}`
)

func TestChildDataIsOnlyAvailableToItsOwner(t *testing.T) {
	srv := newServer(t)
	owner, stranger := guest(t, srv), guest(t, srv)
	base := "/api/children/" + createID(t, srv, "/api/children", owner, childBody)
	m := createID(t, srv, base+"/measurements", owner, measurementBody)
	v := createID(t, srv, base+"/vision", owner, visionBody)

	reqs := []struct {
		method, path, body string
		ownerCode          int
	}{
		{"GET", "/measurements", "", 200},
		{"POST", "/measurements", measurementBody, 201},
		{"GET", "/vision", "", 200},
		{"POST", "/vision", visionBody, 201},
		{"GET", "/ai-history", "", 200},
		{"DELETE", "/measurements/" + m, "", 204},
		{"DELETE", "/vision/" + v, "", 204},
	}
	for _, r := range reqs {
		if rec := do(srv, r.method, base+r.path, stranger, r.body); rec.Code != 404 {
			t.Errorf("stranger %s %s: got %d, want 404", r.method, r.path, rec.Code)
		}
	}
	if t.Failed() {
		return // the stranger may have deleted the rows the owner needs
	}
	for _, r := range reqs {
		if rec := do(srv, r.method, base+r.path, owner, r.body); rec.Code != r.ownerCode {
			t.Errorf("owner %s %s: got %d, want %d: %s", r.method, r.path, rec.Code, r.ownerCode, rec.Body)
		}
	}
}

func TestCallbackCannotLinkToASessionThatDidNotStartIt(t *testing.T) {
	srv := newServer(t)
	for _, p := range []string{"google", "facebook", "line"} {
		for name, attacker := range map[string]string{"logged-in attacker": guest(t, srv), "anonymous attacker": ""} {
			t.Run(p+"/"+name, func(t *testing.T) {
				victim := guest(t, srv)
				state := startOAuth(t, srv, p, attacker)
				rec := callback(srv, p, state, victim, "attacker-"+victim[:12])
				if rec.Code != 400 {
					t.Errorf("got %d, want 400", rec.Code)
				}
				if got := providers(t, srv, victim); got != "guest" {
					t.Errorf("victim identities = %s, want guest only", got)
				}
			})
		}
	}
}

func TestCallbackLinksToTheSessionThatStartedIt(t *testing.T) {
	srv := newServer(t)
	for _, p := range []string{"google", "facebook", "line"} {
		s := guest(t, srv)
		rec := callback(srv, p, startOAuth(t, srv, p, s), s, "link-"+s[:12])
		if rec.Code != 302 {
			t.Fatalf("%s: got %d: %s", p, rec.Code, rec.Body)
		}
		if got := providers(t, srv, s); got != "guest,"+p {
			t.Errorf("%s: identities = %s", p, got)
		}
	}
}

// In-app browsers may return from the provider in a different browser, without
// the session cookie. That must still log in, but not touch the first account.
func TestCallbackWithoutSessionLogsInSeparately(t *testing.T) {
	srv := newServer(t)
	s := guest(t, srv)
	for name, startSession := range map[string]string{"started logged out": "", "session lost on the way": s} {
		t.Run(name, func(t *testing.T) {
			rec := callback(srv, "line", startOAuth(t, srv, "line", startSession), "", "new-"+name+s[:12])
			got := sessionOf(rec)
			if rec.Code != 302 || got == "" {
				t.Fatalf("login failed: %d %s", rec.Code, rec.Body)
			}
			if userID(t, srv, got) == userID(t, srv, s) {
				t.Error("logged into the account that started the flow")
			}
		})
	}
}

func TestTamperedStateIsRejected(t *testing.T) {
	srv := newServer(t)
	state := startOAuth(t, srv, "google", "")
	for _, bad := range []string{"", "x", "0" + state, state + "0"} {
		if rec := callback(srv, "google", bad, "", "tamper"); rec.Code != 400 {
			t.Errorf("state %q: got %d, want 400", bad, rec.Code)
		}
	}
}

func TestGuestLoginKeepsAnExistingSession(t *testing.T) {
	srv := newServer(t)
	s := guest(t, srv)
	if rec := do(srv, "GET", "/auth/guest", s, ""); rec.Code != 302 {
		t.Fatalf("got %d, want 302", rec.Code)
	}
	if got := providers(t, srv, s); got != "guest" {
		t.Errorf("identities = %s, want a single guest", got)
	}
}

// Children without an owner (from before accounts existed) must never be handed
// to whoever happens to log in next.
func TestLoginDoesNotClaimUnownedChildren(t *testing.T) {
	srv := newServer(t)
	pool, err := sql.Open("postgres", "host=127.0.0.1 port="+os.Getenv("GROWSMART_TEST_DB_PORT")+
		" user=growsmart password=growsmart dbname=growsmart_test sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var id string
	if err := pool.QueryRow(`INSERT INTO children (name, gender, birth_date)
		VALUES ('unowned', 'male', '2020-01-01') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(`DELETE FROM children WHERE id=$1`, id)

	rec := do(srv, "GET", "/api/children", guest(t, srv), "")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), id) {
		t.Fatalf("guest received an unowned child: %d %s", rec.Code, rec.Body)
	}
	var owner sql.NullString
	if err := pool.QueryRow(`SELECT user_id FROM children WHERE id=$1`, id).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if owner.Valid {
		t.Fatalf("login assigned the unowned child to %s", owner.String)
	}
}
