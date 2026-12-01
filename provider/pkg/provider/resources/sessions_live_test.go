//go:build dexlive

package resources

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	api "github.com/dexidp/dex/api/v2"
	"github.com/pulumi/pulumi-go-provider/integration"
	"github.com/pulumi/pulumi/sdk/v3/go/property"
)

// =============================================================================
// Sessions and logout through Dex (v2.46 with sessions)
//
// The client fields for sessions and logout only take effect when Dex runs
// with sessions (the DEX_SESSIONS_ENABLED=true feature flag and a sessions
// block in its config), and only browser logins show them. These tests run
// against a second Dex with sessions (test/dex/sessions.yaml), so that the
// other suites keep running against a Dex without them, and log in through
// the authorization code flow over HTTP with a cookie jar, through the LDAP
// connector's login form.
//
//	DEX_SESSIONS_HOST             the sessions Dex's gRPC API, e.g. 127.0.0.1:5559
//	DEX_SESSIONS_ISSUER           its issuer URL, e.g. http://127.0.0.1:5558/dex
//	LDAP_LIVE_TLS_HOST, LDAP_LIVE_CA  the LDAPS server as Dex sees it, and its CA
//	                              (see ldap_login_live_test.go)
//	DEX_SESSIONS_RECEIVER_LISTEN  where the tests receive back-channel logout
//	                              tokens (default 127.0.0.1:0)
//	DEX_SESSIONS_RECEIVER_HOST    the host name under which Dex reaches that
//	                              address (default 127.0.0.1)
//
// Run with: go test ./pkg/... -tags=dexlive -run Sessions
// =============================================================================

// sessionsConnector is the LDAP connector the tests log in with; the sessions
// Dex names it as its password connector.
const sessionsConnector = "ldap-login"

// browserRedirectURI is where Dex sends the browser after a login. Nothing
// listens there: the browser stops at the redirect and reads the code.
const browserRedirectURI = "http://127.0.0.1/callback"

type sessionsEnv struct {
	issuer string
	s      integration.Server
	raw    api.DexClient
}

// sessionsEnvFrom connects to the sessions Dex and creates the LDAP connector
// for the test.
func sessionsEnvFrom(t *testing.T) sessionsEnv {
	t.Helper()
	host, issuer := os.Getenv("DEX_SESSIONS_HOST"), os.Getenv("DEX_SESSIONS_ISSUER")
	ldapHost, caFile := os.Getenv("LDAP_LIVE_TLS_HOST"), os.Getenv("LDAP_LIVE_CA")
	if host == "" || issuer == "" || ldapHost == "" || caFile == "" {
		if os.Getenv("CI") == "true" {
			t.Fatal("the session tests need DEX_SESSIONS_HOST, DEX_SESSIONS_ISSUER, LDAP_LIVE_TLS_HOST and LDAP_LIVE_CA")
		}
		t.Skip("DEX_SESSIONS_HOST, DEX_SESSIONS_ISSUER, LDAP_LIVE_TLS_HOST or LDAP_LIVE_CA is not set")
	}
	ca, err := os.ReadFile(caFile) //nolint:gosec // G703: the path is set by whoever runs the tests
	if err != nil {
		t.Fatalf("LDAP_LIVE_CA: %v", err)
	}
	env := sessionsEnv{issuer: issuer, s: providerAt(t, host), raw: rawDexAt(t, host)}
	if v, err := env.raw.GetVersion(t.Context(), &api.VersionReq{}); err != nil || v.GetApi() < 4 {
		t.Fatalf("the sessions Dex must be v2.46 or later: API %d (err %v)", v.GetApi(), err)
	}

	// A connector left by an interrupted run would make the create fail.
	_, _ = env.raw.DeleteConnector(t.Context(), &api.DeleteConnectorReq{Id: sessionsConnector}) //nolint:errcheck // nothing to delete is fine
	conn := &ldapConnectorUnderTest{s: env.s}
	conn.apply(t, ldapProgram(ldapLoginEnv{connectorID: sessionsConnector}, map[string]property.Value{
		"host": str(ldapHost), "rootCaPem": str(string(ca)), "bindDn": str(ldapBindDN), "bindPassword": str(ldapBindPassword),
	}))
	t.Cleanup(func() {
		_, _ = env.raw.DeleteConnector(context.Background(), &api.DeleteConnectorReq{Id: sessionsConnector}) //nolint:errcheck // best-effort cleanup
	})
	return env
}

// browser is one browser: a cookie jar that keeps Dex's session cookie.
type browser struct {
	issuer string
	http   *http.Client
}

func newBrowser(t *testing.T, issuer string) *browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &browser{issuer: issuer, http: &http.Client{
		Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

type page struct {
	status   int
	location string
	body     string
	url      *url.URL
}

func (b *browser) do(t *testing.T, method, target string, form url.Values) page {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(t.Context(), method, target, body)
	if err != nil {
		t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := b.http.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, req.URL.Path, err)
	}
	defer resp.Body.Close() //nolint:errcheck // read-only response body
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return page{status: resp.StatusCode, location: resp.Header.Get("Location"), body: string(data), url: req.URL}
}

// authorize starts an authorization request for clientID through the LDAP
// connector and follows Dex until it redirects to the client. If Dex shows its
// login form, it logs in as alice, or stops there when login is false. It
// returns the authorization code ("" when it stopped at the form) and whether
// Dex showed the form.
func (b *browser) authorize(t *testing.T, clientID string, login bool) (code string, loginShown bool) {
	t.Helper()
	q := url.Values{"client_id": {clientID}, "redirect_uri": {browserRedirectURI}, "response_type": {"code"},
		"scope": {"openid email offline_access"}, "state": {"browser-state"}}
	method, next, form := http.MethodGet, b.issuer+"/auth/"+sessionsConnector+"?"+q.Encode(), url.Values(nil)
	for range 10 {
		pg := b.do(t, method, next, form)
		switch {
		case pg.status/100 == 3:
			loc, err := pg.url.Parse(pg.location)
			if err != nil {
				t.Fatalf("redirect to %q: %v", pg.location, err)
			}
			if strings.HasPrefix(loc.String(), browserRedirectURI) {
				if e := loc.Query().Get("error"); e != "" {
					t.Fatalf("authorization for %s: %s: %s", clientID, e, loc.Query().Get("error_description"))
				}
				return loc.Query().Get("code"), loginShown
			}
			method, next, form = http.MethodGet, loc.String(), nil
		case pg.status == http.StatusOK && strings.Contains(pg.body, `name="password"`):
			if loginShown {
				t.Fatalf("Dex showed the login form again: the login as alice failed")
			}
			loginShown = true
			if !login {
				return "", true
			}
			// The form posts back to the URL that showed it.
			method, next, form = http.MethodPost, pg.url.String(), url.Values{"login": {"alice"}, "password": {"alice-synthetic-password"}}
		default:
			t.Fatalf("authorization for %s: HTTP %d at %s", clientID, pg.status, pg.url.Path)
		}
	}
	t.Fatalf("authorization for %s: too many redirects", clientID)
	return "", false
}

// login logs in to clientID through the login form and returns the tokens.
func (b *browser) login(t *testing.T, clientID string) tokenResponse {
	t.Helper()
	code, shown := b.authorize(t, clientID, true)
	if !shown {
		t.Fatalf("Dex logged in to %s without showing the login form", clientID)
	}
	return b.exchange(t, clientID, code)
}

func (b *browser) exchange(t *testing.T, clientID, code string) tokenResponse {
	t.Helper()
	tok := ldapLoginEnv{issuer: b.issuer}.token(t, clientID, url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {browserRedirectURI},
	})
	if tok.status != http.StatusOK || tok.IDToken == "" {
		t.Fatalf("code exchange for %s: HTTP %d %s %s", clientID, tok.status, tok.Error, tok.Description)
	}
	return tok
}

// logout sends an RP-initiated logout with the ID token as hint, and
// post_logout_redirect_uri when set, and returns Dex's answer.
func (b *browser) logout(t *testing.T, idToken, postLogoutRedirectURI string) page {
	t.Helper()
	q := url.Values{"id_token_hint": {idToken}, "state": {"logout-state"}}
	if postLogoutRedirectURI != "" {
		q.Set("post_logout_redirect_uri", postLogoutRedirectURI)
	}
	return b.do(t, http.MethodGet, b.issuer+"/logout?"+q.Encode(), nil)
}

// jwtClaims decodes the claims of a JWT without verifying it: the tests read
// what Dex put in, they do not test Dex's signatures.
func jwtClaims(t *testing.T, token string) map[string]any {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("JWT has %d parts", len(parts))
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	claims := map[string]any{}
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatal(err)
	}
	return claims
}

// backchannelReceiver records the logout tokens Dex posts, by path.
type backchannelReceiver struct {
	base string
	mu   sync.Mutex
	got  map[string][]string
}

func startBackchannelReceiver(t *testing.T) *backchannelReceiver {
	t.Helper()
	listen, host := os.Getenv("DEX_SESSIONS_RECEIVER_LISTEN"), os.Getenv("DEX_SESSIONS_RECEIVER_HOST")
	if listen == "" {
		listen = "127.0.0.1:0"
	}
	if host == "" {
		host = "127.0.0.1"
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		t.Fatalf("back-channel receiver: %v", err)
	}
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	r := &backchannelReceiver{base: "http://" + net.JoinHostPort(host, port), got: map[string][]string{}}
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost || req.ParseForm() != nil {
			http.Error(w, "want a form POST", http.StatusBadRequest)
			return
		}
		r.mu.Lock()
		r.got[req.URL.Path] = append(r.got[req.URL.Path], req.PostForm.Get("logout_token"))
		r.mu.Unlock()
	})}
	go srv.Serve(ln) //nolint:errcheck // ends with Close
	t.Cleanup(func() { _ = srv.Close() })
	return r
}

// uri is the back-channel logout URI for name.
func (r *backchannelReceiver) uri(name string) string { return r.base + "/" + name }

func (r *backchannelReceiver) received(name string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.got["/"+name]...)
}

// waitFor waits until n logout tokens arrived for name, or ten seconds:
// Dex posts them in the background after the logout.
func (r *backchannelReceiver) waitFor(t *testing.T, name string, n int) []string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		got := r.received(name)
		if len(got) >= n || time.Now().After(deadline) {
			return got
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// The helpers themselves, against the sessions Dex: a browser login, a session
// that a second authorization reuses, logout, and a back-channel logout token
// that reaches the receiver. The back-channel URI is set directly in Dex here.
func TestSessions_BrowserFlow(t *testing.T) {
	env := sessionsEnvFrom(t)
	receiver := startBackchannelReceiver(t)
	clientID := liveID("browser")
	t.Cleanup(func() {
		_, _ = env.raw.DeleteClient(context.Background(), &api.DeleteClientReq{Id: clientID}) //nolint:errcheck // best-effort cleanup
	})
	if _, err := env.raw.CreateClient(t.Context(), &api.CreateClientReq{Client: &api.Client{
		Id: clientID, Secret: ldapClientSecret, Name: "Browser flow", RedirectUris: []string{browserRedirectURI},
		BackchannelLogoutUri: receiver.uri(clientID),
	}}); err != nil {
		t.Fatal(err)
	}

	b := newBrowser(t, env.issuer)
	tok := b.login(t, clientID)
	sid, ok := jwtClaims(t, tok.IDToken)["sid"].(string)
	if !ok || sid == "" || tok.RefreshToken == "" {
		t.Fatalf("browser login: sid %q, refresh token issued %v; want both", sid, tok.RefreshToken != "")
	}
	if code, shown := b.authorize(t, clientID, false); shown || code == "" {
		t.Errorf("second authorization in the same browser: login form shown %v; want the session reused", shown)
	}
	if _, shown := newBrowser(t, env.issuer).authorize(t, clientID, false); !shown {
		t.Error("control: a new browser was not shown the login form")
	}

	if pg := b.logout(t, tok.IDToken, ""); pg.status != http.StatusOK {
		t.Errorf("logout: HTTP %d", pg.status)
	}
	got := receiver.waitFor(t, clientID, 1)
	if len(got) != 1 {
		t.Fatalf("back-channel: %d logout tokens, want 1 (is the receiver reachable from Dex?)", len(got))
	}
	if claims := jwtClaims(t, got[0]); claims["aud"] != clientID || claims["sid"] != sid {
		t.Errorf("logout token: aud %v, sid %v; want %s and the login's sid", claims["aud"], claims["sid"], clientID)
	}
	if _, shown := b.authorize(t, clientID, false); !shown {
		t.Error("after logout the browser was not shown the login form")
	}
}
