package resources

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	api "github.com/dexidp/dex/api/v2"
	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi/sdk/v3/go/property"
)

// =============================================================================
// AzureMicrosoftConnector field parity with Dex
//
// The twelve settings of Dex's Microsoft connector that the resource lacked.
// clientSecret becomes optional: clientAssertion (Dex v2.46) can replace it,
// and exactly one of the two must be set. clientAssertion, batchGroupLookups
// and preferredUsernameField exist only in Dex v2.46.
// =============================================================================

func msInputs(extra map[string]property.Value) map[string]property.Value {
	m := with(map[string]property.Value{
		"connectorId": str("conn"), "name": str("Microsoft"), "tenant": str("contoso.onmicrosoft.com"),
		"clientId": str("app"), "clientSecret": str(canary), "redirectUri": str("https://dex.example.com/callback"),
	}, extra)
	for k, v := range m {
		if v.IsNull() {
			delete(m, k)
		}
	}
	return m
}

// allMicrosoftFields sets every field added in 0.16.0 except clientAssertion.
func allMicrosoftFields() map[string]property.Value {
	return map[string]property.Value{
		"onlySecurityGroups": property.New(true), "groupNameFormat": str("id"), "useGroupsAsWhitelist": property.New(true),
		"emailToLowercase": property.New(false), "batchGroupLookups": property.New(true),
		"apiUrl": str("https://login.microsoftonline.us"), "graphUrl": str("https://graph.microsoft.us"),
		"promptType": str("select_account"), "domainHint": str("contoso.com"), "scopes": strs("openid", "user.read"),
		"preferredUsernameField": str("mailNickname"),
	}
}

func TestAzureMicrosoftConnector_parityWireFormat(t *testing.T) {
	got := storedConfig(t, newFakeDex(), tokenAzureMicrosoftConnector, msInputs(allMicrosoftFields()))
	want := `{"clientID":"app","clientSecret":"` + canary + `","redirectURI":"https://dex.example.com/callback","tenant":"contoso.onmicrosoft.com",` +
		`"onlySecurityGroups":true,"groupNameFormat":"id","useGroupsAsWhitelist":true,"emailToLowercase":false,"batchGroupLookups":true,` +
		`"apiURL":"https://login.microsoftonline.us","graphURL":"https://graph.microsoft.us","promptType":"select_account",` +
		`"domainHint":"contoso.com","scopes":["openid","user.read"],"preferredUsernameField":"mailNickname"}`
	if !jsonEqual([]byte(got), []byte(want)) {
		t.Errorf("stored config:\n got %s\nwant %s", got, want)
	}

	assertion := storedConfig(t, newFakeDex(), tokenAzureMicrosoftConnector, msInputs(map[string]property.Value{
		"clientSecret": property.New(property.Null), "clientAssertion": str("/var/run/secrets/azure/tokens/azure-identity-token"),
	}))
	if !jsonEqual([]byte(assertion), []byte(`{"clientID":"app","redirectURI":"https://dex.example.com/callback","tenant":"contoso.onmicrosoft.com",`+
		`"clientAssertion":"/var/run/secrets/azure/tokens/azure-identity-token"}`)) {
		t.Errorf("config with clientAssertion = %s: no clientSecret key, the path as written", assertion)
	}

	// A program without the new fields sends what 0.15.0 sent.
	if got := storedConfig(t, newFakeDex(), tokenAzureMicrosoftConnector, msInputs(nil)); !jsonEqual([]byte(got), []byte(`{"clientID":"app",`+
		`"clientSecret":"`+canary+`","redirectURI":"https://dex.example.com/callback","tenant":"contoso.onmicrosoft.com"}`)) {
		t.Errorf("config without the new fields = %s", got)
	}
}

func TestAzureMicrosoftConnector_parityPreviewChecks(t *testing.T) {
	noSecret := map[string]property.Value{"clientSecret": property.New(property.Null)}
	for _, tc := range []struct {
		name  string
		extra map[string]property.Value
		prop  string
		parts []string
	}{
		{"neither credential", noSecret, "clientSecret", []string{"clientAssertion"}},
		{"both credentials", map[string]property.Value{"clientAssertion": str("/token")}, "clientAssertion", []string{"not both"}},
		{"groupNameFormat in another case", map[string]property.Value{"groupNameFormat": str("ID")}, "groupNameFormat", []string{`"name" or "id"`}},
		{"unknown preferredUsernameField", map[string]property.Value{"preferredUsernameField": str("upn")}, "preferredUsernameField", []string{`"onPremisesSamAccountName"`}},
		{"relative apiUrl", map[string]property.Value{"apiUrl": str("login.microsoftonline.us")}, "apiUrl", []string{"absolute http or https URL"}},
		{"graphUrl with another scheme", map[string]property.Value{"graphUrl": str("ftp://graph.microsoft.us")}, "graphUrl", []string{"absolute"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failures := checkFailures(t, tokenAzureMicrosoftConnector, msInputs(tc.extra))
			wantFailure(t, failures, tc.prop, tc.parts...)
			assertNoValueInFailures(t, failures)
		})
	}
	for name, extra := range map[string]map[string]property.Value{
		"every field":       allMicrosoftFields(),
		"assertion only":    with(noSecret, map[string]property.Value{"clientAssertion": str("/token")}),
		"unknown secret":    {"clientSecret": property.New(property.Computed)},
		"unknown assertion": {"clientAssertion": property.New(property.Computed)},
		"unknown values": {"groupNameFormat": property.New(property.Computed), "preferredUsernameField": property.New(property.Computed),
			"apiUrl": property.New(property.Computed)},
	} {
		if f := checkFailures(t, tokenAzureMicrosoftConnector, msInputs(extra)); len(f) > 0 {
			t.Errorf("%s: %v", name, f)
		}
	}
}

// clientAssertion, batchGroupLookups: true and preferredUsernameField are
// refused on Dex v2.45 before any write; the other new fields work there.
func TestAzureMicrosoftConnector_v246FieldsRefusedOnDex245(t *testing.T) {
	urn := testURN(tokenAzureMicrosoftConnector)
	v245 := func() (*fakeDex, interface {
		Check(p.CheckRequest) (p.CheckResponse, error)
		Create(p.CreateRequest) (p.CreateResponse, error)
	}) {
		dex := newFakeDex()
		dex.version = &api.VersionResp{Server: "v2.45.1", Api: 3}
		return dex, newProviderAgainst(t, dex)
	}
	for field, extra := range map[string]map[string]property.Value{
		"clientAssertion":        {"clientSecret": property.New(property.Null), "clientAssertion": str("/token")},
		"batchGroupLookups":      {"batchGroupLookups": property.New(true)},
		"preferredUsernameField": {"preferredUsernameField": str("email")},
	} {
		t.Run(field, func(t *testing.T) {
			dex, s := v245()
			checked, err := s.Check(p.CheckRequest{Urn: urn, Inputs: property.NewMap(msInputs(extra))})
			if err != nil || len(checked.Failures) > 0 {
				t.Fatalf("Check: %v %v", err, checked.Failures)
			}
			for _, dryRun := range []bool{true, false} {
				_, err := s.Create(p.CreateRequest{Urn: urn, Properties: checked.Inputs, DryRun: dryRun})
				if err == nil || !strings.Contains(err.Error(), "AzureMicrosoftConnector."+field+" needs Dex v2.46") {
					t.Errorf("create (preview=%v) on Dex v2.45 = %v, want a refusal", dryRun, err)
				}
			}
			if dex.writes != 0 {
				t.Errorf("%d writes to Dex", dex.writes)
			}
		})
	}
	t.Run("the other fields", func(t *testing.T) {
		extra := allMicrosoftFields()
		extra["batchGroupLookups"] = property.New(false)
		delete(extra, "preferredUsernameField")
		_, s := v245()
		checked, err := s.Check(p.CheckRequest{Urn: urn, Inputs: property.NewMap(msInputs(extra))})
		if err != nil || len(checked.Failures) > 0 {
			t.Fatalf("Check: %v %v", err, checked.Failures)
		}
		if _, err := s.Create(p.CreateRequest{Urn: urn, Properties: checked.Inputs}); err != nil {
			t.Errorf("create on Dex v2.45: %v", err)
		}
	})
}

// Values set outside Pulumi show on refresh like allowedGroups does, and
// import adopts them; a connector with an assertion and no secret imports
// without a clientSecret.
func TestAzureMicrosoftConnector_parityFieldsRead(t *testing.T) {
	remote := `{"clientID":"app","redirectURI":"https://dex.example.com/callback","tenant":"contoso.onmicrosoft.com",` +
		`"clientAssertion":"/token","onlySecurityGroups":true,"groupNameFormat":"id","useGroupsAsWhitelist":false,"emailToLowercase":true,` +
		`"batchGroupLookups":true,"apiURL":"https://login.microsoftonline.us","graphURL":"https://graph.microsoft.us","promptType":"",` +
		`"domainHint":"contoso.com","scopes":["user.read"],"preferredUsernameField":"email"}`
	fields := []string{"clientAssertion", "onlySecurityGroups", "groupNameFormat", "useGroupsAsWhitelist", "emailToLowercase",
		"batchGroupLookups", "apiUrl", "graphUrl", "promptType", "domainHint", "scopes", "preferredUsernameField"}

	resp, err := readAfterRemoteConfig(t, tokenAzureMicrosoftConnector, msInputs(nil), remote)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	for _, f := range fields {
		if !inputSet(resp.Inputs, f) {
			t.Errorf("refreshed inputs lack %s", f)
		}
	}
	if inputSet(resp.Inputs, "clientSecret") {
		t.Error("refreshed inputs have a clientSecret that Dex does not store")
	}

	dex := newFakeDex()
	dex.connectors["conn"] = &api.Connector{Id: "conn", Type: "microsoft", Name: "Microsoft", Config: []byte(remote)}
	imported, err := newProviderAgainst(t, dex).Read(p.ReadRequest{ID: "conn", Urn: testURN(tokenAzureMicrosoftConnector)})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	var got []string
	for k := range imported.Inputs.Keys() {
		got = append(got, k)
	}
	for _, f := range fields {
		if !slices.Contains(got, f) {
			t.Errorf("imported inputs lack %s: %v", f, got)
		}
	}
	// The empty promptType stays empty, not absent: the import writes back what Dex has.
	if v := imported.Inputs.Get("promptType"); !v.IsString() || v.AsString() != "" {
		t.Errorf("promptType = %v, want \"\"", v)
	}
}

// clientSecret is optional now and still a secret.
func TestAzureMicrosoftConnector_clientSecretOptionalAndSecret(t *testing.T) {
	resp, err := newTestProvider(t).GetSchema(p.GetSchemaRequest{})
	if err != nil {
		t.Fatalf("GetSchema: %v", err)
	}
	var schema struct {
		Resources map[string]struct {
			InputProperties map[string]struct {
				Secret bool `json:"secret"`
			} `json:"inputProperties"`
			RequiredInputs []string `json:"requiredInputs"`
		} `json:"resources"`
	}
	if err := json.Unmarshal([]byte(resp.Schema), &schema); err != nil {
		t.Fatal(err)
	}
	r := schema.Resources[tokenAzureMicrosoftConnector]
	if slices.Contains(r.RequiredInputs, "clientSecret") {
		t.Error("clientSecret is still required")
	}
	if !r.InputProperties["clientSecret"].Secret {
		t.Error("clientSecret is no longer secret")
	}
	if r.InputProperties["clientAssertion"].Secret {
		t.Error("clientAssertion, a file path, is secret")
	}
}
