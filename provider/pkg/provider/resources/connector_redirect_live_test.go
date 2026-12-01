//go:build dexlive

package resources

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	api "github.com/dexidp/dex/api/v2"
	"github.com/pulumi/pulumi-go-provider/integration"
	"github.com/pulumi/pulumi/sdk/v3/go/property"
)

// =============================================================================
// What a connector puts in the authorization request
//
// Connectors to providers that CI cannot run (GitLab, Google, Microsoft) show
// some settings before any login: Dex opens the connector when an
// authorization request names it and redirects the browser to the provider
// with the settings in the query. These tests read that first redirect from
// the main Dex (DEX_LIVE_HOST, DEX_LIVE_ISSUER) and do not follow it. Dex's
// Google connector fetches Google's discovery document when it opens, so the
// Google test needs the Dex server to reach https://accounts.google.com.
// LDAP_LIVE_CA is a CA certificate in PEM form.
//
// Run with: go test ./pkg/... -tags=dexlive -run Live_AuthorizationRedirect
// =============================================================================

type redirectEnv struct {
	issuer string
	s      integration.Server
	raw    api.DexClient
	api    int32
	ca     string
}

func redirectEnvFrom(t *testing.T) redirectEnv {
	t.Helper()
	vars := requireEnv(t, "DEX_LIVE_HOST", "DEX_LIVE_ISSUER", "LDAP_LIVE_CA")
	ca, err := os.ReadFile(vars["LDAP_LIVE_CA"])
	if err != nil {
		t.Fatalf("LDAP_LIVE_CA: %v", err)
	}
	env := redirectEnv{issuer: vars["DEX_LIVE_ISSUER"], s: providerAt(t, vars["DEX_LIVE_HOST"]), raw: rawDexAt(t, vars["DEX_LIVE_HOST"]), ca: string(ca)}
	v, err := env.raw.GetVersion(t.Context(), &api.VersionReq{})
	if err != nil {
		t.Fatalf("GetVersion: %v", err)
	}
	env.api = v.GetApi()
	return env
}

// connector creates a connector through the provider and returns the
// provider's create error.
func (env redirectEnv) connector(t *testing.T, token string, inputs map[string]property.Value) error {
	t.Helper()
	id := inputs["connectorId"].AsString()
	return tryCreateLive(t, env.s, token, inputs, func(ctx context.Context) error {
		_, err := env.raw.DeleteConnector(ctx, &api.DeleteConnectorReq{Id: id})
		return err
	})
}

// redirect starts an authorization request for scope through connector and
// returns where Dex sends the browser, or fails the test when Dex answers
// with anything but a redirect.
func (env redirectEnv) redirect(t *testing.T, connector, scope string) *url.URL {
	t.Helper()
	pg := env.tryRedirect(t, connector, scope)
	if pg.status/100 != 3 {
		t.Fatalf("authorization request through %s: HTTP %d, want a redirect to the provider", connector, pg.status)
	}
	loc, err := url.Parse(pg.location)
	if err != nil {
		t.Fatalf("Location %q: %v", pg.location, err)
	}
	return loc
}

func (env redirectEnv) tryRedirect(t *testing.T, connector, scope string) page {
	t.Helper()
	client := liveID("app")
	createLive(t, env.s, "dex:resources:Client", map[string]property.Value{
		"clientId": str(client), "name": str("App"), "secret": str(ldapClientSecret), "redirectUris": strs(browserRedirectURI),
	}, func(ctx context.Context) error {
		_, err := env.raw.DeleteClient(ctx, &api.DeleteClientReq{Id: client})
		return err
	})
	q := url.Values{"client_id": {client}, "redirect_uri": {browserRedirectURI}, "response_type": {"code"}, "scope": {scope}, "state": {"s"}}
	return newBrowser(t, env.issuer).do(t, http.MethodGet, env.issuer+"/auth/"+connector+"?"+q.Encode(), nil)
}

// GitLabConnector: Dex requests read_api in addition to GitLab's usual
// scopes when inheritedGroups is on (Dex v2.46), and opens the connector with
// rootCaPem, which the provider sends base64-encoded as Dex's rootCAData.
func TestLive_AuthorizationRedirect_GitLab(t *testing.T) {
	env := redirectEnvFrom(t)
	gitlab := func(cfg map[string]property.Value) (string, map[string]property.Value) {
		id := liveID("gitlab")
		return id, with(map[string]property.Value{
			"connectorId": str(id), "name": str("GitLab"), "baseURL": str("https://gitlab.example.com"),
			"clientId": str("app"), "clientSecret": str(ldapClientSecret), "redirectUri": str(env.issuer + "/callback"),
			"rootCaPem": str(env.ca),
		}, cfg)
	}
	scopeOf := func(t *testing.T, id string) string {
		t.Helper()
		loc := env.redirect(t, id, "openid email groups")
		if loc.Host != "gitlab.example.com" || loc.Path != "/oauth/authorize" {
			t.Errorf("redirect to %s%s, want gitlab.example.com/oauth/authorize", loc.Host, loc.Path)
		}
		return loc.Query().Get("scope")
	}

	id, inputs := gitlab(nil)
	if err := env.connector(t, tokenGitLabConnector, inputs); err != nil {
		t.Fatalf("create: %v", err)
	}
	if scope := scopeOf(t, id); scope != "read_user openid" {
		t.Errorf("scope = %q, want \"read_user openid\"", scope)
	}

	// The control for rootCaPem: Dex refuses to open a connector whose
	// rootCAData holds no certificate, so the redirect above shows that Dex
	// read the provider's encoding.
	bad := liveID("gitlab-bad-ca")
	if _, err := env.raw.CreateConnector(t.Context(), &api.CreateConnectorReq{Connector: &api.Connector{
		Id: bad, Type: "gitlab", Name: "GitLab", Config: []byte(`{"baseURL":"https://gitlab.example.com","clientID":"app",` +
			`"redirectURI":"` + env.issuer + `/callback","rootCAData":"` + base64.StdEncoding.EncodeToString([]byte("no certificate")) + `"}`),
	}}); err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	t.Cleanup(func() {
		_, _ = env.raw.DeleteConnector(context.Background(), &api.DeleteConnectorReq{Id: bad}) //nolint:errcheck // best-effort cleanup
	})
	if pg := env.tryRedirect(t, bad, "openid email groups"); pg.status/100 == 3 {
		t.Errorf("a connector whose rootCAData holds no certificate redirected to %s", pg.location)
	}

	id, inputs = gitlab(map[string]property.Value{"inheritedGroups": property.New(true)})
	err := env.connector(t, tokenGitLabConnector, inputs)
	if env.api < 4 {
		if err == nil || !strings.Contains(err.Error(), "inheritedGroups needs Dex v2.46") {
			t.Errorf("inheritedGroups on Dex v2.45 = %v, want a refusal", err)
		}
		return
	}
	if err != nil {
		t.Fatalf("create with inheritedGroups: %v", err)
	}
	if scope := scopeOf(t, id); scope != "read_user openid read_api" {
		t.Errorf("scope with inheritedGroups = %q, want \"read_user openid read_api\"", scope)
	}
}

// GoogleConnector: scopes replace Dex's default profile and email after openid.
func TestLive_AuthorizationRedirect_Google(t *testing.T) {
	env := redirectEnvFrom(t)
	scopeOf := func(t *testing.T, cfg map[string]property.Value) string {
		t.Helper()
		id := liveID("google")
		if err := env.connector(t, tokenGoogleConnector, with(map[string]property.Value{
			"connectorId": str(id), "name": str("Google"), "clientId": str("app"), "clientSecret": str(ldapClientSecret),
			"redirectUri": str(env.issuer + "/callback"),
		}, cfg)); err != nil {
			t.Fatalf("create: %v", err)
		}
		loc := env.redirect(t, id, "openid email")
		if loc.Host != "accounts.google.com" {
			t.Errorf("redirect to %s, want accounts.google.com", loc.Host)
		}
		return loc.Query().Get("scope")
	}
	if scope := scopeOf(t, nil); scope != "openid profile email" {
		t.Errorf("default scope = %q, want \"openid profile email\"", scope)
	}
	if scope := scopeOf(t, map[string]property.Value{"scopes": strs("email")}); scope != "openid email" {
		t.Errorf("scope with scopes [email] = %q, want \"openid email\"", scope)
	}
}

// AzureMicrosoftConnector: apiUrl, promptType, domainHint and scopes shape
// the authorization request; Dex opens the connector with groupNameFormat
// "id" but not with a value it does not know; clientAssertion replaces the
// secret on Dex v2.46 and is refused on v2.45. The rest is not observable
// without Microsoft.
func TestLive_AuthorizationRedirect_Microsoft(t *testing.T) {
	env := redirectEnvFrom(t)
	microsoft := func(cfg map[string]property.Value) (string, map[string]property.Value) {
		id := liveID("microsoft")
		inputs := with(map[string]property.Value{
			"connectorId": str(id), "name": str("Microsoft"), "tenant": str("contoso.onmicrosoft.com"),
			"clientId": str("app"), "clientSecret": str(ldapClientSecret), "redirectUri": str(env.issuer + "/callback"),
		}, cfg)
		for k, v := range inputs {
			if v.IsNull() {
				delete(inputs, k)
			}
		}
		return id, inputs
	}
	request := func(t *testing.T, cfg map[string]property.Value) *url.URL {
		t.Helper()
		id, inputs := microsoft(cfg)
		if err := env.connector(t, tokenAzureMicrosoftConnector, inputs); err != nil {
			t.Fatalf("create: %v", err)
		}
		return env.redirect(t, id, "openid email")
	}

	defaults := request(t, nil)
	if q := defaults.Query(); defaults.Host != "login.microsoftonline.com" || defaults.Path != "/contoso.onmicrosoft.com/oauth2/v2.0/authorize" ||
		q.Get("scope") != "user.read" || q.Has("prompt") || q.Has("domain_hint") {
		t.Errorf("defaults: redirect to %s%s with scope %q, prompt %q, domain_hint %q; want login.microsoftonline.com, user.read, neither",
			defaults.Host, defaults.Path, q.Get("scope"), q.Get("prompt"), q.Get("domain_hint"))
	}
	set := request(t, map[string]property.Value{
		"apiUrl": str("https://login.example.com"), "promptType": str("select_account"), "domainHint": str("contoso.com"),
		"scopes": strs("openid", "profile", "user.read"), "groupNameFormat": str("id"),
	})
	if q := set.Query(); set.Host != "login.example.com" || q.Get("scope") != "openid profile user.read" ||
		q.Get("prompt") != "select_account" || q.Get("domain_hint") != "contoso.com" {
		t.Errorf("redirect to %s with scope %q, prompt %q, domain_hint %q; want login.example.com, \"openid profile user.read\", select_account, contoso.com",
			set.Host, q.Get("scope"), q.Get("prompt"), q.Get("domain_hint"))
	}

	// The control for groupNameFormat: Dex refuses to open the connector with
	// a value it does not know, which preview refuses.
	bad := liveID("microsoft-bad-format")
	if _, err := env.raw.CreateConnector(t.Context(), &api.CreateConnectorReq{Connector: &api.Connector{
		Id: bad, Type: "microsoft", Name: "Microsoft", Config: []byte(`{"clientID":"app","redirectURI":"` + env.issuer +
			`/callback","tenant":"contoso.onmicrosoft.com","groupNameFormat":"ID"}`),
	}}); err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	t.Cleanup(func() {
		_, _ = env.raw.DeleteConnector(context.Background(), &api.DeleteConnectorReq{Id: bad}) //nolint:errcheck // best-effort cleanup
	})
	if pg := env.tryRedirect(t, bad, "openid email"); pg.status/100 == 3 {
		t.Errorf("a connector with groupNameFormat \"ID\" redirected to %s", pg.location)
	}

	id, inputs := microsoft(map[string]property.Value{"clientSecret": property.New(property.Null), "clientAssertion": str("/var/run/secrets/azure/token")})
	err := env.connector(t, tokenAzureMicrosoftConnector, inputs)
	if env.api < 4 {
		if err == nil || !strings.Contains(err.Error(), "clientAssertion needs Dex v2.46") {
			t.Errorf("clientAssertion on Dex v2.45 = %v, want a refusal", err)
		}
		return
	}
	if err != nil {
		t.Fatalf("create with clientAssertion: %v", err)
	}
	// Dex reads the assertion file only at the token request.
	if loc := env.redirect(t, id, "openid email"); loc.Host != "login.microsoftonline.com" {
		t.Errorf("redirect with clientAssertion to %s", loc.Host)
	}
}
