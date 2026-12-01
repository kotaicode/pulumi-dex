package resources

import (
	"strings"
	"testing"

	api "github.com/dexidp/dex/api/v2"
	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi/sdk/v3/go/property"
)

// =============================================================================
// GitLabConnector and GoogleConnector field parity with Dex
//
// GitLab: inheritedGroups (Dex v2.46) and rootCaPem, sent as Dex's
// rootCAData. Google: scopes and fetchTransitiveGroupMembership. The new
// fields have no defaults, so a program that does not set them sends the
// same config as before.
// =============================================================================

func gitLabInputs(extra map[string]property.Value) map[string]property.Value {
	return with(map[string]property.Value{
		"connectorId": str("conn"), "name": str("GitLab"), "clientId": str("app"),
		"clientSecret": str(canary), "redirectUri": str("https://dex.example.com/callback"),
	}, extra)
}

func googleInputs(extra map[string]property.Value) map[string]property.Value {
	return with(map[string]property.Value{
		"connectorId": str("conn"), "name": str("Google"), "clientId": str("app"),
		"clientSecret": str(canary), "redirectUri": str("https://dex.example.com/callback"),
	}, extra)
}

// storedConfig creates the connector and returns the config Dex stored.
func storedConfig(t *testing.T, dex *fakeDex, token string, inputs map[string]property.Value) string {
	t.Helper()
	_, created, _ := createFor(t, dex, token, inputs)
	dex.mu.Lock()
	defer dex.mu.Unlock()
	return string(dex.connectors[created.ID].Config)
}

func TestGitLabConnector_parityWireFormat(t *testing.T) {
	ca := testCAPEM(t)
	got := storedConfig(t, newFakeDex(), tokenGitLabConnector, gitLabInputs(map[string]property.Value{
		"inheritedGroups": property.New(true), "rootCaPem": str(ca),
	}))
	want := `{"baseURL":"https://gitlab.com","clientID":"app","clientSecret":"` + canary + `","redirectURI":"https://dex.example.com/callback",` +
		`"useLoginAsID":false,"getGroupsPermission":false,"inheritedGroups":true,"rootCAData":"` + jsonBase64(ca) + `"}`
	if !jsonEqual([]byte(got), []byte(want)) {
		t.Errorf("stored config:\n got %s\nwant %s", got, want)
	}
	if got := storedConfig(t, newFakeDex(), tokenGitLabConnector, gitLabInputs(map[string]property.Value{"inheritedGroups": property.New(false)})); !strings.Contains(got, `"inheritedGroups":false`) {
		t.Errorf("inheritedGroups false is not written: %s", got)
	}
	// A program without the new fields sends what 0.15.0 sent.
	if got := storedConfig(t, newFakeDex(), tokenGitLabConnector, gitLabInputs(nil)); !jsonEqual([]byte(got), []byte(`{"baseURL":"https://gitlab.com",`+
		`"clientID":"app","clientSecret":"`+canary+`","redirectURI":"https://dex.example.com/callback","useLoginAsID":false,"getGroupsPermission":false}`)) {
		t.Errorf("config without the new fields = %s", got)
	}
}

func TestGoogleConnector_parityWireFormat(t *testing.T) {
	got := storedConfig(t, newFakeDex(), tokenGoogleConnector, googleInputs(map[string]property.Value{
		"scopes": strs("email", "groups"), "fetchTransitiveGroupMembership": property.New(true),
	}))
	want := `{"clientID":"app","clientSecret":"` + canary + `","redirectURI":"https://dex.example.com/callback","promptType":"consent",` +
		`"scopes":["email","groups"],"fetchTransitiveGroupMembership":true}`
	if !jsonEqual([]byte(got), []byte(want)) {
		t.Errorf("stored config:\n got %s\nwant %s", got, want)
	}
	if got := storedConfig(t, newFakeDex(), tokenGoogleConnector, googleInputs(nil)); !jsonEqual([]byte(got), []byte(`{"clientID":"app",`+
		`"clientSecret":"`+canary+`","redirectURI":"https://dex.example.com/callback","promptType":"consent"}`)) {
		t.Errorf("config without the new fields = %s", got)
	}
}

// rootCaPem must hold a certificate: Dex would fail to open the connector.
func TestGitLabConnector_rootCaPemAtPreview(t *testing.T) {
	failures := checkFailures(t, tokenGitLabConnector, gitLabInputs(map[string]property.Value{"rootCaPem": str("not a certificate " + canary)}))
	wantFailure(t, failures, "rootCaPem", "no PEM-encoded certificate")
	assertNoValueInFailures(t, failures)
	for name, v := range map[string]property.Value{"certificate": str(testCAPEM(t)), "unknown": property.New(property.Computed)} {
		if f := checkFailures(t, tokenGitLabConnector, gitLabInputs(map[string]property.Value{"rootCaPem": v})); len(f) > 0 {
			t.Errorf("%s: %v", name, f)
		}
	}
}

// A rootCAData that is not base64 cannot be read back as rootCaPem.
func TestGitLabConnector_unreadableRootCAData(t *testing.T) {
	dex := newFakeDex()
	dex.connectors["conn"] = &api.Connector{Id: "conn", Type: "gitlab", Name: "GitLab",
		Config: []byte(`{"clientID":"app","clientSecret":"` + canary + `","rootCAData":"-----BEGIN CERTIFICATE-----"}`)}
	_, err := newProviderAgainst(t, dex).Read(p.ReadRequest{ID: "conn", Urn: testURN(tokenGitLabConnector)})
	if err == nil || !strings.Contains(err.Error(), "rootCAData is not base64-encoded data") || strings.Contains(err.Error(), canary) {
		t.Errorf("Read = %v, want an error naming rootCAData without values", err)
	}
}

// inheritedGroups is a Dex v2.46 field; Dex v2.45 ignores it, so users would
// lose their inherited groups. true is refused there before any write; false,
// Dex v2.45's behaviour, is not.
func TestGitLabConnector_inheritedGroupsNeedDex246(t *testing.T) {
	dex := newFakeDex()
	dex.version = &api.VersionResp{Server: "v2.45.1", Api: 3}
	s := newProviderAgainst(t, dex)
	urn := testURN(tokenGitLabConnector)
	check := func(inputs map[string]property.Value) property.Map {
		t.Helper()
		checked, err := s.Check(p.CheckRequest{Urn: urn, Inputs: property.NewMap(inputs)})
		if err != nil || len(checked.Failures) > 0 {
			t.Fatalf("Check: %v %v", err, checked.Failures)
		}
		return checked.Inputs
	}
	on := check(gitLabInputs(map[string]property.Value{"inheritedGroups": property.New(true)}))
	for _, dryRun := range []bool{true, false} {
		_, err := s.Create(p.CreateRequest{Urn: urn, Properties: on, DryRun: dryRun})
		if err == nil || !strings.Contains(err.Error(), "GitLabConnector.inheritedGroups needs Dex v2.46") {
			t.Errorf("create (preview=%v) on Dex v2.45 = %v, want a refusal", dryRun, err)
		}
	}
	if dex.writes != 0 {
		t.Errorf("%d writes to Dex", dex.writes)
	}
	off := check(gitLabInputs(map[string]property.Value{"inheritedGroups": property.New(false)}))
	created, err := s.Create(p.CreateRequest{Urn: urn, Properties: off})
	if err != nil {
		t.Fatalf("inheritedGroups false on Dex v2.45: %v", err)
	}
	if _, err := s.Update(p.UpdateRequest{ID: created.ID, Urn: urn, State: created.Properties, OldInputs: off, Inputs: on}); err == nil ||
		!strings.Contains(err.Error(), "needs Dex v2.46") {
		t.Errorf("update to inheritedGroups true on Dex v2.45 = %v, want a refusal", err)
	}
}

// A value set outside Pulumi shows on refresh like the resources' other
// optional fields, and import adopts it.
func TestGitLabGoogle_parityFieldsRead(t *testing.T) {
	ca := testCAPEM(t)
	for _, tc := range []struct {
		name, token string
		inputs      map[string]property.Value
		remote      string
		field       string
	}{
		{"GitLab inheritedGroups", tokenGitLabConnector, gitLabInputs(nil),
			`{"baseURL":"https://gitlab.com","clientID":"app","clientSecret":"` + canary + `","redirectURI":"https://dex.example.com/callback",` +
				`"useLoginAsID":false,"getGroupsPermission":false,"inheritedGroups":true}`, "inheritedGroups"},
		{"GitLab rootCAData", tokenGitLabConnector, gitLabInputs(nil),
			`{"baseURL":"https://gitlab.com","clientID":"app","clientSecret":"` + canary + `","redirectURI":"https://dex.example.com/callback",` +
				`"useLoginAsID":false,"getGroupsPermission":false,"rootCAData":"` + jsonBase64(ca) + `"}`, "rootCaPem"},
		{"Google scopes", tokenGoogleConnector, googleInputs(nil),
			`{"clientID":"app","clientSecret":"` + canary + `","redirectURI":"https://dex.example.com/callback","promptType":"consent","scopes":["email"]}`, "scopes"},
		{"Google fetchTransitiveGroupMembership", tokenGoogleConnector, googleInputs(nil),
			`{"clientID":"app","clientSecret":"` + canary + `","redirectURI":"https://dex.example.com/callback","promptType":"consent","fetchTransitiveGroupMembership":true}`,
			"fetchTransitiveGroupMembership"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := readAfterRemoteConfig(t, tc.token, tc.inputs, tc.remote)
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if !inputSet(resp.Inputs, tc.field) {
				t.Errorf("refreshed inputs lack %s: %v", tc.field, resp.Inputs)
			}

			dex := newFakeDex()
			typ := "gitlab"
			if tc.token == tokenGoogleConnector {
				typ = "google"
			}
			dex.connectors["conn"] = &api.Connector{Id: "conn", Type: typ, Name: "Conn", Config: []byte(tc.remote)}
			imported, err := newProviderAgainst(t, dex).Read(p.ReadRequest{ID: "conn", Urn: testURN(tc.token)})
			if err != nil || !inputSet(imported.Inputs, tc.field) {
				t.Errorf("import: %v, inputs %v", err, imported.Inputs)
			}
			if tc.field == "rootCaPem" {
				var got string
				if v := imported.Inputs.Get("rootCaPem"); v.IsString() {
					got = v.AsString()
				}
				if got != ca {
					t.Errorf("imported rootCaPem = %q, want the PEM", got)
				}
			}
			assertNoPlainCanary(t, "imported inputs", property.New(imported.Inputs))
		})
	}
}
