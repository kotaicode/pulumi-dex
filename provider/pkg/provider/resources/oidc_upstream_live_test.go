//go:build dexlive

package resources

import (
	"context"
	"crypto/tls"
	"crypto/x509"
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
//	DEX_UPSTREAM_HOST      the upstream's gRPC API, e.g. 127.0.0.1:5561
//	DEX_UPSTREAM_ISSUER    its issuer, as the main Dex reaches it, e.g.
//	                       http://dex-upstream:5560/dex
//	DEX_UPSTREAM_ADDR      where the tests reach that issuer's host and port,
//	                       e.g. 127.0.0.1:5560
//	DEX_UPSTREAM_TLS_HOST, DEX_UPSTREAM_TLS_ISSUER, DEX_UPSTREAM_TLS_ADDR
//	                       the same for the upstream served over TLS
//	DEX_UPSTREAM_CA        the CA that signed the TLS upstream's certificate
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

type upstreamEnv struct {
	issuer     string // the main Dex
	s          integration.Server
	raw        api.DexClient
	plain, tls upstream
	ca         []byte
}

func upstreamEnvFrom(t *testing.T) upstreamEnv {
	t.Helper()
	vars := map[string]string{}
	for _, name := range []string{"DEX_LIVE_HOST", "DEX_LIVE_ISSUER", "DEX_UPSTREAM_HOST", "DEX_UPSTREAM_ISSUER",
		"DEX_UPSTREAM_ADDR", "DEX_UPSTREAM_TLS_HOST", "DEX_UPSTREAM_TLS_ISSUER", "DEX_UPSTREAM_TLS_ADDR", "DEX_UPSTREAM_CA"} {
		vars[name] = os.Getenv(name)
		if vars[name] == "" {
			if os.Getenv("CI") == "true" {
				t.Fatalf("the upstream OIDC tests need %s", name)
			}
			t.Skipf("%s is not set", name)
		}
	}
	ca, err := os.ReadFile(vars["DEX_UPSTREAM_CA"])
	if err != nil {
		t.Fatalf("DEX_UPSTREAM_CA: %v", err)
	}
	upstreamAt := func(host, issuer, addr string) upstream {
		u := upstream{issuer: issuer, addr: addr, s: providerAt(t, host), raw: rawDexAt(t, host)}
		// The upstream's password users carry groups, which need Dex v2.46.
		if v, err := u.raw.GetVersion(t.Context(), &api.VersionReq{}); err != nil || v.GetApi() < 4 {
			t.Fatalf("the upstream Dex at %s must be v2.46 or later: API %d (err %v)", host, v.GetApi(), err)
		}
		return u
	}
	return upstreamEnv{
		issuer: vars["DEX_LIVE_ISSUER"], s: providerAt(t, vars["DEX_LIVE_HOST"]), raw: rawDexAt(t, vars["DEX_LIVE_HOST"]),
		plain: upstreamAt(vars["DEX_UPSTREAM_HOST"], vars["DEX_UPSTREAM_ISSUER"], vars["DEX_UPSTREAM_ADDR"]),
		tls:   upstreamAt(vars["DEX_UPSTREAM_TLS_HOST"], vars["DEX_UPSTREAM_TLS_ISSUER"], vars["DEX_UPSTREAM_TLS_ADDR"]),
		ca:    ca,
	}
}

// createLive checks and creates one resource through s; remove deletes it
// directly in Dex when the test ends, because the provider's context ends
// with the test.
func createLive(t *testing.T, s integration.Server, token string, inputs map[string]property.Value, remove func(context.Context) error) {
	t.Helper()
	urn := testURN(token)
	checked, err := s.Check(p.CheckRequest{Urn: urn, Inputs: property.NewMap(inputs)})
	if err != nil || len(checked.Failures) > 0 {
		t.Fatalf("Check %s: %v %v", token, err, checked.Failures)
	}
	if _, err := s.Create(p.CreateRequest{Urn: urn, Properties: checked.Inputs}); err != nil {
		t.Fatalf("Create %s: %v", token, err)
	}
	t.Cleanup(func() {
		if err := remove(context.Background()); err != nil {
			t.Logf("cleanup: delete %s: %v", token, err)
		}
	})
}

// user creates a password user in the upstream through LocalUser and returns
// its email, which is also its login; the browser derives the password.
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

// oidcConnector creates a generic OIDC connector in the main Dex that logs in
// through u with a new upstream client; cfg adds to or replaces oidcConfig
// inputs. It returns the connector ID.
func (env upstreamEnv) oidcConnector(t *testing.T, u upstream, cfg map[string]property.Value) string {
	t.Helper()
	id := liveID("upstream")
	createLive(t, env.s, "dex:resources:Connector", map[string]property.Value{
		"connectorId": str(id), "type": str("oidc"), "name": str("Upstream"),
		"oidcConfig": obj(with(map[string]property.Value{
			"issuer": str(u.issuer), "clientId": str(u.client(t, env)), "clientSecret": str(ldapClientSecret),
			"redirectUri": str(env.issuer + "/callback"), "scopes": strs("openid", "profile", "email", "groups"),
		}, cfg)),
	}, func(ctx context.Context) error {
		_, err := env.raw.DeleteConnector(ctx, &api.DeleteConnectorReq{Id: id})
		return err
	})
	return id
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
// as user. It reaches both upstreams under their issuers' host names and
// trusts the test CA.
func (env upstreamEnv) browser(t *testing.T, connector, user string) *browser {
	t.Helper()
	b := newBrowser(t, env.issuer)
	b.connector, b.user = connector, user
	dial := map[string]string{}
	for _, u := range []upstream{env.plain, env.tls} {
		host := strings.TrimPrefix(strings.TrimPrefix(u.issuer, "http://"), "https://")
		dial[strings.SplitN(host, "/", 2)[0]] = u.addr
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

// loginClaims logs in through connector as user, asking the main Dex for the
// profile and groups scopes, and returns the claims of its ID token.
func (env upstreamEnv) loginClaims(t *testing.T, connector, user string) map[string]any {
	t.Helper()
	b, client := env.browser(t, connector, user), env.client(t)
	code, shown := b.authorizeWith(t, client, true, url.Values{"scope": {"openid email profile groups"}})
	if !shown {
		t.Fatalf("logged in through %s without the upstream's login form", connector)
	}
	return jwtClaims(t, b.exchange(t, client, code).IDToken)
}

func claimStrings(claims map[string]any, key string) []string {
	var out []string
	if list, ok := claims[key].([]any); ok {
		for _, v := range list {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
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
	if groups := claimStrings(claims, "groups"); !slices.Equal(groups, []string{"admins", "devs"}) {
		t.Errorf("groups = %v, want [admins devs]", groups)
	}
	t.Logf("claims: sub=%v name=%v email=%v groups=%v", claims["sub"], claims["name"], claims["email"], claims["groups"])
}

// The TLS upstream works with its CA in rootCAs, so that the trust tests can
// rely on it.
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
