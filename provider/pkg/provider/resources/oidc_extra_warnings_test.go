package resources

import (
	"strings"
	"testing"

	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi/sdk/v3/go/property"
)

// =============================================================================
// OIDC settings in free-form maps that Dex mishandles
//
// Connector.oidcConfig.extra, AzureOidcConnector.extraOidc and
// CognitoOidcConnector.extraOidc are merged into a Dex "oidc" config as given.
// Dex v2.45 and v2.46 read allowedGroups only with insecureEnableGroups: true
// and otherwise let every user in, and they refuse to open an OIDC connector
// with hostedDomains. Preview warns about both; nothing sent to Dex changes,
// and the warnings name keys, never values.
// =============================================================================

var oidcExtraTokens = []string{
	"dex:resources:Connector", "dex:resources:AzureOidcConnector", "dex:resources:CognitoOidcConnector",
}

// oidcExtraInputs returns valid inputs for token whose free-form OIDC map is
// extra; typed adds oidcConfig fields on the generic Connector.
func oidcExtraInputs(token string, extra property.Value, typed map[string]property.Value) map[string]property.Value {
	if token != "dex:resources:Connector" {
		m := typedOIDCInputs(token, "", property.Value{})
		m["extraOidc"] = extra
		return m
	}
	cfg := map[string]property.Value{
		"issuer": str("https://issuer.example.com"), "clientId": str("app"),
		"clientSecret": str(canary), "redirectUri": str("https://dex.example.com/callback"),
		"extra": extra,
	}
	for k, v := range typed {
		cfg[k] = v
	}
	return map[string]property.Value{
		"connectorId": str("conn"), "type": str("oidc"), "name": str("Conn"), "oidcConfig": obj(cfg),
	}
}

// oidcExtraName is how warnings name the free-form map of token.
func oidcExtraName(token string) string {
	if token == "dex:resources:Connector" {
		return "oidcConfig.extra"
	}
	return "extraOidc"
}

// checkWarnings runs Check and returns the warnings it logged; it fails the
// test if Check reports a failure, since these warnings never refuse inputs.
func checkWarnings(t *testing.T, token string, inputs map[string]property.Value) []string {
	t.Helper()
	rec := recordWarnings(t)
	if failures := checkFailures(t, token, inputs); len(failures) > 0 {
		t.Fatalf("inputs must stay accepted: %v", failures)
	}
	return rec.all()
}

func warningsAbout(messages []string, key string) []string {
	var found []string
	for _, m := range messages {
		if strings.Contains(m, "."+key) {
			found = append(found, m)
		}
	}
	return found
}

type oidcExtraCase struct {
	name  string
	extra property.Value
	typed map[string]property.Value
	warn  bool
}

func TestOIDCExtraAllowedGroups_warnsAtPreview(t *testing.T) {
	unknown := property.New(property.Computed)
	groups := strs(canary + "-group")
	for _, token := range oidcExtraTokens {
		cases := []oidcExtraCase{
			{"no flag", obj(map[string]property.Value{"allowedGroups": groups}), nil, true},
			{"spelling AllowedGroups", obj(map[string]property.Value{"AllowedGroups": groups}), nil, true},
			{"spelling allowedgroups", obj(map[string]property.Value{"allowedgroups": groups}), nil, true},
			{"flag false", obj(map[string]property.Value{"allowedGroups": groups, "insecureEnableGroups": property.New(false)}), nil, true},
			{"secret map", obj(map[string]property.Value{"allowedGroups": groups}).WithSecret(true), nil, true},
			{"empty list", obj(map[string]property.Value{"allowedGroups": property.New([]property.Value{})}), nil, false},
			{"flag true", obj(map[string]property.Value{"allowedGroups": groups, "insecureEnableGroups": property.New(true)}), nil, false},
			{"flag in another spelling", obj(map[string]property.Value{"allowedGroups": groups, "InsecureEnableGroups": property.New(true)}), nil, false},
			{"unknown groups", obj(map[string]property.Value{"allowedGroups": unknown}), nil, false},
			{"unknown flag", obj(map[string]property.Value{"allowedGroups": groups, "insecureEnableGroups": unknown}), nil, false},
			{"unknown map", unknown, nil, false},
			{"no key", obj(map[string]property.Value{"getUserInfo": property.New(true)}), nil, false},
		}
		if token == "dex:resources:Connector" {
			cases = append(cases,
				oidcExtraCase{"typed flag", obj(map[string]property.Value{"allowedGroups": groups}),
					map[string]property.Value{"insecureEnableGroups": property.New(true)}, false},
				oidcExtraCase{"unknown typed flag", obj(map[string]property.Value{"allowedGroups": groups}),
					map[string]property.Value{"insecureEnableGroups": unknown}, false},
			)
		}
		for _, tc := range cases {
			t.Run(token+"/"+tc.name, func(t *testing.T) {
				got := warningsAbout(checkWarnings(t, token, oidcExtraInputs(token, tc.extra, tc.typed)), "allowedGroups")
				if (len(got) > 0) != tc.warn {
					t.Fatalf("allowedGroups warnings = %q, want warning %v", got, tc.warn)
				}
				if tc.warn && len(got) != 1 {
					t.Fatalf("want one allowedGroups warning, got %q", got)
				}
				for _, m := range got {
					for _, want := range []string{
						oidcExtraName(token) + ".allowedGroups has no effect without insecureEnableGroups: true",
						"lets every user log in",
					} {
						if !strings.Contains(m, want) {
							t.Errorf("warning %q does not say %q", m, want)
						}
					}
					if strings.Contains(m, canary) {
						t.Errorf("warning reveals a value: %q", m)
					}
				}
			})
		}
	}
}

func TestOIDCExtraHostedDomains_warnsAtPreview(t *testing.T) {
	unknown := property.New(property.Computed)
	domains := strs(canary + ".example.com")
	for _, token := range oidcExtraTokens {
		for _, tc := range []oidcExtraCase{
			{"set", obj(map[string]property.Value{"hostedDomains": domains}), nil, true},
			{"spelling HostedDomains", obj(map[string]property.Value{"HostedDomains": domains}), nil, true},
			{"spelling hosteddomains", obj(map[string]property.Value{"hosteddomains": domains}), nil, true},
			{"secret map", obj(map[string]property.Value{"hostedDomains": domains}).WithSecret(true), nil, true},
			{"empty list", obj(map[string]property.Value{"hostedDomains": property.New([]property.Value{})}), nil, false},
			{"unknown value", obj(map[string]property.Value{"hostedDomains": unknown}), nil, false},
			{"unknown map", unknown, nil, false},
			{"no key", obj(map[string]property.Value{"getUserInfo": property.New(true)}), nil, false},
		} {
			t.Run(token+"/"+tc.name, func(t *testing.T) {
				got := warningsAbout(checkWarnings(t, token, oidcExtraInputs(token, tc.extra, tc.typed)), "hostedDomains")
				if (len(got) > 0) != tc.warn {
					t.Fatalf("hostedDomains warnings = %q, want warning %v", got, tc.warn)
				}
				if tc.warn && len(got) != 1 {
					t.Fatalf("want one hostedDomains warning, got %q", got)
				}
				for _, m := range got {
					for _, want := range []string{
						oidcExtraName(token) + ".hostedDomains: Dex v2.45 and v2.46 refuse to open an OIDC connector",
						"every login through this connector fails", "GoogleConnector.hostedDomains",
					} {
						if !strings.Contains(m, want) {
							t.Errorf("warning %q does not say %q", m, want)
						}
					}
					if strings.Contains(m, canary) {
						t.Errorf("warning reveals a value: %q", m)
					}
				}
			})
		}
	}
}

// The warnings change nothing on the wire: every key in the free-form map is
// still written as given, byte for byte as 0.16.0 wrote it.
func TestOIDCExtraWarnings_storedConfigUnchanged(t *testing.T) {
	extra := obj(map[string]property.Value{
		"allowedGroups": strs("devs"), "AllowedGroups": strs("ops"), "hostedDomains": strs("example.com"),
	})
	want := map[string]string{
		"dex:resources:Connector": `{"AllowedGroups":["ops"],"allowedGroups":["devs"],"clientID":"app","clientSecret":"` + canary +
			`","hostedDomains":["example.com"],"issuer":"https://issuer.example.com","redirectURI":"https://dex.example.com/callback"}`,
		"dex:resources:AzureOidcConnector": `{"AllowedGroups":["ops"],"allowedGroups":["devs"],"clientID":"app","clientSecret":"` + canary +
			`","hostedDomains":["example.com"],"issuer":"https://login.microsoftonline.com/00000000-0000-0000-0000-000000000001/v2.0",` +
			`"redirectURI":"https://dex.example.com/callback","scopes":["openid","profile","email","offline_access"],"userNameKey":"preferred_username"}`,
		"dex:resources:CognitoOidcConnector": `{"AllowedGroups":["ops"],"allowedGroups":["devs"],"clientID":"app","clientSecret":"` + canary +
			`","hostedDomains":["example.com"],"issuer":"https://cognito-idp.eu-central-1.amazonaws.com/eu-central-1_pool",` +
			`"redirectURI":"https://dex.example.com/callback","scopes":["openid","email","profile"],"userNameKey":"email"}`,
	}
	for _, token := range oidcExtraTokens {
		t.Run(token, func(t *testing.T) {
			dex := newFakeDex()
			s := newProviderAgainst(t, dex)
			urn := testURN(token)
			checked, err := s.Check(p.CheckRequest{Urn: urn, Inputs: property.NewMap(oidcExtraInputs(token, extra, nil))})
			if err != nil || len(checked.Failures) > 0 {
				t.Fatalf("Check: %v %v", err, checked.Failures)
			}
			if _, err := s.Create(p.CreateRequest{Urn: urn, Properties: checked.Inputs}); err != nil {
				t.Fatalf("Create: %v", err)
			}
			dex.mu.Lock()
			stored := string(dex.connectors["conn"].Config)
			dex.mu.Unlock()
			if stored != want[token] {
				t.Errorf("stored config changed:\n got  %s\n want %s", stored, want[token])
			}
		})
	}
}
