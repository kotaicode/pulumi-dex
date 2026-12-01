//go:build dexlive

package resources

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	api "github.com/dexidp/dex/api/v2"
	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi-go-provider/integration"
	"github.com/pulumi/pulumi/sdk/v3/go/property"

	"github.com/kotaicode/pulumi-dex/pkg/provider"
)

// =============================================================================
// Access restrictions through Dex (v2.46)
//
// Dex stores a client's allowedConnectors without checking it, so only logins
// prove that it is enforced. The tests set it through the provider and log in
// through the LDAP connector of the LDAP login tests (see
// ldap_login_live_test.go for the environment). On Dex v2.45 they skip, and
// separate tests prove that the provider refuses the fields before writing
// anything.
// =============================================================================

// tokenResponse is Dex's answer at the token endpoint.
type tokenResponse struct {
	status       int
	IDToken      string `json:"id_token"`
	RefreshToken string `json:"refresh_token"`
	Error        string `json:"error"`
	Description  string `json:"error_description"`
}

func (env ldapLoginEnv) token(t *testing.T, clientID string, form url.Values) tokenResponse {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, env.issuer+"/token", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(clientID, ldapClientSecret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("token request: %v", err)
	}
	defer resp.Body.Close() //nolint:errcheck // read-only response body
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var tok tokenResponse
	if err := json.Unmarshal(body, &tok); err != nil {
		t.Fatalf("token response (HTTP %d) is not JSON", resp.StatusCode)
	}
	tok.status = resp.StatusCode
	return tok
}

func (env ldapLoginEnv) passwordGrant(t *testing.T, clientID, scope string) tokenResponse {
	t.Helper()
	return env.token(t, clientID, url.Values{"grant_type": {"password"}, "username": {"alice"},
		"password": {"alice-synthetic-password"}, "scope": {scope}})
}

func (env ldapLoginEnv) refreshGrant(t *testing.T, clientID, refreshToken string) tokenResponse {
	t.Helper()
	return env.token(t, clientID, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}})
}

// authorize sends an authorization request to path ("/auth", or
// "/auth/CONNECTOR" for one connector) without following redirects and
// returns the status, the Location header and the body.
func (env ldapLoginEnv) authorize(t *testing.T, path, clientID string, extra url.Values) (int, string, string) {
	t.Helper()
	q := url.Values{"client_id": {clientID}, "redirect_uri": {"http://127.0.0.1/callback"}, "response_type": {"code"},
		"scope": {"openid"}, "state": {"live-state"}}
	for k, v := range extra {
		q[k] = v
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, env.issuer+path+"?"+q.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatalf("authorization request: %v", err)
	}
	defer resp.Body.Close() //nolint:errcheck // read-only response body
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header.Get("Location"), string(body)
}

func liveGetClient(t *testing.T, s integration.Server, id string) property.Map {
	t.Helper()
	resp, err := s.Invoke(p.InvokeRequest{Token: "dex:resources:getClient", Args: property.NewMap(map[string]property.Value{"id": str(id)})})
	if err != nil || len(resp.Failures) > 0 {
		t.Fatalf("getClient: %v %v", err, resp.Failures)
	}
	return resp.Return
}

// rawDex is a direct API client for setup that the provider does not manage.
func rawDex(t *testing.T) api.DexClient {
	t.Helper()
	return rawDexAt(t, os.Getenv("DEX_LIVE_HOST"))
}

// rawDexAt is rawDex for the Dex API at host.
func rawDexAt(t *testing.T, host string) api.DexClient {
	t.Helper()
	raw := &provider.DexConfig{Host: host, Plaintext: ptrBool(true)}
	if err := raw.Configure(t.Context()); err != nil {
		t.Fatal(err)
	}
	return raw.Client
}

func accessClientProgram(id string, extra map[string]property.Value) property.Map {
	return property.NewMap(with(map[string]property.Value{
		"clientId": str(id), "name": str("Access test"), "secret": str(ldapClientSecret),
		"redirectUris": strs("http://127.0.0.1/callback"),
	}, extra))
}

// clientFieldsV246 are the client inputs that Dex v2.45 would drop, each with
// a value for the refusal test.
var clientFieldsV246 = []struct {
	field string
	value property.Value
}{
	{"allowedConnectors", strs("ldap-login")},
	{"refreshTokenLifetime", str("session")},
	{"postLogoutRedirectUris", strs("https://app.example.com/bye")},
	{"backchannelLogoutUri", str("https://app.example.com/backchannel")},
	{"ssoSharedWith", strs("*")},
}

// On Dex v2.45, client fields from v2.46 would be dropped without an error, so
// the provider refuses them before writing anything: on create and on update,
// in preview and in apply.
func TestLive_ClientFieldsRefusedOnV245(t *testing.T) {
	if minor := liveMinor(t); minor == 0 || minor >= 46 {
		t.Skip("only for Dex v2.45")
	}
	s := liveProvider(t)
	raw := rawDex(t)
	urn := testURN("dex:resources:Client")

	for _, tc := range clientFieldsV246 {
		t.Run(tc.field, func(t *testing.T) {
			clientID := liveID("v245-client")
			t.Cleanup(func() {
				_, _ = raw.DeleteClient(context.Background(), &api.DeleteClientReq{Id: clientID}) //nolint:errcheck // best-effort cleanup
			})
			program := accessClientProgram(clientID, map[string]property.Value{tc.field: tc.value})
			checked, err := s.Check(p.CheckRequest{Urn: urn, Inputs: program})
			if err != nil || len(checked.Failures) > 0 {
				t.Fatalf("Check: %v %v", err, checked.Failures)
			}
			for _, dryRun := range []bool{true, false} {
				_, err := s.Create(p.CreateRequest{Urn: urn, Properties: checked.Inputs, DryRun: dryRun})
				if err == nil || !strings.Contains(err.Error(), "needs Dex v2.46") {
					t.Errorf("create, dryRun=%v: err = %v, want the version refusal", dryRun, err)
				}
			}
			if _, err := raw.GetClient(t.Context(), &api.GetClientReq{Id: clientID}); err == nil {
				t.Error("the refused create wrote the client to Dex")
			}

			// An existing client: adding the field is refused and Dex keeps the client as it was.
			before := accessClientProgram(clientID, nil)
			oldInputs, err := s.Check(p.CheckRequest{Urn: urn, Inputs: before})
			if err != nil || len(oldInputs.Failures) > 0 {
				t.Fatalf("Check: %v %v", err, oldInputs.Failures)
			}
			created, err := s.Create(p.CreateRequest{Urn: urn, Properties: oldInputs.Inputs})
			if err != nil {
				t.Fatalf("Create without the field: %v", err)
			}
			after := accessClientProgram(clientID, map[string]property.Value{"name": str("Renamed"), tc.field: tc.value})
			checked, err = s.Check(p.CheckRequest{Urn: urn, State: oldInputs.Inputs, Inputs: after})
			if err != nil || len(checked.Failures) > 0 {
				t.Fatalf("Check: %v %v", err, checked.Failures)
			}
			for _, dryRun := range []bool{true, false} {
				_, err := s.Update(p.UpdateRequest{ID: clientID, Urn: urn, State: created.Properties, OldInputs: oldInputs.Inputs,
					Inputs: checked.Inputs, DryRun: dryRun})
				if err == nil || !strings.Contains(err.Error(), "needs Dex v2.46") {
					t.Errorf("update, dryRun=%v: err = %v, want the version refusal", dryRun, err)
				}
			}
			if got, err := raw.GetClient(t.Context(), &api.GetClientReq{Id: clientID}); err != nil || got.GetClient().GetName() != "Access test" {
				t.Errorf("after the refused update Dex has name %q (err %v), want it unchanged", got.GetClient().GetName(), err)
			}
		})
	}

	// getClient works on v2.45 and reports none of the fields.
	t.Run("getClient", func(t *testing.T) {
		clientID := liveID("v245-get")
		t.Cleanup(func() {
			_, _ = raw.DeleteClient(context.Background(), &api.DeleteClientReq{Id: clientID}) //nolint:errcheck // best-effort cleanup
		})
		if _, err := raw.CreateClient(t.Context(), &api.CreateClientReq{Client: &api.Client{
			Id: clientID, Secret: ldapClientSecret, Name: "Access test", RedirectUris: []string{"http://127.0.0.1/callback"},
		}}); err != nil {
			t.Fatal(err)
		}
		got := liveGetClient(t, s, clientID)
		for _, tc := range clientFieldsV246 {
			if !cleared(got, tc.field) {
				t.Errorf("getClient on v2.45: %s = %v, want none", tc.field, got.Get(tc.field))
			}
		}
	})
}

func TestLive_ClientAllowedConnectors(t *testing.T) {
	if liveMinor(t) < 46 {
		t.Skip("needs Dex v2.46; TestLive_ClientFieldsRefusedOnV245 covers v2.45")
	}
	s := liveProvider(t)
	raw := rawDex(t)
	urn := testURN("dex:resources:Client")
	clientID := liveID("access-client")
	t.Cleanup(func() {
		_, _ = raw.DeleteClient(context.Background(), &api.DeleteClientReq{Id: clientID}) //nolint:errcheck // best-effort cleanup
	})

	env := ldapLoginEnvFrom(t)
	otherID := liveID("access-other")
	if _, err := raw.CreateConnector(t.Context(), &api.CreateConnectorReq{Connector: &api.Connector{
		Id: otherID, Type: "github", Name: "Not allowed",
		Config: []byte(`{"clientID":"x","clientSecret":"live-synthetic","redirectURI":"http://127.0.0.1:5556/dex/callback"}`),
	}}); err != nil {
		t.Fatalf("create the extra connector: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = raw.DeleteConnector(ctx, &api.DeleteConnectorReq{Id: otherID})         //nolint:errcheck // best-effort cleanup
		_, _ = raw.DeleteConnector(ctx, &api.DeleteConnectorReq{Id: env.connectorID}) //nolint:errcheck // best-effort cleanup
	})
	conn := &ldapConnectorUnderTest{s: s}
	conn.apply(t, ldapProgram(env, map[string]property.Value{
		"host": str(env.tlsHost), "rootCaPem": str(env.ca), "bindDn": str(ldapBindDN), "bindPassword": str(ldapBindPassword),
	}))

	var inputs, state property.Map
	apply := func(t *testing.T, allowed ...string) {
		t.Helper()
		program := accessClientProgram(clientID, map[string]property.Value{"allowedConnectors": strs(allowed...)})
		checked, err := s.Check(p.CheckRequest{Urn: urn, State: inputs, Inputs: program})
		if err != nil || len(checked.Failures) > 0 {
			t.Fatalf("Check: %v %v", err, checked.Failures)
		}
		if inputs.Len() == 0 {
			created, err := s.Create(p.CreateRequest{Urn: urn, Properties: checked.Inputs})
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			state = created.Properties
		} else {
			updated, err := s.Update(p.UpdateRequest{ID: clientID, Urn: urn, State: state, OldInputs: inputs, Inputs: checked.Inputs})
			if err != nil {
				t.Fatalf("Update: %v", err)
			}
			state = updated.Properties
		}
		inputs = checked.Inputs
		got, err := raw.GetClient(t.Context(), &api.GetClientReq{Id: clientID})
		if err != nil || strings.Join(got.GetClient().GetAllowedConnectors(), ",") != strings.Join(allowed, ",") {
			t.Fatalf("Dex stores %v (err %v), want %v", got.GetClient().GetAllowedConnectors(), err, allowed)
		}
	}
	const notAllowed = "Connector not allowed for this client"

	var refreshToken string
	t.Run("allowed connector: password grant and refresh work", func(t *testing.T) {
		apply(t, env.connectorID)
		tok := env.passwordGrant(t, clientID, "openid email offline_access")
		if tok.status != http.StatusOK || tok.IDToken == "" || tok.RefreshToken == "" {
			t.Fatalf("password grant: HTTP %d %s %s, refresh token issued %v", tok.status, tok.Error, tok.Description, tok.RefreshToken != "")
		}
		refreshed := env.refreshGrant(t, clientID, tok.RefreshToken)
		if refreshed.status != http.StatusOK || refreshed.RefreshToken == "" {
			t.Fatalf("refresh: HTTP %d %s %s", refreshed.status, refreshed.Error, refreshed.Description)
		}
		refreshToken = refreshed.RefreshToken

		if got, _ := allowedOf(liveGetClient(t, s, clientID)); strings.Join(got, ",") != env.connectorID {
			t.Errorf("getClient: allowedConnectors = %v", got)
		}
	})

	t.Run("login page lists only allowed connectors", func(t *testing.T) {
		apply(t, env.connectorID, "local")
		status, _, body := env.authorize(t, "/auth", clientID, nil)
		if status != http.StatusOK || !strings.Contains(body, "/auth/"+env.connectorID+"?") || !strings.Contains(body, "/auth/local?") {
			t.Errorf("login page (HTTP %d) does not list both allowed connectors", status)
		}
		if strings.Contains(body, "/auth/"+otherID) {
			t.Error("login page lists a connector the client is not allowed to use")
		}

		// Control: a client without a restriction sees the extra connector.
		openID := liveID("access-open")
		t.Cleanup(func() {
			_, _ = raw.DeleteClient(context.Background(), &api.DeleteClientReq{Id: openID}) //nolint:errcheck // best-effort cleanup
		})
		if _, err := raw.CreateClient(t.Context(), &api.CreateClientReq{Client: &api.Client{
			Id: openID, Secret: ldapClientSecret, Name: "Open", RedirectUris: []string{"http://127.0.0.1/callback"},
		}}); err != nil {
			t.Fatal(err)
		}
		if status, _, body := env.authorize(t, "/auth", openID, nil); status != http.StatusOK || !strings.Contains(body, "/auth/"+otherID+"?") {
			t.Errorf("control: login page of an unrestricted client (HTTP %d) does not list %s", status, otherID)
		}
	})

	// Dex checks the list at three points of the authorization flow.
	t.Run("authorization request for a connector that is not allowed", func(t *testing.T) {
		// connector_id picks from the connectors the client may use.
		status, location, body := env.authorize(t, "/auth", clientID, url.Values{"connector_id": {otherID}})
		if status != http.StatusBadRequest || !strings.Contains(body, "Connector ID does not match a valid Connector") {
			t.Errorf("connector_id: HTTP %d, Location %q: want Dex's error page", status, location)
		}
		status, location, _ = env.authorize(t, "/auth", clientID, url.Values{"connector_id": {env.connectorID}})
		if status/100 != 3 || !strings.Contains(location, "/auth/"+env.connectorID) {
			t.Errorf("control: allowed connector_id gave HTTP %d, Location %q", status, location)
		}

		// The connector's own login URL.
		status, _, body = env.authorize(t, "/auth/"+otherID, clientID, nil)
		if status != http.StatusForbidden || !strings.Contains(body, notAllowed) {
			t.Errorf("login URL of the connector: HTTP %d, want 403 with %q", status, notAllowed)
		}

		// connector_id in a request to another connector's login URL is sent
		// back to the client.
		status, location, _ = env.authorize(t, "/auth/"+env.connectorID, clientID, url.Values{"connector_id": {otherID}})
		loc, err := url.Parse(location)
		if err != nil || status/100 != 3 || !strings.HasPrefix(location, "http://127.0.0.1/callback") ||
			loc.Query().Get("error") != "invalid_request" || !strings.Contains(loc.Query().Get("error_description"), notAllowed) {
			t.Errorf("connector_id in a login request: HTTP %d, Location %q: want a redirect to the callback with %q", status, location, notAllowed)
		}
	})

	t.Run("connector removed from the list: password grant and refresh refused", func(t *testing.T) {
		if refreshToken == "" {
			t.Skip("no refresh token from the first scenario")
		}
		apply(t, "some-other-id")
		tok := env.passwordGrant(t, clientID, "openid email")
		if tok.status != http.StatusBadRequest || !strings.Contains(tok.Description, notAllowed) {
			t.Errorf("password grant: HTTP %d %s %q, want %q", tok.status, tok.Error, tok.Description, notAllowed)
		}
		refreshed := env.refreshGrant(t, clientID, refreshToken)
		if refreshed.status != http.StatusBadRequest || !strings.Contains(refreshed.Description, notAllowed) {
			t.Errorf("refresh with a token issued while the connector was allowed: HTTP %d %s %q, want %q",
				refreshed.status, refreshed.Error, refreshed.Description, notAllowed)
		}
	})

	if err := s.Delete(p.DeleteRequest{ID: clientID, Urn: urn, Properties: state}); err != nil {
		t.Errorf("Delete client: %v", err)
	}
	if err := s.Delete(p.DeleteRequest{ID: env.connectorID, Urn: testURN(tokenLdapConnector), Properties: conn.state}); err != nil {
		t.Errorf("Delete connector: %v", err)
	}
}

func liveGetConnector(t *testing.T, s integration.Server, id string) property.Map {
	t.Helper()
	resp, err := s.Invoke(p.InvokeRequest{Token: "dex:resources:getConnector", Args: property.NewMap(map[string]property.Value{"id": str(id)})})
	if err != nil || len(resp.Failures) > 0 {
		t.Fatalf("getConnector: %v %v", err, resp.Failures)
	}
	return resp.Return
}

// On Dex v2.45, connector grant types would be dropped without an error, so the
// provider refuses them before writing anything.
func TestLive_ConnectorGrantTypesRefusedOnV245(t *testing.T) {
	if minor := liveMinor(t); minor == 0 || minor >= 46 {
		t.Skip("only for Dex v2.45")
	}
	s := liveProvider(t)
	raw := rawDex(t)
	urn := testURN(tokenLdapConnector)
	id := liveID("grant-ldap")
	t.Cleanup(func() {
		_, _ = raw.DeleteConnector(context.Background(), &api.DeleteConnectorReq{Id: id}) //nolint:errcheck // best-effort cleanup
	})
	program := ldapProgram(ldapLoginEnv{connectorID: id}, map[string]property.Value{
		"host": str("ldap.example.com:636"), "grantTypes": strs("password"),
	})
	checked, err := s.Check(p.CheckRequest{Urn: urn, Inputs: property.NewMap(program)})
	if err != nil || len(checked.Failures) > 0 {
		t.Fatalf("Check: %v %v", err, checked.Failures)
	}
	for _, dryRun := range []bool{true, false} {
		_, err := s.Create(p.CreateRequest{Urn: urn, Properties: checked.Inputs, DryRun: dryRun})
		if err == nil || !strings.Contains(err.Error(), "needs Dex v2.46") {
			t.Errorf("create, dryRun=%v: err = %v, want the version refusal", dryRun, err)
		}
	}
	if got := storedConnector(t, raw, id); got != nil {
		t.Errorf("the refused create wrote %v", got)
	}

	// getConnector works on v2.45 and reports no restriction.
	if _, err := raw.CreateConnector(t.Context(), &api.CreateConnectorReq{Connector: &api.Connector{
		Id: id, Type: "ldap", Name: "Grant types", Config: []byte(`{"host":"ldap.example.com:636"}`),
	}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := grantTypesOf(liveGetConnector(t, s, id)); len(got) != 0 {
		t.Errorf("getConnector on v2.45: grantTypes = %v, want none", got)
	}
}

func TestLive_ConnectorGrantTypes(t *testing.T) {
	if liveMinor(t) < 46 {
		t.Skip("needs Dex v2.46; TestLive_ConnectorGrantTypesRefusedOnV245 covers v2.45")
	}
	s := liveProvider(t)
	raw := rawDex(t)
	urn := testURN(tokenLdapConnector)

	env := ldapLoginEnvFrom(t)
	clientID := liveID("grant-client")
	if _, err := raw.CreateClient(t.Context(), &api.CreateClientReq{Client: &api.Client{
		Id: clientID, Secret: ldapClientSecret, Name: "Grant types", RedirectUris: []string{"http://127.0.0.1/callback"},
	}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = raw.DeleteClient(ctx, &api.DeleteClientReq{Id: clientID})              //nolint:errcheck // best-effort cleanup
		_, _ = raw.DeleteConnector(ctx, &api.DeleteConnectorReq{Id: env.connectorID}) //nolint:errcheck // best-effort cleanup
	})
	conn := &ldapConnectorUnderTest{s: s}
	apply := func(t *testing.T, grantTypes ...string) {
		t.Helper()
		conn.apply(t, ldapProgram(env, map[string]property.Value{
			"host": str(env.tlsHost), "rootCaPem": str(env.ca), "bindDn": str(ldapBindDN), "bindPassword": str(ldapBindPassword),
			"grantTypes": strs(grantTypes...),
		}))
		if got := storedConnector(t, raw, env.connectorID).GetGrantTypes(); strings.Join(got, ",") != strings.Join(grantTypes, ",") {
			t.Fatalf("Dex stores grant types %v, want %v", got, grantTypes)
		}
	}
	const unsupported = "Requested connector does not support this grant type"

	t.Run("authorization_code only: password grant refused", func(t *testing.T) {
		apply(t, "authorization_code")
		tok := env.passwordGrant(t, clientID, "openid email")
		if tok.status != http.StatusBadRequest || !strings.Contains(tok.Description, unsupported) {
			t.Errorf("password grant: HTTP %d %s %q, want %q", tok.status, tok.Error, tok.Description, unsupported)
		}
	})

	t.Run("password only: no refresh token", func(t *testing.T) {
		apply(t, "password")
		tok := env.passwordGrant(t, clientID, "openid email offline_access")
		if tok.status != http.StatusOK || tok.IDToken == "" {
			t.Fatalf("password grant: HTTP %d %s %q", tok.status, tok.Error, tok.Description)
		}
		if tok.RefreshToken != "" {
			t.Error("Dex issued a refresh token although the connector does not allow refresh_token")
		}
	})

	t.Run("password and refresh_token: refresh works", func(t *testing.T) {
		apply(t, "password", "refresh_token")
		tok := env.passwordGrant(t, clientID, "openid email offline_access")
		if tok.status != http.StatusOK || tok.RefreshToken == "" {
			t.Fatalf("password grant: HTTP %d %s %q, refresh token issued %v", tok.status, tok.Error, tok.Description, tok.RefreshToken != "")
		}
		if refreshed := env.refreshGrant(t, clientID, tok.RefreshToken); refreshed.status != http.StatusOK || refreshed.IDToken == "" {
			t.Errorf("refresh: HTTP %d %s %q", refreshed.status, refreshed.Error, refreshed.Description)
		}
		if got, _ := grantTypesOf(liveGetConnector(t, s, env.connectorID)); strings.Join(got, ",") != "password,refresh_token" {
			t.Errorf("getConnector: grantTypes = %v", got)
		}
	})

	t.Run("empty list: everything allowed again", func(t *testing.T) {
		apply(t)
		tok := env.passwordGrant(t, clientID, "openid email offline_access")
		if tok.status != http.StatusOK || tok.RefreshToken == "" {
			t.Errorf("password grant: HTTP %d %s %q, refresh token issued %v", tok.status, tok.Error, tok.Description, tok.RefreshToken != "")
		}
	})

	if err := s.Delete(p.DeleteRequest{ID: env.connectorID, Urn: urn, Properties: conn.state}); err != nil {
		t.Errorf("Delete connector: %v", err)
	}
}
