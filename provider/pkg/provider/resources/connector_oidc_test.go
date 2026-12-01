package resources

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	api "github.com/dexidp/dex/api/v2"
	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi/sdk/v3/go/property"
)

// =============================================================================
// The complete OIDC model on Connector.oidcConfig
//
// Every Dex OIDC setting has a typed field (except deviceAuthURL, which Dex's
// OIDC connector never uses, and the deprecated hostedDomains). The fields
// that programs could only set through extra before stay accepted there:
// setting one in both places fails at preview, a refresh keeps each key where
// the prior inputs had it, and an import maps it to the typed field when that
// field holds it exactly.
// =============================================================================

// oidcConnector returns generic Connector inputs whose oidcConfig is the
// required fields plus cfg.
func oidcConnector(cfg map[string]property.Value) map[string]property.Value {
	return map[string]property.Value{
		"connectorId": str("conn"), "type": str("oidc"), "name": str("Conn"),
		"oidcConfig": obj(with(map[string]property.Value{
			"issuer": str("https://issuer.example.com"), "clientId": str("app"),
			"clientSecret": str(canary), "redirectUri": str("https://dex.example.com/callback"),
		}, cfg)),
	}
}

// storedOIDCConfig creates the connector and returns the config Dex stored, as JSON.
func storedOIDCConfig(t *testing.T, cfg map[string]property.Value) string {
	t.Helper()
	dex := newFakeDex()
	_, created, _ := createFor(t, dex, "dex:resources:Connector", oidcConnector(cfg))
	dex.mu.Lock()
	defer dex.mu.Unlock()
	return string(dex.connectors[created.ID].Config)
}

// allTypedOIDC sets every typed oidcConfig field added in 0.16.0.
func allTypedOIDC(t *testing.T) map[string]property.Value {
	return map[string]property.Value{
		"issuerAlias": str("https://alias.example.com"),
		"providerDiscoveryOverrides": obj(map[string]property.Value{
			"authUrl": str("https://issuer.example.com/authorize"), "tokenUrl": str("https://issuer.example.com/token"),
			"jwksUrl": str("https://issuer.example.com/keys"), "userInfoUrl": str("https://issuer.example.com/userinfo"),
			"endSessionUrl": str("https://issuer.example.com/logout"),
		}),
		"basicAuthUnsupported": property.New(true),
		"rootCas":              strs(testCAPEM(t), "/etc/dex/upstream-ca.pem"),
		"insecureSkipVerify":   property.New(false),
		"insecureEnableGroups": property.New(true),
		"allowedGroups":        strs("admins", "devs"),
		"acrValues":            strs("gold", "silver"),
		"getUserInfo":          property.New(true),
		"userIdKey":            str("email"),
		"promptType":           str("login"),
		"pkceChallenge":        str("S256"),
		"overrideClaimMapping": property.New(true),
		"claimMapping": obj(map[string]property.Value{
			"preferredUsernameKey": str("nickname"), "emailKey": str("mail"), "groupsKey": str("roles"),
		}),
		"claimModifications": obj(map[string]property.Value{
			"newGroupFromClaims": property.New([]property.Value{
				obj(map[string]property.Value{"claims": strs("org", "team"), "delimiter": str(":"), "clearDelimiter": property.New(true), "prefix": str("gh")}),
				obj(map[string]property.Value{"claims": strs("email")}),
			}),
			"filterGroupClaims": obj(map[string]property.Value{"groupsFilter": str("^(admins|devs)$")}),
			"modifyGroupNames":  obj(map[string]property.Value{"prefix": str("up-"), "suffix": str("-x")}),
		}),
	}
}

// Every typed field reaches Dex under Dex's key, in Dex's shape; lists keep
// their order and rootCas entries are sent as written.
func TestOIDCConfig_wireFormat(t *testing.T) {
	cfg := allTypedOIDC(t)
	got := storedOIDCConfig(t, cfg)
	ca := cfg["rootCas"].AsArray().Get(0).AsString()
	want := map[string]any{
		"issuer": "https://issuer.example.com", "clientID": "app", "clientSecret": canary,
		"redirectURI": "https://dex.example.com/callback",
		"issuerAlias": "https://alias.example.com",
		"providerDiscoveryOverrides": map[string]any{
			"authURL": "https://issuer.example.com/authorize", "tokenURL": "https://issuer.example.com/token",
			"jwksURL": "https://issuer.example.com/keys", "userInfoURL": "https://issuer.example.com/userinfo",
			"endSessionURL": "https://issuer.example.com/logout",
		},
		"basicAuthUnsupported": true, "rootCAs": []any{ca, "/etc/dex/upstream-ca.pem"}, "insecureSkipVerify": false,
		"insecureEnableGroups": true, "allowedGroups": []any{"admins", "devs"}, "acrValues": []any{"gold", "silver"},
		"getUserInfo": true, "userIDKey": "email", "promptType": "login", "pkceChallenge": "S256", "overrideClaimMapping": true,
		"claimMapping": map[string]any{"preferred_username": "nickname", "email": "mail", "groups": "roles"},
		"claimModifications": map[string]any{
			"newGroupFromClaims": []any{
				map[string]any{"claims": []any{"org", "team"}, "delimiter": ":", "clearDelimiter": true, "prefix": "gh"},
				map[string]any{"claims": []any{"email"}},
			},
			"filterGroupClaims": map[string]any{"groupsFilter": "^(admins|devs)$"},
			"modifyGroupNames":  map[string]any{"prefix": "up-", "suffix": "-x"},
		},
	}
	if wantJSON := mustJSON(t, want); !jsonEqual([]byte(got), []byte(wantJSON)) {
		t.Errorf("stored config:\n got %s\nwant %s", got, wantJSON)
	}

	// basicAuthUnsupported false is written: Dex's own default depends on the issuer.
	if got := storedOIDCConfig(t, map[string]property.Value{"basicAuthUnsupported": property.New(false)}); !strings.Contains(got, `"basicAuthUnsupported":false`) {
		t.Errorf("basicAuthUnsupported false is not written: %s", got)
	}
	// Unset fields stay out, as before 0.16.0.
	if got := storedOIDCConfig(t, nil); !jsonEqual([]byte(got), []byte(`{"issuer":"https://issuer.example.com","clientID":"app",`+
		`"clientSecret":"`+canary+`","redirectURI":"https://dex.example.com/callback"}`)) {
		t.Errorf("minimal config = %s", got)
	}
}

// promotedThroughExtra sets every promoted key through extra, as a 0.15.0
// program had to, with Dex's keys and shapes.
func promotedThroughExtra() map[string]property.Value {
	return map[string]property.Value{
		"issuerAlias":                str("https://alias.example.com"),
		"providerDiscoveryOverrides": obj(map[string]property.Value{"authURL": str("https://issuer.example.com/authorize"), "deviceAuthURL": str("https://issuer.example.com/device")}),
		"basicAuthUnsupported":       property.New(true),
		"rootCAs":                    strs("/etc/dex/upstream-ca.pem"),
		"insecureSkipVerify":         property.New(false),
		"insecureEnableGroups":       property.New(true),
		"allowedGroups":              strs("admins"),
		"acrValues":                  strs("gold"),
		"getUserInfo":                property.New(true),
		"userIDKey":                  str("email"),
		"promptType":                 str("none"),
		"pkceChallenge":              str("plain"),
		"overrideClaimMapping":       property.New(false),
		"claimModifications": obj(map[string]property.Value{
			"modifyGroupNames": obj(map[string]property.Value{"prefix": str("up-")}),
		}),
	}
}

// Default 2: a key promoted in 0.16.0 stays accepted in extra; only setting it
// in both places fails, under any spelling.
func TestOIDCConfig_promotedKeysStayAcceptedInExtra(t *testing.T) {
	if f := checkFailures(t, "dex:resources:Connector", oidcConnector(map[string]property.Value{"extra": obj(promotedThroughExtra())})); len(f) > 0 {
		t.Fatalf("promoted keys in extra: %v", f)
	}
	typed := allTypedOIDC(t)
	for _, f := range oidcPromotedFields {
		for _, spelling := range []string{f.key, strings.ToUpper(f.key)} {
			t.Run(spelling, func(t *testing.T) {
				failures := checkFailures(t, "dex:resources:Connector", oidcConnector(map[string]property.Value{
					f.input: typed[f.input], "extra": obj(map[string]property.Value{spelling: str(canary + "-extra")}),
				}))
				wantFailure(t, failures, "oidcConfig.extra", spelling, f.input)
				assertNoValueInFailures(t, failures)
			})
		}
	}
}

// Default 2 on read: a refresh keeps each promoted key where the prior inputs
// had it, typed or in extra; an import, with no prior inputs, maps it to the
// typed field.
func TestOIDCConfig_readPlacement(t *testing.T) {
	stored := `{"issuer":"https://issuer.example.com","clientID":"app","clientSecret":"` + canary + `",` +
		`"redirectURI":"https://dex.example.com/callback","getUserInfo":true,"acrValues":["gold"],` +
		`"claimMapping":{"preferred_username":"nickname"},"maxAgeSeconds":3600}`
	importOIDC := func(t *testing.T, config string) property.Map {
		t.Helper()
		dex := newFakeDex()
		dex.connectors["conn"] = &api.Connector{Id: "conn", Type: "oidc", Name: "Conn", Config: []byte(config)}
		resp, err := newProviderAgainst(t, dex).Read(p.ReadRequest{ID: "conn", Urn: testURN("dex:resources:Connector")})
		if err != nil || resp.ID != "conn" {
			t.Fatalf("import Read: id=%q err=%v", resp.ID, err)
		}
		assertNoPlainCanary(t, "imported inputs", property.New(resp.Inputs))
		oidc := resp.Inputs.Get("oidcConfig")
		if oidc.IsSecret() {
			oidc = oidc.WithSecret(false)
		}
		if !oidc.IsMap() {
			t.Fatalf("imported as %v, want oidcConfig", resp.Inputs)
		}
		return oidc.AsMap()
	}
	extraKeys := func(cfg property.Map) []string {
		extra := cfg.Get("extra")
		if extra.IsSecret() {
			extra = extra.WithSecret(false)
		}
		var keys []string
		if extra.IsMap() {
			for k := range extra.AsMap().Keys() {
				keys = append(keys, k)
			}
		}
		return keys
	}

	t.Run("import maps promoted keys to typed fields", func(t *testing.T) {
		cfg := importOIDC(t, stored)
		if v := cfg.Get("getUserInfo"); !v.IsBool() || !v.AsBool() {
			t.Errorf("getUserInfo = %v", v)
		}
		if v := cfg.Get("acrValues"); !v.IsArray() || v.AsArray().Len() != 1 {
			t.Errorf("acrValues = %v", v)
		}
		if v := cfg.Get("claimMapping").AsMap().Get("preferredUsernameKey"); v.AsString() != "nickname" {
			t.Errorf("claimMapping.preferredUsernameKey = %v", v)
		}
		if keys := extraKeys(cfg); len(keys) != 1 || keys[0] != "maxAgeSeconds" {
			t.Errorf("extra keys = %v, want only the key without a typed field", keys)
		}
	})

	// The typed overrides lack deviceAuthURL, so the whole object stays in
	// extra, as a 0.15.0 import had it; a value its typed field cannot hold
	// exactly stays in extra too.
	for name, config := range map[string]string{
		"overrides with a key the typed model lacks": `{"issuer":"https://issuer.example.com","providerDiscoveryOverrides":{"authURL":"https://a.example.com","deviceAuthURL":"https://d.example.com"}}`,
		"value of another type":                      `{"issuer":"https://issuer.example.com","getUserInfo":"yes"}`,
		"two spellings of one key":                   `{"issuer":"https://issuer.example.com","promptType":"none","prompttype":"login"}`,
		"empty list":                                 `{"issuer":"https://issuer.example.com","acrValues":[]}`,
		"newGroupFromClaims entry without claims":    `{"issuer":"https://issuer.example.com","claimModifications":{"newGroupFromClaims":[{"prefix":"x"}]}}`,
	} {
		t.Run("import keeps in extra: "+name, func(t *testing.T) {
			cfg := importOIDC(t, config)
			var original map[string]any
			if err := json.Unmarshal([]byte(config), &original); err != nil {
				t.Fatal(err)
			}
			delete(original, "issuer")
			if keys := extraKeys(cfg); len(keys) != len(original) {
				t.Errorf("extra keys = %v, want every stored key but issuer", keys)
			}
			for _, f := range oidcPromotedFields {
				if inputSet(cfg, f.input) {
					t.Errorf("typed %s set from a value it cannot hold exactly", f.input)
				}
			}
		})
	}

}

// A 0.15.0 stack that sets the promoted keys through extra, and one with the
// same settings typed, refresh with no changes. Covered for both by
// TestRefreshRoundTrip_isClean; this checks that a change made in Dex to such
// a key still shows.
func TestOIDCConfig_refreshShowsRemoteChanges(t *testing.T) {
	typed := oidcConnector(map[string]property.Value{
		"providerDiscoveryOverrides": obj(map[string]property.Value{"authUrl": str("https://issuer.example.com/authorize")}),
	})
	base := `{"issuer":"https://issuer.example.com","clientID":"app","clientSecret":"` + canary + `","redirectURI":"https://dex.example.com/callback",`
	for name, tc := range map[string]struct {
		inputs  map[string]property.Value
		remote  string
		changed string
	}{
		"typed overrides gain a key the typed model lacks": {typed,
			base + `"providerDiscoveryOverrides":{"authURL":"https://issuer.example.com/authorize","deviceAuthURL":"https://d.example.com"}}`,
			"oidcConfig"},
		"typed overrides changed": {typed,
			base + `"providerDiscoveryOverrides":{"authURL":"https://other.example.com/authorize"}}`, "oidcConfig"},
		"key in extra changed": {oidcConnector(map[string]property.Value{"extra": obj(map[string]property.Value{"getUserInfo": property.New(true)})}),
			base + `"getUserInfo":false}`, "oidcConfig"},
	} {
		t.Run(name, func(t *testing.T) {
			dex := newFakeDex()
			s := newProviderAgainst(t, dex)
			urn := testURN("dex:resources:Connector")
			program := property.NewMap(tc.inputs)
			checked, err := s.Check(p.CheckRequest{Urn: urn, Inputs: program})
			if err != nil || len(checked.Failures) > 0 {
				t.Fatalf("Check: %v %v", err, checked.Failures)
			}
			created, err := s.Create(p.CreateRequest{Urn: urn, Properties: checked.Inputs})
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			dex.mu.Lock()
			dex.connectors[created.ID].Config = []byte(tc.remote)
			dex.mu.Unlock()
			refreshed, err := s.Read(p.ReadRequest{ID: created.ID, Urn: urn, Properties: created.Properties, Inputs: checked.Inputs})
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			assertNoPlainCanary(t, "refreshed inputs", property.New(refreshed.Inputs))
			rechecked, err := s.Check(p.CheckRequest{Urn: urn, State: refreshed.Inputs, Inputs: program})
			if err != nil {
				t.Fatalf("re-Check: %v", err)
			}
			diff, err := s.Diff(p.DiffRequest{ID: refreshed.ID, Urn: urn, State: refreshed.Inputs, OldInputs: refreshed.Inputs, Inputs: rechecked.Inputs})
			if err != nil {
				t.Fatalf("Diff: %v", err)
			}
			if !diff.HasChanges {
				t.Errorf("remote change was masked; diff = %v", diff.DetailedDiff)
			}
		})
	}
}

// Values that Dex stores unchecked and then rejects or ignores at login fail
// at preview. Unknown values are not judged.
func TestOIDCConfig_previewChecks(t *testing.T) {
	ca := testCAPEM(t)
	overrides := func(key string, v property.Value) map[string]property.Value {
		return map[string]property.Value{"providerDiscoveryOverrides": obj(map[string]property.Value{key: v})}
	}
	groupsFilter := func(v property.Value) map[string]property.Value {
		return map[string]property.Value{"claimModifications": obj(map[string]property.Value{
			"filterGroupClaims": obj(map[string]property.Value{"groupsFilter": v}),
		})}
	}
	for _, tc := range []struct {
		name  string
		cfg   map[string]property.Value
		prop  string
		parts []string
	}{
		{"relative userInfoUrl", overrides("userInfoUrl", str("/userinfo")), "oidcConfig.providerDiscoveryOverrides.userInfoUrl", []string{"absolute http or https URL"}},
		{"empty userInfoUrl", overrides("userInfoUrl", str("")), "oidcConfig.providerDiscoveryOverrides.userInfoUrl", []string{"absolute"}},
		{"endSessionUrl with another scheme", overrides("endSessionUrl", str("ftp://issuer.example.com/logout")), "oidcConfig.providerDiscoveryOverrides.endSessionUrl", []string{"absolute http or https URL"}},
		{"unknown pkceChallenge", map[string]property.Value{"pkceChallenge": str("s256")}, "oidcConfig.pkceChallenge", []string{`"S256" or "plain"`}},
		{"empty pkceChallenge", map[string]property.Value{"pkceChallenge": str("")}, "oidcConfig.pkceChallenge", []string{"leave it out"}},
		{"invalid groupsFilter", groupsFilter(str("(" + canary)), "oidcConfig.claimModifications.filterGroupClaims.groupsFilter", []string{"Go regular expression", "missing closing )"}},
		{"Perl-only groupsFilter", groupsFilter(str(`^(?!admins)`)), "oidcConfig.claimModifications.filterGroupClaims.groupsFilter", []string{"Go regular expression"}},
		{"PEM header without a certificate", map[string]property.Value{"rootCas": strs(ca, "-----BEGIN CERTIFICATE-----\n"+canary+"\n-----END CERTIFICATE-----")}, "oidcConfig.rootCas[1]", []string{"no PEM-encoded certificate"}},
		{"allowedGroups without groups", map[string]property.Value{"allowedGroups": strs("admins")}, "oidcConfig.allowedGroups", []string{"insecureEnableGroups: true", "every user"}},
		{"allowedGroups with groups off", map[string]property.Value{"allowedGroups": strs("admins"), "insecureEnableGroups": property.New(false)}, "oidcConfig.allowedGroups", []string{"insecureEnableGroups"}},
		{"newGroupFromClaims without claims", map[string]property.Value{"claimModifications": obj(map[string]property.Value{
			"newGroupFromClaims": property.New([]property.Value{obj(map[string]property.Value{"claims": strs("email")}), obj(map[string]property.Value{"claims": property.New([]property.Value{})})}),
		})}, "oidcConfig.claimModifications.newGroupFromClaims[1].claims", []string{"at least one claim"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failures := checkFailures(t, "dex:resources:Connector", oidcConnector(tc.cfg))
			wantFailure(t, failures, tc.prop, tc.parts...)
			assertNoValueInFailures(t, failures)
		})
	}

	for name, cfg := range map[string]map[string]property.Value{
		"every typed field":                       allTypedOIDC(t),
		"http userInfoUrl":                        overrides("userInfoUrl", str("http://issuer.example.com/userinfo")),
		"plain pkceChallenge":                     {"pkceChallenge": str("plain")},
		"rootCas path and base64":                 {"rootCas": strs("/etc/dex/ca.pem", base64.StdEncoding.EncodeToString([]byte(ca)))},
		"allowedGroups with groups through extra": {"allowedGroups": strs("admins"), "extra": obj(map[string]property.Value{"InsecureEnableGroups": property.New(true)})},
		"allowedGroups with unknown groups flag":  {"allowedGroups": strs("admins"), "insecureEnableGroups": property.New(property.Computed)},
		"allowedGroups with unknown extra":        {"allowedGroups": strs("admins"), "extra": property.New(property.Computed)},
		"unknown values": {
			"pkceChallenge": property.New(property.Computed), "rootCas": property.New([]property.Value{property.New(property.Computed)}),
			"providerDiscoveryOverrides": obj(map[string]property.Value{"userInfoUrl": property.New(property.Computed), "endSessionUrl": property.New(property.Computed)}),
			"claimModifications":         property.New(property.Computed),
		},
		"unknown groupsFilter": groupsFilter(property.New(property.Computed)),
	} {
		if f := checkFailures(t, "dex:resources:Connector", oidcConnector(cfg)); len(f) > 0 {
			t.Errorf("%s: %v", name, f)
		}
	}
}

// Dex calls the userinfo endpoint only with getUserInfo, so an override
// without it does nothing; preview says so and still accepts it.
func TestOIDCConfig_userInfoUrlWithoutGetUserInfoWarns(t *testing.T) {
	userInfo := obj(map[string]property.Value{"userInfoUrl": str("https://issuer.example.com/userinfo")})
	for name, tc := range map[string]struct {
		cfg  map[string]property.Value
		warn bool
	}{
		"getUserInfo absent":        {map[string]property.Value{"providerDiscoveryOverrides": userInfo}, true},
		"getUserInfo false":         {map[string]property.Value{"providerDiscoveryOverrides": userInfo, "getUserInfo": property.New(false)}, true},
		"getUserInfo true":          {map[string]property.Value{"providerDiscoveryOverrides": userInfo, "getUserInfo": property.New(true)}, false},
		"getUserInfo through extra": {map[string]property.Value{"providerDiscoveryOverrides": userInfo, "extra": obj(map[string]property.Value{"getUserInfo": property.New(true)})}, false},
		"getUserInfo unknown":       {map[string]property.Value{"providerDiscoveryOverrides": userInfo, "getUserInfo": property.New(property.Computed)}, false},
		"no userInfoUrl":            {map[string]property.Value{"providerDiscoveryOverrides": obj(map[string]property.Value{"authUrl": str("https://issuer.example.com/a")})}, false},
	} {
		t.Run(name, func(t *testing.T) {
			rec := recordWarnings(t)
			if f := checkFailures(t, "dex:resources:Connector", oidcConnector(tc.cfg)); len(f) > 0 {
				t.Fatalf("Check: %v", f)
			}
			n := 0
			for _, m := range rec.all() {
				if strings.Contains(m, "userInfoUrl has no effect without oidcConfig.getUserInfo: true") {
					n++
				}
			}
			if (n > 0) != tc.warn {
				t.Errorf("userInfoUrl warnings = %d, want warning %v; all: %q", n, tc.warn, rec.all())
			}
		})
	}
}

// userInfoUrl and endSessionUrl are Dex v2.46 fields; Dex v2.45 would store
// them and keep using the discovered endpoints. They are refused there before
// any write, one feature each. The other overrides work on both lines, and
// keys carried in extra stay ungated.
func TestOIDCConfig_v246OverridesRefusedOnDex245(t *testing.T) {
	withOverrides := func(m map[string]property.Value) map[string]property.Value {
		return oidcConnector(map[string]property.Value{"providerDiscoveryOverrides": obj(m)})
	}
	refused := map[string]map[string]property.Value{
		"userInfoUrl":   withOverrides(map[string]property.Value{"userInfoUrl": str("https://issuer.example.com/userinfo")}),
		"endSessionUrl": withOverrides(map[string]property.Value{"endSessionUrl": str("https://issuer.example.com/logout")}),
	}
	accepted := map[string]map[string]property.Value{
		"authUrl, tokenUrl and jwksUrl": withOverrides(map[string]property.Value{
			"authUrl": str("https://issuer.example.com/a"), "tokenUrl": str("https://issuer.example.com/t"), "jwksUrl": str("https://issuer.example.com/k"),
		}),
		"v2.46 overrides through extra": oidcConnector(map[string]property.Value{"extra": obj(map[string]property.Value{
			"providerDiscoveryOverrides": obj(map[string]property.Value{"userInfoURL": str("https://issuer.example.com/userinfo"), "endSessionURL": str("https://issuer.example.com/logout")}),
		})}),
	}
	v245 := func() *fakeDex {
		dex := newFakeDex()
		dex.version = &api.VersionResp{Server: "v2.45.1", Api: 3}
		return dex
	}
	urn := testURN("dex:resources:Connector")
	for field, inputs := range refused {
		t.Run(field+" refused on v2.45", func(t *testing.T) {
			dex := v245()
			s := newProviderAgainst(t, dex)
			checked, err := s.Check(p.CheckRequest{Urn: urn, Inputs: property.NewMap(inputs)})
			if err != nil || len(checked.Failures) > 0 {
				t.Fatalf("Check: %v %v", err, checked.Failures)
			}
			for _, dryRun := range []bool{true, false} {
				_, err := s.Create(p.CreateRequest{Urn: urn, Properties: checked.Inputs, DryRun: dryRun})
				if err == nil || !strings.Contains(err.Error(), "providerDiscoveryOverrides."+field+" needs Dex v2.46") || !strings.Contains(err.Error(), `"v2.45.1"`) {
					t.Errorf("create (preview=%v) on Dex v2.45 = %v, want a refusal naming %s", dryRun, err, field)
				}
			}
			// Adding the field to an existing connector is refused as well.
			plain, err := s.Check(p.CheckRequest{Urn: urn, Inputs: property.NewMap(oidcConnector(nil))})
			if err != nil || len(plain.Failures) > 0 {
				t.Fatalf("Check: %v %v", err, plain.Failures)
			}
			created, err := s.Create(p.CreateRequest{Urn: urn, Properties: plain.Inputs})
			if err != nil {
				t.Fatalf("Create without overrides on v2.45: %v", err)
			}
			writes := dex.writes
			_, err = s.Update(p.UpdateRequest{ID: created.ID, Urn: urn, State: created.Properties, OldInputs: plain.Inputs, Inputs: checked.Inputs})
			if err == nil || !strings.Contains(err.Error(), "needs Dex v2.46") {
				t.Errorf("update adding %s on Dex v2.45 = %v, want a refusal", field, err)
			}
			if dex.writes != writes {
				t.Errorf("%d writes to Dex after the refusal", dex.writes-writes)
			}
		})
		t.Run(field+" accepted on v2.46", func(t *testing.T) {
			createFor(t, newFakeDex(), "dex:resources:Connector", inputs)
		})
	}
	for name, inputs := range accepted {
		t.Run(name+" accepted on v2.45", func(t *testing.T) {
			createFor(t, v245(), "dex:resources:Connector", inputs)
		})
	}
}

// The new fields carry no credentials: only clientSecret and extra stay
// secret inputs. rootCas is plain.
func TestOIDCConfig_newFieldsArePlain(t *testing.T) {
	resp, err := newTestProvider(t).GetSchema(p.GetSchemaRequest{})
	if err != nil {
		t.Fatalf("GetSchema: %v", err)
	}
	var schema struct {
		Types map[string]struct {
			Properties map[string]struct {
				Secret bool `json:"secret"`
			} `json:"properties"`
		} `json:"types"`
	}
	if err := json.Unmarshal([]byte(resp.Schema), &schema); err != nil {
		t.Fatalf("decode schema: %v", err)
	}
	for _, typ := range []string{"dex:resources:OIDCConfig", "dex:resources:OIDCDiscoveryOverrides", "dex:resources:OIDCClaimModifications",
		"dex:resources:OIDCNewGroupFromClaims", "dex:resources:OIDCFilterGroupClaims", "dex:resources:OIDCModifyGroupNames"} {
		props, ok := schema.Types[typ]
		if !ok {
			t.Errorf("schema has no type %s", typ)
			continue
		}
		for name, prop := range props.Properties {
			credential := typ == "dex:resources:OIDCConfig" && (name == "clientSecret" || name == "extra")
			if prop.Secret && !credential {
				t.Errorf("%s.%s is secret", typ, name)
			}
		}
	}
	if _, ok := schema.Types["dex:resources:OIDCDiscoveryOverrides"].Properties["deviceAuthUrl"]; ok {
		t.Error("deviceAuthUrl is typed, but Dex's OIDC connector never uses it")
	}
}

// Dex v2.45 and v2.46 send no code challenge with pkceChallenge "plain"
// (shown live in TestUpstream_AuthorizationRequest); preview warns and still
// accepts the value, which Dex accepts.
func TestOIDCConfig_pkcePlainWarns(t *testing.T) {
	for value, warn := range map[string]bool{"plain": true, "S256": false} {
		t.Run(value, func(t *testing.T) {
			rec := recordWarnings(t)
			if f := checkFailures(t, "dex:resources:Connector", oidcConnector(map[string]property.Value{"pkceChallenge": str(value)})); len(f) > 0 {
				t.Fatalf("Check: %v", f)
			}
			n := 0
			for _, m := range rec.all() {
				if strings.Contains(m, `pkceChallenge "plain"`) && strings.Contains(m, "no PKCE code challenge") {
					n++
				}
			}
			if (n > 0) != warn {
				t.Errorf("warnings = %q, want the plain warning %v", rec.all(), warn)
			}
		})
	}
}
