package resources

import (
	"slices"
	"strings"
	"testing"

	api "github.com/dexidp/dex/api/v2"
	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi-go-provider/integration"
	"github.com/pulumi/pulumi/sdk/v3/go/property"
)

// =============================================================================
// Client.allowedConnectors
//
// Dex v2.46 restricts a client to the connectors in allowed_connectors; an
// empty list allows all. UpdateClient applies the list only when it is not
// empty, so a restriction can be changed but never removed through the API.
// An omitted input leaves Dex's list alone; removing or emptying a managed
// list fails at preview.
// =============================================================================

// clientUnderTest replays the engine's calls for one Client against a fake Dex.
type clientUnderTest struct {
	t      *testing.T
	dex    *fakeDex
	s      integration.Server
	inputs property.Map // checked inputs of the last apply or refresh
	state  property.Map
	id     string
}

func newClientUnderTest(t *testing.T, dex *fakeDex) *clientUnderTest {
	return &clientUnderTest{t: t, dex: dex, s: newProviderAgainst(t, dex)}
}

var clientTestURN = testURN("dex:resources:Client")

// check runs Check for program against the last inputs.
func (c *clientUnderTest) check(program property.Map) (property.Map, []p.CheckFailure) {
	c.t.Helper()
	checked, err := c.s.Check(p.CheckRequest{Urn: clientTestURN, State: c.inputs, Inputs: program})
	if err != nil {
		c.t.Fatalf("Check: %v", err)
	}
	return checked.Inputs, checked.Failures
}

// apply creates the client or updates it to program, as pulumi up does.
func (c *clientUnderTest) apply(program property.Map, dryRun bool) error {
	c.t.Helper()
	checked, failures := c.check(program)
	if len(failures) > 0 {
		c.t.Fatalf("Check: %v", failures)
	}
	if c.id == "" {
		created, err := c.s.Create(p.CreateRequest{Urn: clientTestURN, Properties: checked, DryRun: dryRun})
		if err != nil || dryRun {
			return err
		}
		c.id, c.state, c.inputs = created.ID, created.Properties, checked
		return nil
	}
	updated, err := c.s.Update(p.UpdateRequest{ID: c.id, Urn: clientTestURN, State: c.state, OldInputs: c.inputs, Inputs: checked, DryRun: dryRun})
	if err != nil || dryRun {
		return err
	}
	c.state, c.inputs = updated.Properties, checked
	return nil
}

func (c *clientUnderTest) refresh() {
	c.t.Helper()
	read, err := c.s.Read(p.ReadRequest{ID: c.id, Urn: clientTestURN, Properties: c.state, Inputs: c.inputs})
	if err != nil || read.ID == "" {
		c.t.Fatalf("refresh: id=%q err=%v", read.ID, err)
	}
	c.state, c.inputs = read.Properties, read.Inputs
}

// preview returns the diff of program against the last inputs, or the check
// failures that stop the preview.
func (c *clientUnderTest) preview(program property.Map) (p.DiffResponse, []p.CheckFailure) {
	c.t.Helper()
	checked, failures := c.check(program)
	if len(failures) > 0 {
		return p.DiffResponse{}, failures
	}
	// The harness does not tell infer that the engine sends old inputs, so pass
	// them as the state as well, like current engines effectively do.
	diff, err := c.s.Diff(p.DiffRequest{ID: c.id, Urn: clientTestURN, State: c.inputs, OldInputs: c.inputs, Inputs: checked})
	if err != nil {
		c.t.Fatalf("Diff: %v", err)
	}
	return diff, nil
}

func (c *clientUnderTest) remote() *api.Client {
	c.dex.mu.Lock()
	defer c.dex.mu.Unlock()
	return c.dex.clients[c.id]
}

func (c *clientUnderTest) setRemote(allowed ...string) {
	c.dex.mu.Lock()
	defer c.dex.mu.Unlock()
	c.dex.clients[c.id].AllowedConnectors = allowed
}

func (c *clientUnderTest) writes() int {
	c.dex.mu.Lock()
	defer c.dex.mu.Unlock()
	return c.dex.writes
}

func allowedProgram(allowed ...string) property.Map {
	return clientProgram(map[string]property.Value{"allowedConnectors": strs(allowed...)})
}

// allowedOf returns the allowedConnectors in m, and whether it is present at all.
func allowedOf(m property.Map) ([]string, bool) {
	v, ok := m.GetOk("allowedConnectors")
	if !ok || v.IsNull() {
		return nil, false
	}
	var out []string
	for _, e := range v.AsArray().All() {
		out = append(out, e.AsString())
	}
	return out, true
}

func TestClientAllowedConnectors_lifecycle(t *testing.T) {
	c := newClientUnderTest(t, newFakeDex())
	if err := c.apply(allowedProgram("ldap", "github"), false); err != nil {
		t.Fatalf("create: %v", err)
	}
	if got := c.remote().AllowedConnectors; !slices.Equal(got, []string{"ldap", "github"}) {
		t.Fatalf("Dex stores %v after create", got)
	}
	c.refresh()
	if got, _ := allowedOf(c.inputs); !slices.Equal(got, []string{"ldap", "github"}) {
		t.Errorf("refreshed inputs %v", got)
	}
	if got, _ := allowedOf(c.state); !slices.Equal(got, []string{"ldap", "github"}) {
		t.Errorf("refreshed state %v", got)
	}
	if d, f := c.preview(allowedProgram("ldap", "github")); d.HasChanges || len(f) > 0 {
		t.Errorf("preview after refresh: changes %s, failures %v", diffKeys(d), f)
	}

	// Dex only checks membership: another order in Dex is no change.
	c.setRemote("github", "ldap")
	c.refresh()
	if got, _ := allowedOf(c.inputs); !slices.Equal(got, []string{"ldap", "github"}) {
		t.Errorf("refresh with the same entries in another order reported %v, want the program's order", got)
	}
	if d, f := c.preview(allowedProgram("ldap", "github")); d.HasChanges || len(f) > 0 {
		t.Errorf("preview after a reordering in Dex: changes %s, failures %v", diffKeys(d), f)
	}

	for _, next := range [][]string{{"ldap"}, {"gitlab"}, {"gitlab", "local"}} {
		if d, f := c.preview(allowedProgram(next...)); !d.HasChanges || len(f) > 0 || !strings.Contains(diffKeys(d), "allowedConnectors") {
			t.Errorf("preview of %v: changes %s, failures %v", next, diffKeys(d), f)
		}
		if err := c.apply(allowedProgram(next...), false); err != nil {
			t.Fatalf("update to %v: %v", next, err)
		}
		if got := c.remote().AllowedConnectors; !slices.Equal(got, next) {
			t.Errorf("Dex stores %v after the update to %v", got, next)
		}
		c.refresh()
		if d, f := c.preview(allowedProgram(next...)); d.HasChanges || len(f) > 0 {
			t.Errorf("preview after the update to %v: changes %s, failures %v", next, diffKeys(d), f)
		}
	}
}

// A connector added or removed in Dex is drift that the next preview shows.
func TestClientAllowedConnectors_remoteChangeIsReported(t *testing.T) {
	c := newClientUnderTest(t, newFakeDex())
	if err := c.apply(allowedProgram("ldap"), false); err != nil {
		t.Fatal(err)
	}
	c.setRemote("ldap", "github")
	c.refresh()
	d, f := c.preview(allowedProgram("ldap"))
	if !strings.Contains(diffKeys(d), "allowedConnectors") || len(f) > 0 {
		t.Errorf("a connector added in Dex was masked: changes %s, failures %v", diffKeys(d), f)
	}
}

func TestClientAllowedConnectors_removingFailsAtPreview(t *testing.T) {
	for name, program := range map[string]property.Map{
		"removed": clientProgram(nil),
		"emptied": allowedProgram(),
	} {
		t.Run(name, func(t *testing.T) {
			c := newClientUnderTest(t, newFakeDex())
			if err := c.apply(allowedProgram("ldap"), false); err != nil {
				t.Fatal(err)
			}
			_, failures := c.preview(program)
			if len(failures) != 1 || failures[0].Property != "allowedConnectors" {
				t.Fatalf("failures = %v, want one for allowedConnectors", failures)
			}
			for _, want := range []string{"ignores", "non-empty", "delete the client and create it again"} {
				if !strings.Contains(failures[0].Reason, want) {
					t.Errorf("reason %q should mention %q", failures[0].Reason, want)
				}
			}
		})
	}
}

// An explicit empty list on a client whose restriction was set outside the
// program cannot be applied either: Dex would keep the restriction.
func TestClientAllowedConnectors_emptyingAnUnmanagedRestrictionFails(t *testing.T) {
	c := newClientUnderTest(t, newFakeDex())
	if err := c.apply(clientProgram(nil), false); err != nil {
		t.Fatal(err)
	}
	c.setRemote("ldap")
	c.refresh()
	before := c.writes()
	for _, dryRun := range []bool{true, false} {
		err := c.apply(allowedProgram(), dryRun)
		if err == nil || !strings.Contains(err.Error(), "allowedConnectors") || !strings.Contains(err.Error(), "ignores") {
			t.Errorf("dryRun=%v: err = %v, want a refusal naming allowedConnectors", dryRun, err)
		}
	}
	if c.writes() != before {
		t.Error("the refused update wrote to Dex")
	}
}

// Without the field, a restriction set directly in Dex stays: updates do not
// send it, refresh shows it as an output only, and no preview proposes a change.
func TestClientAllowedConnectors_unmanagedListIsPreserved(t *testing.T) {
	c := newClientUnderTest(t, newFakeDex())
	if err := c.apply(clientProgram(nil), false); err != nil {
		t.Fatal(err)
	}
	if got := c.remote().AllowedConnectors; len(got) != 0 {
		t.Fatalf("create without the field stored %v", got)
	}
	c.setRemote("ldap")
	c.refresh()
	if _, ok := c.inputs.GetOk("allowedConnectors"); ok {
		t.Error("refresh moved the remote list into the inputs")
	}
	if got, _ := allowedOf(c.state); !slices.Equal(got, []string{"ldap"}) {
		t.Errorf("refreshed state %v, want the remote list as an output", got)
	}
	if d, f := c.preview(clientProgram(nil)); d.HasChanges || len(f) > 0 {
		t.Errorf("preview without the field: changes %s, failures %v", diffKeys(d), f)
	}

	renamed := clientProgram(map[string]property.Value{"name": str("Renamed")})
	if err := c.apply(renamed, false); err != nil {
		t.Fatal(err)
	}
	if got := c.remote(); got.Name != "Renamed" || !slices.Equal(got.AllowedConnectors, []string{"ldap"}) {
		t.Errorf("after an update without the field: name %q, allowed connectors %v", got.Name, got.AllowedConnectors)
	}
	if got, _ := allowedOf(c.state); !slices.Equal(got, []string{"ldap"}) {
		t.Errorf("state after the update %v, want the list Dex kept", got)
	}
	c.refresh()
	if d, f := c.preview(renamed); d.HasChanges || len(f) > 0 {
		t.Errorf("preview after the update: changes %s, failures %v", diffKeys(d), f)
	}

	// The program can take over the restriction later.
	if err := c.apply(allowedProgram("github"), false); err != nil {
		t.Fatal(err)
	}
	if got := c.remote().AllowedConnectors; !slices.Equal(got, []string{"github"}) {
		t.Errorf("taking over the restriction stored %v", got)
	}
}

// Without a restriction anywhere, nothing about the client changes: no output,
// no input, no diff. This is how every 0.13.0 client refreshes.
func TestClientAllowedConnectors_absentEverywhere(t *testing.T) {
	c := newClientUnderTest(t, newFakeDex())
	if err := c.apply(clientProgram(nil), false); err != nil {
		t.Fatal(err)
	}
	c.refresh()
	for what, m := range map[string]property.Map{"inputs": c.inputs, "state": c.state} {
		if _, ok := m.GetOk("allowedConnectors"); ok {
			t.Errorf("refreshed %s contain allowedConnectors", what)
		}
	}
}

func TestClientAllowedConnectors_duplicatesFailCheck(t *testing.T) {
	c := newClientUnderTest(t, newFakeDex())
	_, failures := c.check(allowedProgram("ldap", "github", "ldap"))
	if len(failures) != 1 || failures[0].Property != "allowedConnectors" || !strings.Contains(failures[0].Reason, `"ldap"`) {
		t.Errorf("failures = %v, want one naming the duplicate", failures)
	}
}

// Unknown entries are not judged at preview.
func TestClientAllowedConnectors_unknownEntriesPassCheck(t *testing.T) {
	c := newClientUnderTest(t, newFakeDex())
	unknown := property.New(property.Computed)
	program := clientProgram(map[string]property.Value{"allowedConnectors": property.New([]property.Value{unknown, unknown})})
	if _, failures := c.check(program); len(failures) > 0 {
		t.Errorf("unknown entries: failures %v", failures)
	}
	c2 := newClientUnderTest(t, newFakeDex())
	if err := c2.apply(allowedProgram("ldap"), false); err != nil {
		t.Fatal(err)
	}
	if _, failures := c2.check(clientProgram(map[string]property.Value{"allowedConnectors": unknown})); len(failures) > 0 {
		t.Errorf("an unknown list replacing a managed one: failures %v", failures)
	}
}

func TestClientAllowedConnectors_importAdoptsRemoteList(t *testing.T) {
	dex := newFakeDex()
	dex.clients["app"] = &api.Client{Id: "app", Name: "App", Secret: clientCanary, RedirectUris: []string{"https://app.example.com/callback"},
		AllowedConnectors: []string{"ldap", "github"}}
	dex.clients["open"] = &api.Client{Id: "open", Name: "Open", Secret: clientCanary, RedirectUris: []string{"https://app.example.com/callback"}}
	s := newProviderAgainst(t, dex)

	imported, err := s.Read(p.ReadRequest{ID: "app", Urn: clientTestURN})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := allowedOf(imported.Inputs); !slices.Equal(got, []string{"ldap", "github"}) {
		t.Errorf("imported inputs %v, want the remote list", got)
	}
	open, err := s.Read(p.ReadRequest{ID: "open", Urn: clientTestURN})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := open.Inputs.GetOk("allowedConnectors"); ok {
		t.Error("import of an unrestricted client added allowedConnectors to the inputs")
	}
}

// Dex v2.45 drops allowed_connectors without an error, so a set list must be
// refused at preview, and never reach the server.
func TestClientAllowedConnectors_refusedOnDex245(t *testing.T) {
	dex := newFakeDex()
	dex.version = &api.VersionResp{Server: "v2.45.1", Api: 3}

	c := newClientUnderTest(t, dex)
	for _, dryRun := range []bool{true, false} {
		err := c.apply(allowedProgram("ldap"), dryRun)
		if err == nil || !strings.Contains(err.Error(), "needs Dex v2.46") || !strings.Contains(err.Error(), `"v2.45.1"`) {
			t.Errorf("create, dryRun=%v: err = %v, want the version refusal", dryRun, err)
		}
	}
	if c.writes() != 0 {
		t.Errorf("the refused create wrote to Dex (%d writes)", c.writes())
	}

	// An existing client without the field keeps working on v2.45.
	if err := c.apply(clientProgram(nil), false); err != nil {
		t.Fatalf("create without the field on v2.45: %v", err)
	}
	c.refresh()
	if d, f := c.preview(clientProgram(nil)); d.HasChanges || len(f) > 0 {
		t.Errorf("preview on v2.45: changes %s, failures %v", diffKeys(d), f)
	}
	before := c.writes()
	for _, dryRun := range []bool{true, false} {
		if err := c.apply(allowedProgram("ldap"), dryRun); err == nil || !strings.Contains(err.Error(), "needs Dex v2.46") {
			t.Errorf("update, dryRun=%v: err = %v, want the version refusal", dryRun, err)
		}
	}
	if c.writes() != before {
		t.Error("the refused update wrote to Dex")
	}
}

func TestGetClient_allowedConnectors(t *testing.T) {
	dex := seededDex()
	dex.clients["web"].AllowedConnectors = []string{"ldap"}
	c, err := invoke(t, dex, "getClient", map[string]property.Value{"id": str("web")})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := allowedOf(c); !slices.Equal(got, []string{"ldap"}) {
		t.Errorf("getClient allowedConnectors = %v", got)
	}
}

// An explicit empty list is managed: it round-trips cleanly, and a
// restriction added in Dex afterwards shows up instead of hiding behind it.
func TestClientAllowedConnectors_explicitEmptyList(t *testing.T) {
	c := newClientUnderTest(t, newFakeDex())
	if err := c.apply(allowedProgram(), false); err != nil {
		t.Fatal(err)
	}
	c.refresh()
	if got, ok := allowedOf(c.inputs); !ok || len(got) != 0 {
		t.Errorf("refreshed inputs: %v (present %v), want an empty list", got, ok)
	}
	if d, f := c.preview(allowedProgram()); d.HasChanges || len(f) > 0 {
		t.Errorf("preview after refresh: changes %s, failures %v", diffKeys(d), f)
	}

	c.setRemote("ldap")
	c.refresh()
	if got, _ := allowedOf(c.inputs); !slices.Equal(got, []string{"ldap"}) {
		t.Errorf("refreshed inputs %v, want the restriction added in Dex", got)
	}
	if _, failures := c.preview(allowedProgram()); len(failures) != 1 || failures[0].Property != "allowedConnectors" {
		t.Errorf("preview of [] against a restriction in Dex: failures %v, want the refusal", failures)
	}
}

func TestClientAllowedConnectors_explicitEmptyListRefusedOnDex245(t *testing.T) {
	dex := newFakeDex()
	dex.version = &api.VersionResp{Server: "v2.45.1", Api: 3}
	c := newClientUnderTest(t, dex)
	if err := c.apply(allowedProgram(), true); err == nil || !strings.Contains(err.Error(), "needs Dex v2.46") {
		t.Errorf("err = %v, want the version refusal", err)
	}
}
