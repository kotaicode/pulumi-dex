//go:build dexlive

package resources

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	api "github.com/dexidp/dex/api/v2"
	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi-go-provider/integration"
	"github.com/pulumi/pulumi/sdk/v3/go/property"
	"golang.org/x/crypto/bcrypt"
)

// =============================================================================
// Logins through an upstream OpenID Connect provider
//
// Most of the generic Connector's oidcConfig only shows when a user logs in.
// These tests log in through the main Dex (DEX_LIVE_HOST, DEX_LIVE_ISSUER)
// and an OIDC connector to a second Dex, v2.46, that acts as the upstream
// provider, and read the ID token the main Dex issues. The provider manages
// every object involved: the upstream's password users and its client for
// the main Dex, the connector, and the main Dex's client. The upstream runs
// without TLS and, as a second server, over TLS (test/dex/upstream*.yaml).
//
// Dex shows the same error page for every failed upstream login and logs the
// reason, so each test that expects a failure also logs in with a setup that
// differs only in the setting under test, and that login passes.
//
//	DEX_UPSTREAM_HOST      the upstream's gRPC API, e.g. 127.0.0.1:5561
//	DEX_UPSTREAM_ISSUER    its issuer, as the main Dex reaches it, e.g.
//	                       http://dex-upstream:5560/dex
//	DEX_UPSTREAM_ADDR      where the tests reach that issuer's host and port,
//	                       e.g. 127.0.0.1:5560
//	DEX_UPSTREAM_ALIAS_ISSUER
//	                       the same server under a second host name, e.g.
//	                       http://dex-upstream-alias:5560/dex
//	DEX_UPSTREAM_TLS_HOST, DEX_UPSTREAM_TLS_ISSUER, DEX_UPSTREAM_TLS_ADDR
//	                       the same for the upstream served over TLS
//	DEX_UPSTREAM_CA        the CA that signed the TLS upstream's certificate
//	DEX_UPSTREAM_WRONG_CA  a CA that did not
//
// Run with: go test ./pkg/... -tags=dexlive -run Upstream
// =============================================================================

// upstream is one upstream provider: its issuer as the main Dex reaches it,
// the address the tests dial for it, and its API.
type upstream struct {
	issuer, addr string
	s            integration.Server
	raw          api.DexClient
}

// upstreams are the upstream providers and the trust material for the TLS one.
type upstreams struct {
	plain, tls  upstream
	aliasIssuer string
	ca, wrongCA []byte
}

// upstreamEnv is a main Dex, the one the connectors are created in, with the
// upstream providers.
type upstreamEnv struct {
	issuer string
	s      integration.Server
	raw    api.DexClient
	api    int32 // the main Dex's API version: 3 for v2.45, 4 for v2.46
	upstreams
}

// requireEnv returns the named variables, or fails in CI and skips elsewhere
// when one is not set.
func requireEnv(t *testing.T, names ...string) map[string]string {
	t.Helper()
	vars := map[string]string{}
	for _, name := range names {
		vars[name] = os.Getenv(name)
		if vars[name] == "" {
			if os.Getenv("CI") == "true" {
				t.Fatalf("this test needs %s", name)
			}
			t.Skipf("%s is not set", name)
		}
	}
	return vars
}

func upstreamsFrom(t *testing.T) upstreams {
	t.Helper()
	vars := requireEnv(t, "DEX_UPSTREAM_HOST", "DEX_UPSTREAM_ISSUER", "DEX_UPSTREAM_ADDR", "DEX_UPSTREAM_ALIAS_ISSUER",
		"DEX_UPSTREAM_TLS_HOST", "DEX_UPSTREAM_TLS_ISSUER", "DEX_UPSTREAM_TLS_ADDR", "DEX_UPSTREAM_CA", "DEX_UPSTREAM_WRONG_CA")
	read := func(name string) []byte {
		data, err := os.ReadFile(vars[name])
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return data
	}
	upstreamAt := func(host, issuer, addr string) upstream {
		u := upstream{issuer: issuer, addr: addr, s: providerAt(t, host), raw: rawDexAt(t, host)}
		// The upstream's password users carry groups, which need Dex v2.46.
		if v, err := u.raw.GetVersion(t.Context(), &api.VersionReq{}); err != nil || v.GetApi() < 4 {
			t.Fatalf("the upstream Dex at %s must be v2.46 or later: API %d (err %v)", host, v.GetApi(), err)
		}
		return u
	}
	return upstreams{
		plain:       upstreamAt(vars["DEX_UPSTREAM_HOST"], vars["DEX_UPSTREAM_ISSUER"], vars["DEX_UPSTREAM_ADDR"]),
		tls:         upstreamAt(vars["DEX_UPSTREAM_TLS_HOST"], vars["DEX_UPSTREAM_TLS_ISSUER"], vars["DEX_UPSTREAM_TLS_ADDR"]),
		aliasIssuer: vars["DEX_UPSTREAM_ALIAS_ISSUER"],
		ca:          read("DEX_UPSTREAM_CA"),
		wrongCA:     read("DEX_UPSTREAM_WRONG_CA"),
	}
}

// upstreamEnvFrom is the main Dex of the lifecycle suite with the upstreams.
func upstreamEnvFrom(t *testing.T) upstreamEnv {
	t.Helper()
	vars := requireEnv(t, "DEX_LIVE_HOST", "DEX_LIVE_ISSUER")
	return upstreamsFrom(t).on(t, vars["DEX_LIVE_ISSUER"], vars["DEX_LIVE_HOST"])
}

// on returns the upstreams with the Dex at host, with issuer, as the main Dex.
func (u upstreams) on(t *testing.T, issuer, host string) upstreamEnv {
	t.Helper()
	env := upstreamEnv{issuer: issuer, s: providerAt(t, host), raw: rawDexAt(t, host), upstreams: u}
	v, err := env.raw.GetVersion(t.Context(), &api.VersionReq{})
	if err != nil {
		t.Fatalf("GetVersion: %v", err)
	}
	env.api = v.GetApi()
	return env
}

// createLive checks and creates one resource through s; remove deletes it
// directly in Dex when the test ends, because the provider's context ends
// with the test.
func createLive(t *testing.T, s integration.Server, token string, inputs map[string]property.Value, remove func(context.Context) error) {
	t.Helper()
	if err := tryCreateLive(t, s, token, inputs, remove); err != nil {
		t.Fatalf("Create %s: %v", token, err)
	}
}

// tryCreateLive is createLive that returns the provider's create error.
func tryCreateLive(t *testing.T, s integration.Server, token string, inputs map[string]property.Value, remove func(context.Context) error) error {
	t.Helper()
	urn := testURN(token)
	checked, err := s.Check(p.CheckRequest{Urn: urn, Inputs: property.NewMap(inputs)})
	if err != nil || len(checked.Failures) > 0 {
		t.Fatalf("Check %s: %v %v", token, err, checked.Failures)
	}
	if _, err := s.Create(p.CreateRequest{Urn: urn, Properties: checked.Inputs}); err != nil {
		return err
	}
	t.Cleanup(func() {
		if err := remove(context.Background()); err != nil {
			t.Logf("cleanup: delete %s: %v", token, err)
		}
	})
	return nil
}

// user creates a password user in the upstream through LocalUser and returns
// its email, which is also its login; the browser derives the password. Its
// username, which the upstream reports as the name claim, is name.
func (u upstream) user(t *testing.T, name string, groups ...string) string {
	t.Helper()
	email := strings.ToLower(liveID(name)) + "@example.org"
	hash, err := bcrypt.GenerateFromPassword([]byte(email+"-synthetic-password"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	inputs := map[string]property.Value{
		"email": str(email), "userId": str(liveID(name)), "username": str(name), "passwordHash": str(string(hash)),
	}
	if len(groups) > 0 {
		inputs["groups"] = strs(groups...)
	}
	createLive(t, u.s, "dex:resources:LocalUser", inputs, func(ctx context.Context) error {
		_, err := u.raw.DeletePassword(ctx, &api.DeletePasswordReq{Email: email})
		return err
	})
	return email
}

// client creates the upstream's client for the main Dex and returns its ID.
func (u upstream) client(t *testing.T, env upstreamEnv) string {
	t.Helper()
	id := liveID("downstream")
	createLive(t, u.s, "dex:resources:Client", map[string]property.Value{
		"clientId": str(id), "name": str("Main Dex"), "secret": str(ldapClientSecret),
		"redirectUris": strs(env.issuer + "/callback"),
	}, func(ctx context.Context) error {
		_, err := u.raw.DeleteClient(ctx, &api.DeleteClientReq{Id: id})
		return err
	})
	return id
}

// connectorInputs are the inputs of a generic OIDC connector in the main Dex
// that logs in through u with a new upstream client; cfg adds to or replaces
// oidcConfig inputs.
func (env upstreamEnv) connectorInputs(t *testing.T, id string, u upstream, cfg map[string]property.Value) map[string]property.Value {
	t.Helper()
	return map[string]property.Value{
		"connectorId": str(id), "type": str("oidc"), "name": str("Upstream"),
		"oidcConfig": obj(with(map[string]property.Value{
			"issuer": str(u.issuer), "clientId": str(u.client(t, env)), "clientSecret": str(ldapClientSecret),
			"redirectUri": str(env.issuer + "/callback"), "scopes": strs("openid", "profile", "email", "groups"),
		}, cfg)),
	}
}

// oidcConnector creates a generic OIDC connector in the main Dex that logs in
// through u, and returns its ID.
func (env upstreamEnv) oidcConnector(t *testing.T, u upstream, cfg map[string]property.Value) string {
	t.Helper()
	id := liveID("upstream")
	if err := env.tryOIDCConnector(t, id, u, cfg); err != nil {
		t.Fatalf("Create connector: %v", err)
	}
	return id
}

// tryOIDCConnector is oidcConnector that returns the provider's create error.
func (env upstreamEnv) tryOIDCConnector(t *testing.T, id string, u upstream, cfg map[string]property.Value) error {
	t.Helper()
	return tryCreateLive(t, env.s, "dex:resources:Connector", env.connectorInputs(t, id, u, cfg), func(ctx context.Context) error {
		_, err := env.raw.DeleteConnector(ctx, &api.DeleteConnectorReq{Id: id})
		return err
	})
}

// client creates a client in the main Dex that redirects to browserRedirectURI.
func (env upstreamEnv) client(t *testing.T) string {
	t.Helper()
	id := liveID("app")
	createLive(t, env.s, "dex:resources:Client", map[string]property.Value{
		"clientId": str(id), "name": str("App"), "secret": str(ldapClientSecret), "redirectUris": strs(browserRedirectURI),
	}, func(ctx context.Context) error {
		_, err := env.raw.DeleteClient(ctx, &api.DeleteClientReq{Id: id})
		return err
	})
	return id
}

// browser returns a browser that logs in to the main Dex through connector
// as user. It reaches the upstreams under their issuers' host names, trusts
// the test CA, and approves the main Dex's consent screen.
func (env upstreamEnv) browser(t *testing.T, connector, user string) *browser {
	t.Helper()
	b := newBrowser(t, env.issuer)
	b.connector, b.user, b.approveConsent = connector, user, true
	dial := map[string]string{}
	for issuer, addr := range map[string]string{env.plain.issuer: env.plain.addr, env.aliasIssuer: env.plain.addr, env.tls.issuer: env.tls.addr} {
		u, err := url.Parse(issuer)
		if err != nil {
			t.Fatal(err)
		}
		dial[u.Host] = addr
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(env.ca) {
		t.Fatal("DEX_UPSTREAM_CA holds no PEM certificate")
	}
	dialer := &net.Dialer{}
	b.http.Transport = &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if to, ok := dial[addr]; ok {
				addr = to
			}
			return dialer.DialContext(ctx, network, addr)
		},
	}
	return b
}

// loginScopes is what the app asks the main Dex for: the profile and groups
// claims, and the upstream user ID in federated_claims.
var loginScopes = url.Values{"scope": {"openid email profile groups federated:id"}}

// loginClaims logs in through connector as user and returns the claims of
// the main Dex's ID token.
func (env upstreamEnv) loginClaims(t *testing.T, connector, user string) map[string]any {
	t.Helper()
	b, client := env.browser(t, connector, user), env.client(t)
	code, shown := b.authorizeWith(t, client, true, loginScopes)
	if !shown {
		t.Fatalf("logged in through %s without the upstream's login form", connector)
	}
	return jwtClaims(t, b.exchange(t, client, code).IDToken)
}

// loginFails logs in through connector as user and fails the test unless the
// main Dex refuses the login with an error page at path.
func (env upstreamEnv) loginFails(t *testing.T, connector, user, path string) {
	t.Helper()
	f := env.browser(t, connector, user).follow(t, env.client(t), true, loginScopes)
	if f.failed == nil {
		t.Fatalf("login through %s passed, want a refusal at %s", connector, path)
	}
	if !strings.HasSuffix(f.failed.url.Path, path) {
		t.Errorf("login through %s failed with HTTP %d at %s, want %s", connector, f.failed.status, f.failed.url.Path, path)
	}
}

// groupsClaim is the groups claim of the main Dex's token.
func groupsClaim(claims map[string]any) []string {
	var out []string
	if list, ok := claims["groups"].([]any); ok {
		for _, v := range list {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// federatedUserID is the upstream user ID in the main Dex's token.
func federatedUserID(claims map[string]any) any {
	if fed, ok := claims["federated_claims"].(map[string]any); ok {
		return fed["user_id"]
	}
	return nil
}

// The setup itself: a browser login through the main Dex and the OIDC
// connector to the upstream returns the upstream user, with the groups the
// LocalUser resource gave it.
func TestUpstream_Login(t *testing.T) {
	env := upstreamEnvFrom(t)
	email := env.plain.user(t, "alice", "admins", "devs")
	connector := env.oidcConnector(t, env.plain, map[string]property.Value{
		"extra": obj(map[string]property.Value{"insecureEnableGroups": property.New(true)}),
	})
	claims := env.loginClaims(t, connector, email)
	if claims["iss"] != env.issuer {
		t.Errorf("iss = %v, want the main Dex %s", claims["iss"], env.issuer)
	}
	if claims["email"] != email || claims["email_verified"] != true {
		t.Errorf("email = %v (verified %v), want %s (verified)", claims["email"], claims["email_verified"], email)
	}
	if groups := groupsClaim(claims); !slices.Equal(groups, []string{"admins", "devs"}) {
		t.Errorf("groups = %v, want [admins devs]", groups)
	}
	t.Logf("claims: sub=%v name=%v preferred_username=%v email=%v groups=%v federated_claims=%v",
		claims["sub"], claims["name"], claims["preferred_username"], claims["email"], claims["groups"], claims["federated_claims"])
}

// The TLS upstream works with its CA in rootCAs set through extra, as a
// 0.15.0 program sets it.
func TestUpstream_LoginOverTLS(t *testing.T) {
	env := upstreamEnvFrom(t)
	email := env.tls.user(t, "bob")
	connector := env.oidcConnector(t, env.tls, map[string]property.Value{
		"extra": obj(map[string]property.Value{"rootCAs": strs(string(env.ca))}),
	})
	claims := env.loginClaims(t, connector, email)
	if claims["email"] != email {
		t.Errorf("email = %v, want %s", claims["email"], email)
	}
}

// userIdKey, userNameKey and claimMapping change the final claims; with the
// standard claims present, claimMapping applies only with overrideClaimMapping.
func TestUpstream_ClaimMapping(t *testing.T) {
	env := upstreamEnvFrom(t)
	email := env.plain.user(t, "carol", "admins", "devs")
	mapping := map[string]property.Value{
		"insecureEnableGroups": property.New(true),
		"claimMapping": obj(map[string]property.Value{
			"preferredUsernameKey": str("email"), "emailKey": str("name"), "groupsKey": str("email"),
		}),
	}

	t.Run("defaults", func(t *testing.T) {
		claims := env.loginClaims(t, env.oidcConnector(t, env.plain, map[string]property.Value{"insecureEnableGroups": property.New(true)}), email)
		if claims["name"] != "carol" || claims["email"] != email || federatedUserID(claims) == email {
			t.Errorf("name = %v, email = %v, federated user_id = %v: want the upstream's name, email and sub",
				claims["name"], claims["email"], federatedUserID(claims))
		}
	})
	t.Run("userIdKey and userNameKey", func(t *testing.T) {
		claims := env.loginClaims(t, env.oidcConnector(t, env.plain, map[string]property.Value{
			"userIdKey": str("email"), "userNameKey": str("email"),
		}), email)
		if federatedUserID(claims) != email || claims["name"] != email {
			t.Errorf("federated user_id = %v, name = %v, want both %s", federatedUserID(claims), claims["name"], email)
		}
	})
	t.Run("claimMapping without overrideClaimMapping", func(t *testing.T) {
		// The upstream sends email and groups but no preferred_username, so
		// only preferredUsernameKey applies.
		claims := env.loginClaims(t, env.oidcConnector(t, env.plain, mapping), email)
		if claims["preferred_username"] != email || claims["email"] != email || !slices.Equal(groupsClaim(claims), []string{"admins", "devs"}) {
			t.Errorf("preferred_username = %v, email = %v, groups = %v: want %s from the mapping, and the standard email and groups",
				claims["preferred_username"], claims["email"], claims["groups"], email)
		}
	})
	t.Run("claimMapping with overrideClaimMapping", func(t *testing.T) {
		claims := env.loginClaims(t, env.oidcConnector(t, env.plain, with(mapping, map[string]property.Value{
			"overrideClaimMapping": property.New(true),
		})), email)
		// A string in the groups claim becomes a single group.
		if claims["preferred_username"] != email || claims["email"] != "carol" || !slices.Equal(groupsClaim(claims), []string{email}) {
			t.Errorf("preferred_username = %v, email = %v, groups = %v: want %s, carol, [%s]",
				claims["preferred_username"], claims["email"], claims["groups"], email, email)
		}
	})
}

// allowedGroups refuses a user outside the groups and limits the groups of
// one inside to them.
func TestUpstream_AllowedGroups(t *testing.T) {
	env := upstreamEnvFrom(t)
	member := env.plain.user(t, "dave", "admins", "devs")
	outsider := env.plain.user(t, "erin", "ops")
	connector := env.oidcConnector(t, env.plain, map[string]property.Value{
		"insecureEnableGroups": property.New(true), "allowedGroups": strs("devs", "auditors"),
	})
	claims := env.loginClaims(t, connector, member)
	if groups := groupsClaim(claims); !slices.Equal(groups, []string{"devs"}) {
		t.Errorf("member's groups = %v, want [devs]", groups)
	}
	env.loginFails(t, connector, outsider, "/callback")

	// The control: the outsider logs in through a connector without the list.
	open := env.oidcConnector(t, env.plain, map[string]property.Value{"insecureEnableGroups": property.New(true)})
	if groups := groupsClaim(env.loginClaims(t, open, outsider)); !slices.Equal(groups, []string{"ops"}) {
		t.Errorf("outsider's groups without allowedGroups = %v, want [ops]", groups)
	}
}

// allowedGroups set through extra without insecureEnableGroups has no effect:
// Dex reads no groups and lets a user outside the list in, and preview warns.
// With insecureEnableGroups: true, also in extra, the same list refuses that
// user.
func TestUpstream_AllowedGroupsInExtra(t *testing.T) {
	env := upstreamEnvFrom(t)
	outsider := env.plain.user(t, "mallory", "ops")
	rec := recordWarnings(t)
	ignored := env.oidcConnector(t, env.plain, map[string]property.Value{
		"extra": obj(map[string]property.Value{"allowedGroups": strs("devs")}),
	})
	if got := warningsAbout(rec.all(), "allowedGroups"); len(got) != 1 {
		t.Errorf("allowedGroups warnings = %q, want one", got)
	}
	if groups := groupsClaim(env.loginClaims(t, ignored, outsider)); len(groups) != 0 {
		t.Errorf("groups without insecureEnableGroups = %v, want none", groups)
	}

	enforced := env.oidcConnector(t, env.plain, map[string]property.Value{
		"extra": obj(map[string]property.Value{"allowedGroups": strs("devs"), "insecureEnableGroups": property.New(true)}),
	})
	env.loginFails(t, enforced, outsider, "/callback")
}

// hostedDomains set through extra makes Dex refuse to open the connector, so
// the login fails before the upstream is asked, and preview warns. The same
// connector without the key logs in.
func TestUpstream_HostedDomainsInExtra(t *testing.T) {
	env := upstreamEnvFrom(t)
	email := env.plain.user(t, "nina")
	rec := recordWarnings(t)
	refused := env.oidcConnector(t, env.plain, map[string]property.Value{
		"extra": obj(map[string]property.Value{"hostedDomains": strs("example.com")}),
	})
	if got := warningsAbout(rec.all(), "hostedDomains"); len(got) != 1 {
		t.Errorf("hostedDomains warnings = %q, want one", got)
	}
	env.loginFails(t, refused, email, "/auth/"+refused)

	env.loginClaims(t, env.oidcConnector(t, env.plain, nil), email)
}

// claimModifications: a filter, a prefix and suffix on group names, and
// groups built from claims, in the order the program lists them.
func TestUpstream_ClaimModifications(t *testing.T) {
	env := upstreamEnvFrom(t)
	email := env.plain.user(t, "frank", "admins", "devs", "ops")
	connector := env.oidcConnector(t, env.plain, map[string]property.Value{
		"insecureEnableGroups": property.New(true),
		"claimModifications": obj(map[string]property.Value{
			"filterGroupClaims": obj(map[string]property.Value{"groupsFilter": str("^(admins|devs)$")}),
			"modifyGroupNames":  obj(map[string]property.Value{"prefix": str("up-"), "suffix": str("-x")}),
			"newGroupFromClaims": property.New([]property.Value{
				obj(map[string]property.Value{"claims": strs("email"), "delimiter": str("@"), "clearDelimiter": property.New(true), "prefix": str("m")}),
				obj(map[string]property.Value{"claims": strs("name", "email"), "delimiter": str("/"), "prefix": str("u")}),
			}),
		}),
	})
	want := []string{"up-admins-x", "up-devs-x", "m@" + strings.ReplaceAll(email, "@", ""), "u/frank/" + email}
	if groups := groupsClaim(env.loginClaims(t, connector, email)); !slices.Equal(groups, want) {
		t.Errorf("groups = %v, want %v", groups, want)
	}
}

// getUserInfo makes Dex call the userinfo endpoint; on Dex v2.46,
// providerDiscoveryOverrides.userInfoUrl says where. A wrong URL fails the
// login only with getUserInfo. Dex v2.45 has no such override, and the
// provider refuses it there.
func TestUpstream_UserInfo(t *testing.T) {
	env := upstreamEnvFrom(t)
	email := env.plain.user(t, "grace")
	overrides := func(userInfo string) property.Value {
		return obj(map[string]property.Value{"userInfoUrl": str(userInfo)})
	}
	right, wrong := env.plain.issuer+"/userinfo", env.plain.issuer+"/no-userinfo"

	t.Run("getUserInfo with the discovered endpoint", func(t *testing.T) {
		claims := env.loginClaims(t, env.oidcConnector(t, env.plain, map[string]property.Value{"getUserInfo": property.New(true)}), email)
		if claims["email"] != email {
			t.Errorf("email = %v, want %s", claims["email"], email)
		}
	})
	if env.api < 4 {
		t.Run("userInfoUrl refused on Dex v2.45", func(t *testing.T) {
			err := env.tryOIDCConnector(t, liveID("upstream"), env.plain, map[string]property.Value{
				"getUserInfo": property.New(true), "providerDiscoveryOverrides": overrides(right),
			})
			if err == nil || !strings.Contains(err.Error(), "userInfoUrl needs Dex v2.46") {
				t.Errorf("create with userInfoUrl on Dex v2.45 = %v, want a refusal", err)
			}
		})
		return
	}
	t.Run("the right userInfoUrl", func(t *testing.T) {
		env.loginClaims(t, env.oidcConnector(t, env.plain, map[string]property.Value{
			"getUserInfo": property.New(true), "providerDiscoveryOverrides": overrides(right),
		}), email)
	})
	t.Run("a wrong userInfoUrl fails the login", func(t *testing.T) {
		env.loginFails(t, env.oidcConnector(t, env.plain, map[string]property.Value{
			"getUserInfo": property.New(true), "providerDiscoveryOverrides": overrides(wrong),
		}), email, "/callback")
	})
	t.Run("a wrong userInfoUrl without getUserInfo is not used", func(t *testing.T) {
		env.loginClaims(t, env.oidcConnector(t, env.plain, map[string]property.Value{
			"providerDiscoveryOverrides": overrides(wrong),
		}), email)
	})
}

// issuerAlias: a provider reached under another host name than the issuer in
// its discovery document is refused, unless issuerAlias names that issuer.
func TestUpstream_IssuerAlias(t *testing.T) {
	env := upstreamEnvFrom(t)
	email := env.plain.user(t, "heidi")
	viaAlias := func(cfg map[string]property.Value) string {
		return env.oidcConnector(t, env.plain, with(map[string]property.Value{"issuer": str(env.aliasIssuer)}, cfg))
	}
	refused := viaAlias(nil)
	env.loginFails(t, refused, email, "/auth/"+refused)
	claims := env.loginClaims(t, viaAlias(map[string]property.Value{"issuerAlias": str(env.plain.issuer)}), email)
	if claims["email"] != email {
		t.Errorf("email = %v, want %s", claims["email"], email)
	}
}

// acrValues, promptType and pkceChallenge show in the authorization request
// the main Dex sends to the upstream.
func TestUpstream_AuthorizationRequest(t *testing.T) {
	env := upstreamEnvFrom(t)
	email := env.plain.user(t, "ivan")
	// prompt is sent only with offline_access.
	scopes := url.Values{"scope": {"openid email offline_access"}}
	request := func(t *testing.T, cfg map[string]property.Value) flow {
		t.Helper()
		b, client := env.browser(t, env.oidcConnector(t, env.plain, cfg), email), env.client(t)
		f := b.follow(t, client, true, scopes)
		if f.upstream == nil {
			t.Fatal("no request to the upstream")
		}
		if f.code != "" {
			b.exchange(t, client, f.code)
		}
		return f
	}

	defaults := request(t, nil)
	if q := defaults.upstream.Query(); defaults.failed != nil || q.Has("acr_values") || q.Get("prompt") != "consent" || q.Get("code_challenge_method") != "S256" {
		t.Errorf("defaults: acr_values %q, prompt %q, code_challenge_method %q, failed %v; want none, consent, S256 (from discovery), a login",
			q["acr_values"], q.Get("prompt"), q.Get("code_challenge_method"), defaults.failed != nil)
	}
	set := request(t, map[string]property.Value{
		"acrValues": strs("gold", "silver"), "promptType": str("login"), "pkceChallenge": str("S256"),
	})
	if q := set.upstream.Query(); set.failed != nil || q.Get("acr_values") != "gold silver" || q.Get("prompt") != "login" || q.Get("code_challenge_method") != "S256" {
		t.Errorf("acr_values %q, prompt %q, code_challenge_method %q, failed %v; want \"gold silver\", login, S256, a login",
			q.Get("acr_values"), q.Get("prompt"), q.Get("code_challenge_method"), set.failed != nil)
	}

	// With plain, Dex sends no code challenge, so the upstream starts no PKCE
	// flow and refuses the verifier in the token request. Preview warns.
	plain := request(t, map[string]property.Value{"pkceChallenge": str("plain")})
	if q := plain.upstream.Query(); q.Has("code_challenge") || q.Has("code_challenge_method") {
		t.Errorf("plain: the authorization request carries a code challenge (%q, %q)", q.Get("code_challenge"), q.Get("code_challenge_method"))
	}
	if plain.failed == nil || !strings.HasSuffix(plain.failed.url.Path, "/callback") {
		t.Errorf("plain: login passed or failed elsewhere (%+v), want a refusal at /callback", plain.failed)
	}
}

// providerDiscoveryOverrides: authUrl changes where the browser goes; a wrong
// tokenUrl or jwksUrl fails the login, so Dex uses them.
func TestUpstream_DiscoveryOverrides(t *testing.T) {
	env := upstreamEnvFrom(t)
	email := env.plain.user(t, "judy")
	overrides := func(key, value string) map[string]property.Value {
		return map[string]property.Value{"providerDiscoveryOverrides": obj(map[string]property.Value{key: str(value)})}
	}
	upstreamPath := func(t *testing.T, connector string) string {
		t.Helper()
		b, client := env.browser(t, connector, email), env.client(t)
		f := b.follow(t, client, true, loginScopes)
		if f.failed != nil || f.upstream == nil {
			t.Fatalf("login failed: %+v", f.failed)
		}
		b.exchange(t, client, f.code)
		return f.upstream.Path
	}

	// The upstream's password login has its own authorization path, so the
	// override still completes the login.
	if path := upstreamPath(t, env.oidcConnector(t, env.plain, nil)); path != "/dex/auth" {
		t.Errorf("authorization request without override went to %s, want /dex/auth", path)
	}
	if path := upstreamPath(t, env.oidcConnector(t, env.plain, overrides("authUrl", env.plain.issuer+"/auth/local"))); path != "/dex/auth/local" {
		t.Errorf("authorization request with authUrl went to %s, want /dex/auth/local", path)
	}
	env.loginFails(t, env.oidcConnector(t, env.plain, overrides("tokenUrl", env.plain.issuer+"/no-token")), email, "/callback")
	env.loginFails(t, env.oidcConnector(t, env.plain, overrides("jwksUrl", env.plain.issuer+"/no-keys")), email, "/callback")
}

// rootCas and insecureSkipVerify against the upstream served over TLS.
func TestUpstream_Trust(t *testing.T) {
	env := upstreamEnvFrom(t)
	email := env.tls.user(t, "ken")
	for name, tc := range map[string]struct {
		cfg    map[string]property.Value
		passes bool
	}{
		"rootCas with the CA as PEM":           {map[string]property.Value{"rootCas": strs(string(env.ca))}, true},
		"rootCas with the CA as base64 of PEM": {map[string]property.Value{"rootCas": strs(base64.StdEncoding.EncodeToString(env.ca))}, true},
		"rootCas with another CA":              {map[string]property.Value{"rootCas": strs(string(env.wrongCA))}, false},
		"neither":                              {nil, false},
		"insecureSkipVerify without a CA":      {map[string]property.Value{"insecureSkipVerify": property.New(true)}, true},
	} {
		t.Run(name, func(t *testing.T) {
			connector := env.oidcConnector(t, env.tls, tc.cfg)
			if tc.passes {
				env.loginClaims(t, connector, email)
			} else {
				// Dex opens the connector, and fetches the discovery document,
				// when the login starts.
				env.loginFails(t, connector, email, "/auth/"+connector)
			}
		})
	}
}

// providerDiscoveryOverrides.endSessionUrl: with sessions, Dex's logout after
// a login through the connector redirects to the overridden end-session
// endpoint, with Dex's logout callback as post_logout_redirect_uri. It runs
// against the Dex with sessions (DEX_SESSIONS_HOST, DEX_SESSIONS_ISSUER),
// v2.46 only, in the session suite.
func TestSessions_EndSessionUrlOverride(t *testing.T) {
	vars := requireEnv(t, "DEX_SESSIONS_HOST", "DEX_SESSIONS_ISSUER")
	env := upstreamsFrom(t).on(t, vars["DEX_SESSIONS_ISSUER"], vars["DEX_SESSIONS_HOST"])
	email := env.plain.user(t, "leo")
	endSession := env.plain.issuer + "/end-session-override"

	logout := func(t *testing.T, cfg map[string]property.Value) page {
		t.Helper()
		b, client := env.browser(t, env.oidcConnector(t, env.plain, cfg), email), env.client(t)
		code, _ := b.authorizeWith(t, client, true, loginScopes)
		return b.logout(t, b.exchange(t, client, code).IDToken, "")
	}

	pg := logout(t, map[string]property.Value{
		"providerDiscoveryOverrides": obj(map[string]property.Value{"endSessionUrl": str(endSession)}),
	})
	loc, err := url.Parse(pg.location)
	if pg.status != http.StatusSeeOther || err != nil || !strings.HasPrefix(pg.location, endSession+"?") {
		t.Fatalf("logout answered HTTP %d, Location %q; want a redirect to %s", pg.status, pg.location, endSession)
	}
	if got := loc.Query().Get("post_logout_redirect_uri"); got != env.issuer+"/logout/callback" {
		t.Errorf("post_logout_redirect_uri = %q, want Dex's logout callback", got)
	}

	// The control: without the override, the logout does not go there.
	if pg := logout(t, nil); strings.HasPrefix(pg.location, endSession) {
		t.Errorf("logout without the override redirected to %s", pg.location)
	} else {
		t.Logf("logout without the override: HTTP %d, Location %q", pg.status, pg.location)
	}
}
