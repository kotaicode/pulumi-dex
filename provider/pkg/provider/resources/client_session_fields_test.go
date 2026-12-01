package resources

import (
	"slices"
	"strings"
	"testing"

	api "github.com/dexidp/dex/api/v2"
	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi/sdk/v3/go/property"
)

// =============================================================================
// Client fields for sessions and logout (Dex v2.46)
//
// Same presence rule as allowedConnectors: an omitted input leaves Dex's value
// alone, refresh shows it as an output and import adopts it; removing a
// managed value fails at preview. postLogoutRedirectUris is a list that
// UpdateClient applies only when it is not empty, so it can be changed but
// not emptied. refreshTokenLifetime is "standalone" or "session"; going back
// to the default means setting "standalone".
// =============================================================================

// update changes the client in the fake Dex directly, as someone outside the
// program would.
func (c *clientUnderTest) update(change func(*api.Client)) {
	c.dex.mu.Lock()
	defer c.dex.mu.Unlock()
	change(c.dex.clients[c.id])
}

// stringsOf returns the list at key in m, and whether it is present at all.
func stringsOf(m property.Map, key string) ([]string, bool) {
	v, ok := m.GetOk(key)
	if !ok || v.IsNull() {
		return nil, false
	}
	var out []string
	for _, e := range v.AsArray().All() {
		out = append(out, e.AsString())
	}
	return out, true
}

// stringOf returns the string at key in m, or "" when it is absent.
func stringOf(m property.Map, key string) string {
	v, ok := m.GetOk(key)
	if !ok || v.IsNull() {
		return ""
	}
	return v.AsString()
}

func lifetimeProgram(lifetime string) property.Map {
	return clientProgram(map[string]property.Value{"refreshTokenLifetime": str(lifetime)})
}

func postLogoutProgram(uris ...string) property.Map {
	return clientProgram(map[string]property.Value{"postLogoutRedirectUris": strs(uris...)})
}

func TestClientRefreshTokenLifetime_lifecycle(t *testing.T) {
	c := newClientUnderTest(t, newFakeDex())
	if err := c.apply(lifetimeProgram("session"), false); err != nil {
		t.Fatalf("create: %v", err)
	}
	if got := c.remote().RefreshTokenLifetime; got != "session" {
		t.Fatalf("Dex stores %q after create", got)
	}
	c.refresh()
	for what, m := range map[string]property.Map{"inputs": c.inputs, "state": c.state} {
		if got := stringOf(m, "refreshTokenLifetime"); got != "session" {
			t.Errorf("refreshed %s: %q", what, got)
		}
	}
	if d, f := c.preview(lifetimeProgram("session")); d.HasChanges || len(f) > 0 {
		t.Errorf("preview after refresh: changes %s, failures %v", diffKeys(d), f)
	}

	if d, f := c.preview(lifetimeProgram("standalone")); !strings.Contains(diffKeys(d), "refreshTokenLifetime") || len(f) > 0 {
		t.Errorf("preview of the change: changes %s, failures %v", diffKeys(d), f)
	}
	if err := c.apply(lifetimeProgram("standalone"), false); err != nil {
		t.Fatalf("update: %v", err)
	}
	if got := c.remote().RefreshTokenLifetime; got != "standalone" {
		t.Errorf("Dex stores %q after the update", got)
	}
	c.refresh()
	if d, f := c.preview(lifetimeProgram("standalone")); d.HasChanges || len(f) > 0 {
		t.Errorf("preview after the update: changes %s, failures %v", diffKeys(d), f)
	}
}

// Dex stores an unset lifetime as "", which means standalone: a managed
// "standalone" reads it as no change, a managed "session" as drift.
func TestClientRefreshTokenLifetime_emptyInDexMeansStandalone(t *testing.T) {
	c := newClientUnderTest(t, newFakeDex())
	if err := c.apply(lifetimeProgram("standalone"), false); err != nil {
		t.Fatal(err)
	}
	c.update(func(cl *api.Client) { cl.RefreshTokenLifetime = "" })
	c.refresh()
	if d, f := c.preview(lifetimeProgram("standalone")); d.HasChanges || len(f) > 0 {
		t.Errorf("standalone against Dex's empty value: changes %s, failures %v", diffKeys(d), f)
	}

	c2 := newClientUnderTest(t, newFakeDex())
	if err := c2.apply(lifetimeProgram("session"), false); err != nil {
		t.Fatal(err)
	}
	c2.update(func(cl *api.Client) { cl.RefreshTokenLifetime = "" })
	c2.refresh()
	if d, _ := c2.preview(lifetimeProgram("session")); !strings.Contains(diffKeys(d), "refreshTokenLifetime") {
		t.Errorf("session against Dex's empty value was masked: changes %s", diffKeys(d))
	}
}

func TestClientPostLogoutRedirectUris_lifecycle(t *testing.T) {
	a, b, other := "https://app.example.com/bye", "http://localhost:8080/bye", "https://app.example.com/goodbye"
	c := newClientUnderTest(t, newFakeDex())
	if err := c.apply(postLogoutProgram(a, b), false); err != nil {
		t.Fatalf("create: %v", err)
	}
	if got := c.remote().PostLogoutRedirectUris; !slices.Equal(got, []string{a, b}) {
		t.Fatalf("Dex stores %v after create", got)
	}
	c.refresh()
	if got, _ := stringsOf(c.inputs, "postLogoutRedirectUris"); !slices.Equal(got, []string{a, b}) {
		t.Errorf("refreshed inputs %v", got)
	}
	if d, f := c.preview(postLogoutProgram(a, b)); d.HasChanges || len(f) > 0 {
		t.Errorf("preview after refresh: changes %s, failures %v", diffKeys(d), f)
	}

	// Dex matches the URI against the list: another order in Dex is no change.
	c.update(func(cl *api.Client) { cl.PostLogoutRedirectUris = []string{b, a} })
	c.refresh()
	if d, f := c.preview(postLogoutProgram(a, b)); d.HasChanges || len(f) > 0 {
		t.Errorf("preview after a reordering in Dex: changes %s, failures %v", diffKeys(d), f)
	}

	for _, next := range [][]string{{a}, {other}, {other, b}} {
		if d, f := c.preview(postLogoutProgram(next...)); !strings.Contains(diffKeys(d), "postLogoutRedirectUris") || len(f) > 0 {
			t.Errorf("preview of %v: changes %s, failures %v", next, diffKeys(d), f)
		}
		if err := c.apply(postLogoutProgram(next...), false); err != nil {
			t.Fatalf("update to %v: %v", next, err)
		}
		if got := c.remote().PostLogoutRedirectUris; !slices.Equal(got, next) {
			t.Errorf("Dex stores %v after the update to %v", got, next)
		}
		c.refresh()
		if d, f := c.preview(postLogoutProgram(next...)); d.HasChanges || len(f) > 0 {
			t.Errorf("preview after the update to %v: changes %s, failures %v", next, diffKeys(d), f)
		}
	}
}

func TestClientSessionFields_removingFailsAtPreview(t *testing.T) {
	for name, tc := range map[string]struct {
		managed, next property.Map
		key           string
		want          []string
	}{
		"postLogoutRedirectUris removed": {postLogoutProgram("https://app.example.com/bye"), clientProgram(nil),
			"postLogoutRedirectUris", []string{"ignores", "non-empty", "delete the client and create it again"}},
		"postLogoutRedirectUris emptied": {postLogoutProgram("https://app.example.com/bye"), postLogoutProgram(),
			"postLogoutRedirectUris", []string{"ignores", "non-empty", "delete the client and create it again"}},
		"refreshTokenLifetime removed": {lifetimeProgram("session"), clientProgram(nil),
			"refreshTokenLifetime", []string{`set it to "standalone"`}},
	} {
		t.Run(name, func(t *testing.T) {
			c := newClientUnderTest(t, newFakeDex())
			if err := c.apply(tc.managed, false); err != nil {
				t.Fatal(err)
			}
			_, failures := c.preview(tc.next)
			if len(failures) != 1 || failures[0].Property != tc.key {
				t.Fatalf("failures = %v, want one for %s", failures, tc.key)
			}
			for _, want := range tc.want {
				if !strings.Contains(failures[0].Reason, want) {
					t.Errorf("reason %q should mention %q", failures[0].Reason, want)
				}
			}
		})
	}
}

// An explicit empty list on a client whose list was set outside the program
// cannot be applied either: Dex would keep the list.
func TestClientPostLogoutRedirectUris_emptyingAnUnmanagedListFails(t *testing.T) {
	c := newClientUnderTest(t, newFakeDex())
	if err := c.apply(clientProgram(nil), false); err != nil {
		t.Fatal(err)
	}
	c.update(func(cl *api.Client) { cl.PostLogoutRedirectUris = []string{"https://app.example.com/bye"} })
	c.refresh()
	before := c.writes()
	for _, dryRun := range []bool{true, false} {
		err := c.apply(postLogoutProgram(), dryRun)
		if err == nil || !strings.Contains(err.Error(), "postLogoutRedirectUris") || !strings.Contains(err.Error(), "ignores") {
			t.Errorf("dryRun=%v: err = %v, want a refusal naming postLogoutRedirectUris", dryRun, err)
		}
	}
	if c.writes() != before {
		t.Error("the refused update wrote to Dex")
	}
}

func TestClientSessionFields_checkRejectsInvalidValues(t *testing.T) {
	const secretURI = "https://user:CANARY-URI-PASSWORD@app.example.com/bye"
	for name, tc := range map[string]struct {
		extra    map[string]property.Value
		property string
	}{
		"unknown lifetime":          {map[string]property.Value{"refreshTokenLifetime": str("forever")}, "refreshTokenLifetime"},
		"empty lifetime":            {map[string]property.Value{"refreshTokenLifetime": str("")}, "refreshTokenLifetime"},
		"relative URI":              {map[string]property.Value{"postLogoutRedirectUris": strs("https://app.example.com/bye", "/bye")}, "postLogoutRedirectUris[1]"},
		"not http":                  {map[string]property.Value{"postLogoutRedirectUris": strs("ftp://app.example.com/bye")}, "postLogoutRedirectUris[0]"},
		"no host":                   {map[string]property.Value{"postLogoutRedirectUris": strs("https:///bye")}, "postLogoutRedirectUris[0]"},
		"duplicate URI":             {map[string]property.Value{"postLogoutRedirectUris": strs(secretURI, "https://app.example.com/x", secretURI)}, "postLogoutRedirectUris[2]"},
		"URI that is no URL":        {map[string]property.Value{"postLogoutRedirectUris": strs("https://app example.com/%zz")}, "postLogoutRedirectUris[0]"},
		"other scheme, credentials": {map[string]property.Value{"postLogoutRedirectUris": strs("mailto:" + secretURI)}, "postLogoutRedirectUris[0]"},
	} {
		t.Run(name, func(t *testing.T) {
			c := newClientUnderTest(t, newFakeDex())
			_, failures := c.check(clientProgram(tc.extra))
			if len(failures) != 1 || failures[0].Property != tc.property {
				t.Fatalf("failures = %v, want one for %s", failures, tc.property)
			}
			if strings.Contains(failures[0].Reason, "CANARY") {
				t.Errorf("the reason prints the URI: %q", failures[0].Reason)
			}
		})
	}

	c := newClientUnderTest(t, newFakeDex())
	for _, lifetime := range []string{"standalone", "session"} {
		if _, failures := c.check(lifetimeProgram(lifetime)); len(failures) > 0 {
			t.Errorf("%s: failures %v", lifetime, failures)
		}
	}
	if _, failures := c.check(postLogoutProgram("http://localhost:3000/bye", "https://app.example.com/bye?x=1")); len(failures) > 0 {
		t.Errorf("valid URIs: failures %v", failures)
	}
}

// Unknown values are not judged at preview.
func TestClientSessionFields_unknownValuesPassCheck(t *testing.T) {
	unknown := property.New(property.Computed)
	c := newClientUnderTest(t, newFakeDex())
	for _, program := range []property.Map{
		clientProgram(map[string]property.Value{"refreshTokenLifetime": unknown}),
		clientProgram(map[string]property.Value{"postLogoutRedirectUris": property.New([]property.Value{unknown, unknown})}),
		clientProgram(map[string]property.Value{"postLogoutRedirectUris": unknown}),
	} {
		if _, failures := c.check(program); len(failures) > 0 {
			t.Errorf("%v: failures %v", program, failures)
		}
	}
}

// Without the fields, values set directly in Dex stay: updates do not send
// them, refresh shows them as outputs only, and no preview proposes a change.
func TestClientSessionFields_unmanagedValuesArePreserved(t *testing.T) {
	c := newClientUnderTest(t, newFakeDex())
	if err := c.apply(clientProgram(nil), false); err != nil {
		t.Fatal(err)
	}
	if got := c.remote(); got.RefreshTokenLifetime != "" || len(got.PostLogoutRedirectUris) != 0 {
		t.Fatalf("create without the fields stored lifetime %q, URIs %v", got.RefreshTokenLifetime, got.PostLogoutRedirectUris)
	}
	uris := []string{"https://app.example.com/bye"}
	c.update(func(cl *api.Client) { cl.RefreshTokenLifetime, cl.PostLogoutRedirectUris = "session", uris })
	c.refresh()
	for _, key := range []string{"refreshTokenLifetime", "postLogoutRedirectUris"} {
		if _, ok := c.inputs.GetOk(key); ok {
			t.Errorf("refresh moved %s into the inputs", key)
		}
	}
	if got := stringOf(c.state, "refreshTokenLifetime"); got != "session" {
		t.Errorf("refreshed state lifetime %q, want Dex's value as an output", got)
	}
	if got, _ := stringsOf(c.state, "postLogoutRedirectUris"); !slices.Equal(got, uris) {
		t.Errorf("refreshed state URIs %v, want Dex's list as an output", got)
	}
	if d, f := c.preview(clientProgram(nil)); d.HasChanges || len(f) > 0 {
		t.Errorf("preview without the fields: changes %s, failures %v", diffKeys(d), f)
	}

	renamed := clientProgram(map[string]property.Value{"name": str("Renamed")})
	if err := c.apply(renamed, false); err != nil {
		t.Fatal(err)
	}
	if got := c.remote(); got.Name != "Renamed" || got.RefreshTokenLifetime != "session" || !slices.Equal(got.PostLogoutRedirectUris, uris) {
		t.Errorf("after an update without the fields: name %q, lifetime %q, URIs %v", got.Name, got.RefreshTokenLifetime, got.PostLogoutRedirectUris)
	}
	if got := stringOf(c.state, "name"); got != "Renamed" {
		t.Errorf("state after the update: name %q", got)
	}
	if got := stringOf(c.state, "refreshTokenLifetime"); got != "session" {
		t.Errorf("state after the update: lifetime %q, want the value Dex kept", got)
	}
	if got, _ := stringsOf(c.state, "postLogoutRedirectUris"); !slices.Equal(got, uris) {
		t.Errorf("state after the update: URIs %v, want the list Dex kept", got)
	}
	c.refresh()
	if d, f := c.preview(renamed); d.HasChanges || len(f) > 0 {
		t.Errorf("preview after the update: changes %s, failures %v", diffKeys(d), f)
	}

	// The program can take the values over later.
	if err := c.apply(clientProgram(map[string]property.Value{
		"refreshTokenLifetime": str("standalone"), "postLogoutRedirectUris": strs("https://app.example.com/later"),
	}), false); err != nil {
		t.Fatal(err)
	}
	if got := c.remote(); got.RefreshTokenLifetime != "standalone" || !slices.Equal(got.PostLogoutRedirectUris, []string{"https://app.example.com/later"}) {
		t.Errorf("taking over stored lifetime %q, URIs %v", got.RefreshTokenLifetime, got.PostLogoutRedirectUris)
	}
}

// Without the fields anywhere, nothing about the client changes: no output, no
// input, no diff. This is how every 0.14.0 client refreshes.
func TestClientSessionFields_absentEverywhere(t *testing.T) {
	c := newClientUnderTest(t, newFakeDex())
	if err := c.apply(clientProgram(nil), false); err != nil {
		t.Fatal(err)
	}
	c.refresh()
	for what, m := range map[string]property.Map{"inputs": c.inputs, "state": c.state} {
		for _, key := range []string{"refreshTokenLifetime", "postLogoutRedirectUris"} {
			if _, ok := m.GetOk(key); ok {
				t.Errorf("refreshed %s contain %s", what, key)
			}
		}
	}
	if d, f := c.preview(clientProgram(nil)); d.HasChanges || len(f) > 0 {
		t.Errorf("preview: changes %s, failures %v", diffKeys(d), f)
	}
}

func TestClientSessionFields_importAdoptsRemoteValues(t *testing.T) {
	dex := newFakeDex()
	dex.clients["app"] = &api.Client{Id: "app", Name: "App", Secret: clientCanary, RedirectUris: []string{"https://app.example.com/callback"},
		RefreshTokenLifetime: "session", PostLogoutRedirectUris: []string{"https://app.example.com/bye"}}
	dex.clients["plain"] = &api.Client{Id: "plain", Name: "Plain", Secret: clientCanary, RedirectUris: []string{"https://app.example.com/callback"}}
	s := newProviderAgainst(t, dex)

	imported, err := s.Read(p.ReadRequest{ID: "app", Urn: clientTestURN})
	if err != nil {
		t.Fatal(err)
	}
	if got := stringOf(imported.Inputs, "refreshTokenLifetime"); got != "session" {
		t.Errorf("imported lifetime %q", got)
	}
	if got, _ := stringsOf(imported.Inputs, "postLogoutRedirectUris"); !slices.Equal(got, []string{"https://app.example.com/bye"}) {
		t.Errorf("imported URIs %v", got)
	}
	plain, err := s.Read(p.ReadRequest{ID: "plain", Urn: clientTestURN})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"refreshTokenLifetime", "postLogoutRedirectUris"} {
		if _, ok := plain.Inputs.GetOk(key); ok {
			t.Errorf("import of a client without %s added it to the inputs", key)
		}
	}
}

// Dex v2.45 drops the fields without an error, so set values are refused at
// preview and never reach the server.
func TestClientSessionFields_refusedOnDex245(t *testing.T) {
	for name, program := range map[string]property.Map{
		"refreshTokenLifetime":   lifetimeProgram("standalone"),
		"postLogoutRedirectUris": postLogoutProgram("https://app.example.com/bye"),
		"empty list":             postLogoutProgram(),
	} {
		t.Run(name, func(t *testing.T) {
			dex := newFakeDex()
			dex.version = &api.VersionResp{Server: "v2.45.1", Api: 3}
			c := newClientUnderTest(t, dex)
			for _, dryRun := range []bool{true, false} {
				err := c.apply(program, dryRun)
				if err == nil || !strings.Contains(err.Error(), "needs Dex v2.46") || !strings.Contains(err.Error(), `"v2.45.1"`) {
					t.Errorf("create, dryRun=%v: err = %v, want the version refusal", dryRun, err)
				}
			}
			if c.writes() != 0 {
				t.Errorf("the refused create wrote to Dex (%d writes)", c.writes())
			}

			if err := c.apply(clientProgram(nil), false); err != nil {
				t.Fatalf("create without the fields on v2.45: %v", err)
			}
			before := c.writes()
			for _, dryRun := range []bool{true, false} {
				if err := c.apply(program, dryRun); err == nil || !strings.Contains(err.Error(), "needs Dex v2.46") {
					t.Errorf("update, dryRun=%v: err = %v, want the version refusal", dryRun, err)
				}
			}
			if c.writes() != before {
				t.Error("the refused update wrote to Dex")
			}
		})
	}
}

func TestGetClient_sessionFields(t *testing.T) {
	dex := seededDex()
	dex.clients["web"].RefreshTokenLifetime = "session"
	dex.clients["web"].PostLogoutRedirectUris = []string{"https://web.example.com/bye"}
	c, err := invoke(t, dex, "getClient", map[string]property.Value{"id": str("web")})
	if err != nil {
		t.Fatal(err)
	}
	if got := stringOf(c, "refreshTokenLifetime"); got != "session" {
		t.Errorf("getClient refreshTokenLifetime = %q", got)
	}
	if got, _ := stringsOf(c, "postLogoutRedirectUris"); !slices.Equal(got, []string{"https://web.example.com/bye"}) {
		t.Errorf("getClient postLogoutRedirectUris = %v", got)
	}
}
