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
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	api "github.com/dexidp/dex/api/v2"
	p "github.com/pulumi/pulumi-go-provider"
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

// tokens is the token endpoint of the sessions Dex.
func (env sessionsEnv) tokens() ldapLoginEnv { return ldapLoginEnv{issuer: env.issuer} }

// sessionsClient is a client managed through the provider: the first apply
// creates it, later ones update it.
type sessionsClient struct {
	env           sessionsEnv
	id            string
	inputs, state property.Map
}

func (env sessionsEnv) newClient(t *testing.T, name string) *sessionsClient {
	t.Helper()
	c := &sessionsClient{env: env, id: liveID(name)}
	t.Cleanup(func() {
		_, _ = env.raw.DeleteClient(context.Background(), &api.DeleteClientReq{Id: c.id}) //nolint:errcheck // best-effort cleanup
	})
	return c
}

// apply checks, previews and applies the program with the given inputs on top
// of a confidential client that redirects to browserRedirectURI.
func (c *sessionsClient) apply(t *testing.T, extra map[string]property.Value) {
	t.Helper()
	urn := testURN("dex:resources:Client")
	program := accessClientProgram(c.id, with(map[string]property.Value{"redirectUris": strs(browserRedirectURI)}, extra))
	checked, err := c.env.s.Check(p.CheckRequest{Urn: urn, State: c.inputs, Inputs: program})
	if err != nil || len(checked.Failures) > 0 {
		t.Fatalf("Check: %v %v", err, checked.Failures)
	}
	if c.inputs.Len() == 0 {
		created, err := c.env.s.Create(p.CreateRequest{Urn: urn, Properties: checked.Inputs})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		c.state = created.Properties
	} else {
		updated, err := c.env.s.Update(p.UpdateRequest{ID: c.id, Urn: urn, State: c.state, OldInputs: c.inputs, Inputs: checked.Inputs})
		if err != nil {
			t.Fatalf("Update: %v", err)
		}
		c.state = updated.Properties
	}
	c.inputs = checked.Inputs
}

// stored is the client as Dex has it.
func (c *sessionsClient) stored(t *testing.T) *api.Client {
	t.Helper()
	got, err := c.env.raw.GetClient(t.Context(), &api.GetClientReq{Id: c.id})
	if err != nil {
		t.Fatalf("GetClient %s: %v", c.id, err)
	}
	return got.GetClient()
}

// browser is one browser: a cookie jar that keeps Dex's session cookie. It
// logs in through connector (the LDAP connector unless set) as user (alice
// from test/ldap/seed.ldif unless set), with the password user +
// "-synthetic-password". It approves a consent screen only when
// approveConsent is set; otherwise one fails the test.
type browser struct {
	issuer         string
	http           *http.Client
	user           string
	connector      string
	approveConsent bool
}

func newBrowser(t *testing.T, issuer string) *browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &browser{issuer: issuer, user: "alice", connector: sessionsConnector, http: &http.Client{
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

// authorize starts an authorization request for clientID through b.connector
// and follows Dex, and any upstream provider it redirects to, until Dex
// redirects to the client. If a login form appears, it logs in as b.user, or
// stops there when login is false. It returns the authorization code ("" when
// it stopped at the form) and whether a login form appeared.
func (b *browser) authorize(t *testing.T, clientID string, login bool) (code string, loginShown bool) {
	t.Helper()
	return b.authorizeWith(t, clientID, login, nil)
}

// authorizeWith is authorize with extra authorization request parameters.
func (b *browser) authorizeWith(t *testing.T, clientID string, login bool, extra url.Values) (code string, loginShown bool) {
	t.Helper()
	f := b.follow(t, clientID, login, extra)
	if f.failed != nil {
		t.Fatalf("authorization for %s: HTTP %d at %s", clientID, f.failed.status, f.failed.url.Path)
	}
	return f.code, f.loginShown
}

// flow is where an authorization request ended.
type flow struct {
	code       string
	loginShown bool
	// upstream is the first request to another host than Dex's: the
	// authorization request a connector sends to its upstream provider.
	upstream *url.URL
	// failed is the page where the flow stopped with an error.
	failed *page
}

// follow runs an authorization request like authorizeWith, but returns where
// it ended instead of failing the test on an error page.
func (b *browser) follow(t *testing.T, clientID string, login bool, extra url.Values) flow {
	t.Helper()
	q := url.Values{"client_id": {clientID}, "redirect_uri": {browserRedirectURI}, "response_type": {"code"},
		"scope": {"openid email offline_access"}, "state": {"browser-state"}}
	for k, v := range extra {
		q[k] = v
	}
	issuer, err := url.Parse(b.issuer)
	if err != nil {
		t.Fatal(err)
	}
	var f flow
	method, next, form := http.MethodGet, b.issuer+"/auth/"+b.connector+"?"+q.Encode(), url.Values(nil)
	for range 20 {
		pg := b.do(t, method, next, form)
		if f.upstream == nil && pg.url.Host != issuer.Host {
			f.upstream = pg.url
		}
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
				f.code = loc.Query().Get("code")
				return f
			}
			method, next, form = http.MethodGet, loc.String(), nil
		case pg.status == http.StatusOK && strings.Contains(pg.body, `name="password"`):
			if f.loginShown {
				t.Fatalf("Dex showed the login form again: the login as %s failed", b.user)
			}
			f.loginShown = true
			if !login {
				return f
			}
			// The form posts back to the URL that showed it.
			method, next, form = http.MethodPost, pg.url.String(), url.Values{"login": {b.user}, "password": {b.user + "-synthetic-password"}}
		case pg.status == http.StatusOK && strings.Contains(pg.body, `name="approval"`):
			// Dex asks for consent unless its config sets skipApprovalScreen.
			if !b.approveConsent {
				t.Fatalf("authorization for %s: unexpected consent screen at %s", clientID, pg.url.Path)
			}
			req := approvalRequest.FindStringSubmatch(pg.body)
			if req == nil {
				t.Fatalf("authorization for %s: consent screen without a request ID", clientID)
			}
			method, next, form = http.MethodPost, pg.url.String(), url.Values{"req": {req[1]}, "approval": {"approve"}}
		default:
			f.failed = &pg
			return f
		}
	}
	t.Fatalf("authorization for %s: too many redirects", clientID)
	return f
}

// approvalRequest finds the authorization request ID in Dex's consent screen.
var approvalRequest = regexp.MustCompile(`name="req" value="([^"]+)"`)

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

// refreshTokenLifetime: a browser login's refresh token ends with the session
// under "session" and keeps working under "standalone"; a password-grant
// token has no session and keeps working under "session".
func TestSessions_RefreshTokenLifetime(t *testing.T) {
	env := sessionsEnvFrom(t)

	t.Run("session: refused after logout", func(t *testing.T) {
		c := env.newClient(t, "lifetime-session")
		c.apply(t, map[string]property.Value{"refreshTokenLifetime": str("session")})
		if got := c.stored(t).GetRefreshTokenLifetime(); got != "session" {
			t.Fatalf("Dex stores %q", got)
		}
		b := newBrowser(t, env.issuer)
		tok := b.login(t, c.id)
		refreshed := env.tokens().refreshGrant(t, c.id, tok.RefreshToken)
		if refreshed.status != http.StatusOK || refreshed.RefreshToken == "" {
			t.Fatalf("refresh while the session is alive: HTTP %d %s %s", refreshed.status, refreshed.Error, refreshed.Description)
		}
		if pg := b.logout(t, tok.IDToken, ""); pg.status != http.StatusOK {
			t.Fatalf("logout: HTTP %d", pg.status)
		}
		// Logout revokes the tokens of session-bound clients, so the refresh
		// meets a token that no longer exists.
		const revoked = "Refresh token is invalid or has already been claimed by another client."
		after := env.tokens().refreshGrant(t, c.id, refreshed.RefreshToken)
		if after.status != http.StatusBadRequest || after.Error != "invalid_grant" || after.Description != revoked {
			t.Errorf("refresh after logout: HTTP %d %s %q, want invalid_grant %q", after.status, after.Error, after.Description, revoked)
		}
	})

	// A session that ends without a logout leaves the token in place: here
	// another user logs in in the same browser, which replaces alice's session.
	// Dex then refuses the token because of its session.
	t.Run("session: refused after the session ended", func(t *testing.T) {
		c := env.newClient(t, "lifetime-ended")
		c.apply(t, map[string]property.Value{"refreshTokenLifetime": str("session")})
		b := newBrowser(t, env.issuer)
		tok := b.login(t, c.id)
		b.user = "bob"
		if _, shown := b.authorizeWith(t, c.id, true, url.Values{"prompt": {"login"}}); !shown {
			t.Fatal("prompt=login did not show the login form")
		}
		const ended = "The session this refresh token belongs to has ended."
		after := env.tokens().refreshGrant(t, c.id, tok.RefreshToken)
		if after.status != http.StatusBadRequest || after.Error != "invalid_grant" || after.Description != ended {
			t.Errorf("refresh after the session ended: HTTP %d %s %q, want invalid_grant %q", after.status, after.Error, after.Description, ended)
		}

		// Control: the same sequence under standalone keeps the token.
		s := env.newClient(t, "lifetime-ended-standalone")
		s.apply(t, map[string]property.Value{"refreshTokenLifetime": str("standalone")})
		b2 := newBrowser(t, env.issuer)
		tok = b2.login(t, s.id)
		b2.user = "bob"
		b2.authorizeWith(t, s.id, true, url.Values{"prompt": {"login"}})
		if r := env.tokens().refreshGrant(t, s.id, tok.RefreshToken); r.status != http.StatusOK {
			t.Errorf("control under standalone: HTTP %d %s %q", r.status, r.Error, r.Description)
		}
	})

	t.Run("standalone: works after logout", func(t *testing.T) {
		c := env.newClient(t, "lifetime-standalone")
		c.apply(t, map[string]property.Value{"refreshTokenLifetime": str("standalone")})
		b := newBrowser(t, env.issuer)
		tok := b.login(t, c.id)
		if pg := b.logout(t, tok.IDToken, ""); pg.status != http.StatusOK {
			t.Fatalf("logout: HTTP %d", pg.status)
		}
		if after := env.tokens().refreshGrant(t, c.id, tok.RefreshToken); after.status != http.StatusOK || after.RefreshToken == "" {
			t.Errorf("refresh after logout: HTTP %d %s %q, want a new token", after.status, after.Error, after.Description)
		}
	})

	t.Run("session: a password-grant token keeps refreshing", func(t *testing.T) {
		c := env.newClient(t, "lifetime-password")
		c.apply(t, map[string]property.Value{"refreshTokenLifetime": str("session")})
		tok := env.tokens().passwordGrant(t, c.id, "openid email offline_access")
		if tok.status != http.StatusOK || tok.RefreshToken == "" {
			t.Fatalf("password grant: HTTP %d %s %q", tok.status, tok.Error, tok.Description)
		}
		rt := tok.RefreshToken
		for i := range 2 {
			r := env.tokens().refreshGrant(t, c.id, rt)
			if r.status != http.StatusOK || r.RefreshToken == "" {
				t.Fatalf("refresh %d: HTTP %d %s %q", i+1, r.status, r.Error, r.Description)
			}
			rt = r.RefreshToken
		}
	})
}

// postLogoutRedirectUris: Dex redirects only to a registered URI, and follows
// the list when it changes.
func TestSessions_PostLogoutRedirectUris(t *testing.T) {
	env := sessionsEnvFrom(t)
	const first, second = "http://127.0.0.1/signed-out", "http://127.0.0.1/goodbye"
	const unregistered = "Unregistered post_logout_redirect_uri."

	c := env.newClient(t, "post-logout")
	c.apply(t, map[string]property.Value{"postLogoutRedirectUris": strs(first)})
	b := newBrowser(t, env.issuer)
	tok := b.login(t, c.id)

	if pg := b.logout(t, tok.IDToken, second); pg.status != http.StatusBadRequest || !strings.Contains(pg.body, unregistered) {
		t.Errorf("logout to an unregistered URI: HTTP %d, want 400 with %q", pg.status, unregistered)
	}
	pg := b.logout(t, tok.IDToken, first)
	if pg.status != http.StatusFound || pg.location != first+"?state=logout-state" {
		t.Errorf("logout to the registered URI: HTTP %d, Location %q", pg.status, pg.location)
	}

	c.apply(t, map[string]property.Value{"postLogoutRedirectUris": strs(second)})
	if got := c.stored(t).GetPostLogoutRedirectUris(); strings.Join(got, ",") != second {
		t.Fatalf("Dex stores %v after the change", got)
	}
	tok = b.login(t, c.id)
	if pg := b.logout(t, tok.IDToken, first); pg.status != http.StatusBadRequest || !strings.Contains(pg.body, unregistered) {
		t.Errorf("logout to the URI removed from the list: HTTP %d, want 400 with %q", pg.status, unregistered)
	}
	if pg := b.logout(t, tok.IDToken, second); pg.status != http.StatusFound || pg.location != second+"?state=logout-state" {
		t.Errorf("logout to the new URI: HTTP %d, Location %q", pg.status, pg.location)
	}
	if got, _ := stringsOf(liveGetClient(t, env.s, c.id), "postLogoutRedirectUris"); strings.Join(got, ",") != second {
		t.Errorf("getClient: postLogoutRedirectUris = %v", got)
	}
}

// backchannelLogoutUri: after a browser login and logout Dex posts exactly one
// logout token for the client, none after the URI is cleared with "", and
// none for a client without the field. A control client in the same session
// always has a URI: its token shows that Dex has sent its notifications.
func TestSessions_BackchannelLogoutUri(t *testing.T) {
	env := sessionsEnvFrom(t)
	receiver := startBackchannelReceiver(t)
	control := env.newClient(t, "backchannel-control")
	control.apply(t, map[string]property.Value{"backchannelLogoutUri": str(receiver.uri(control.id))})

	// loginAndLogout logs in to client and the control in one browser, logs out
	// and waits for the control's n-th token plus a moment for stragglers, which
	// Dex sends at the same time.
	loginAndLogout := func(t *testing.T, clientID string, n int) {
		t.Helper()
		b := newBrowser(t, env.issuer)
		tok := b.login(t, clientID)
		b.login(t, control.id)
		if pg := b.logout(t, tok.IDToken, ""); pg.status != http.StatusOK {
			t.Fatalf("logout: HTTP %d", pg.status)
		}
		if got := receiver.waitFor(t, control.id, n); len(got) != n {
			t.Fatalf("control: %d logout tokens, want %d", len(got), n)
		}
		time.Sleep(time.Second)
	}

	c := env.newClient(t, "backchannel")
	c.apply(t, map[string]property.Value{"backchannelLogoutUri": str(receiver.uri(c.id))})
	if got := c.stored(t).GetBackchannelLogoutUri(); got != receiver.uri(c.id) {
		t.Fatalf("Dex stores %q", got)
	}
	loginAndLogout(t, c.id, 1)
	got := receiver.received(c.id)
	if len(got) != 1 {
		t.Fatalf("%d logout tokens for the client, want exactly 1", len(got))
	}
	claims := jwtClaims(t, got[0])
	if claims["aud"] != c.id || claims["iss"] != env.issuer {
		t.Errorf("logout token: aud %v, iss %v; want %s, %s", claims["aud"], claims["iss"], c.id, env.issuer)
	}
	events, ok := claims["events"].(map[string]any)
	if _, found := events["http://schemas.openid.net/event/backchannel-logout"]; !ok || !found {
		t.Errorf("logout token has no back-channel logout event: %v", claims["events"])
	}
	if got := stringOf(liveGetClient(t, env.s, c.id), "backchannelLogoutUri"); got != receiver.uri(c.id) {
		t.Errorf("getClient: backchannelLogoutUri = %q", got)
	}

	c.apply(t, map[string]property.Value{"backchannelLogoutUri": str("")})
	if got := c.stored(t).GetBackchannelLogoutUri(); got != "" {
		t.Fatalf(`after backchannelLogoutUri: "" Dex stores %q`, got)
	}
	loginAndLogout(t, c.id, 2)
	if got := receiver.received(c.id); len(got) != 1 {
		t.Errorf("after the URI was cleared: %d logout tokens in all, want still 1", len(got))
	}

	plain := env.newClient(t, "backchannel-none")
	plain.apply(t, nil)
	if got := plain.stored(t).GetBackchannelLogoutUri(); got != "" {
		t.Fatalf("a client without the field has %q in Dex", got)
	}
	loginAndLogout(t, plain.id, 3)
	if total := len(receiver.received(c.id)) + len(receiver.received(plain.id)) + len(receiver.received(control.id)); total != 1+3 {
		t.Errorf("%d logout tokens in all, want 4: one for the client and three for the control", total)
	}
}

// ssoSharedWith, on a Dex whose ssoSharedWithDefault is "none": after a login
// to client A, client B's authorization skips the login form only when A
// shares with B, or with "*".
func TestSessions_SsoSharedWith(t *testing.T) {
	env := sessionsEnvFrom(t)
	a := env.newClient(t, "sso-a")
	b := env.newClient(t, "sso-b")
	d := env.newClient(t, "sso-d")
	b.apply(t, nil)
	d.apply(t, nil)

	// skipsLogin logs in to source in a new browser and reports, per target,
	// whether its authorization completed without the login form.
	skipsLogin := func(t *testing.T, source string, targets ...string) map[string]bool {
		t.Helper()
		br := newBrowser(t, env.issuer)
		br.login(t, source)
		skipped := map[string]bool{}
		for _, target := range targets {
			code, shown := br.authorize(t, target, false)
			if !shown {
				br.exchange(t, target, code)
			}
			skipped[target] = !shown
		}
		return skipped
	}

	t.Run("A shares with B", func(t *testing.T) {
		a.apply(t, map[string]property.Value{"ssoSharedWith": strs(b.id)})
		if got := a.stored(t).GetSsoSharedWith(); strings.Join(got, ",") != b.id {
			t.Fatalf("Dex stores %v", got)
		}
		if got := skipsLogin(t, a.id, b.id, d.id); !got[b.id] || got[d.id] {
			t.Errorf("login form skipped: B %v (want true), D %v (want false)", got[b.id], got[d.id])
		}
	})

	t.Run("A shares with someone else", func(t *testing.T) {
		a.apply(t, map[string]property.Value{"ssoSharedWith": strs(d.id)})
		if got := skipsLogin(t, a.id, b.id); got[b.id] {
			t.Error("B skipped the login form although A no longer shares with it")
		}
	})

	t.Run("A shares with every client", func(t *testing.T) {
		a.apply(t, map[string]property.Value{"ssoSharedWith": strs("*")})
		if got := skipsLogin(t, a.id, b.id, d.id); !got[b.id] || !got[d.id] {
			t.Errorf("login form skipped: B %v, D %v; want both", got[b.id], got[d.id])
		}
		if got, _ := stringsOf(liveGetClient(t, env.s, a.id), "ssoSharedWith"); strings.Join(got, ",") != "*" {
			t.Errorf("getClient: ssoSharedWith = %v", got)
		}
	})

	// Only a direct login is shared: A shares with B and B with D, but a
	// login to A reaches B and not D.
	t.Run("no chains", func(t *testing.T) {
		a.apply(t, map[string]property.Value{"ssoSharedWith": strs(b.id)})
		b.apply(t, map[string]property.Value{"ssoSharedWith": strs(d.id)})
		if got := skipsLogin(t, a.id, b.id, d.id); !got[b.id] || got[d.id] {
			t.Errorf("login form skipped: B %v (want true), D %v (want false)", got[b.id], got[d.id])
		}
	})

	t.Run("a client without the field", func(t *testing.T) {
		plain := env.newClient(t, "sso-plain")
		plain.apply(t, nil)
		if got := plain.stored(t).GetSsoSharedWith(); len(got) != 0 {
			t.Fatalf("a client without the field has %v in Dex", got)
		}
		if got := skipsLogin(t, plain.id, b.id); got[b.id] {
			t.Error("B skipped the login form after a login to a client without ssoSharedWith")
		}
	})
}
