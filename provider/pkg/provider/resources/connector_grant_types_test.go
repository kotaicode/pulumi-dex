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
// grantTypes on every connector resource
//
// Dex v2.46 lets a connector serve only some grant types; an empty list allows
// all. UpdateConnector takes the list in a wrapper: absent leaves it, an empty
// wrapper clears it. An omitted input leaves Dex's list alone; an explicit
// grantTypes: [] removes the restriction; removing a managed list from the
// program fails at preview. The contract suite covers the lifecycle for all
// resources; these tests cover the preview rules and the version gate.
// =============================================================================

// fakeContractDex is the contract suite's fake Dex, optionally on Dex v2.45.
func fakeContractDex(t *testing.T, v245 bool) (contractDex, *fakeDex) {
	dex := newFakeDex()
	if v245 {
		dex.version = &api.VersionResp{Server: "v2.45.1", Api: 3}
	}
	return contractDex{addr: serveFakeDex(t, dex), fake: dex, grantTypes: !v245, id: func(name string) string { return name }}, dex
}

func checkGrantTypes(t *testing.T, s integration.Server, c connectorContract, old, program map[string]property.Value) []p.CheckFailure {
	t.Helper()
	req := p.CheckRequest{Urn: testURN(c.token), Inputs: property.NewMap(program)}
	if old != nil {
		req.State = property.NewMap(old)
	}
	resp, err := s.Check(req)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	return resp.Failures
}

func TestConnectorGrantTypes_checkRules(t *testing.T) {
	unknown := property.New(property.Computed)
	for _, c := range connectorContracts() {
		t.Run(c.short(), func(t *testing.T) {
			d, _ := fakeContractDex(t, false)
			s := d.provider(t)
			program := func(v property.Value) map[string]property.Value {
				return with(c.inputs("conn"), map[string]property.Value{"grantTypes": v})
			}
			without := c.inputs("conn")

			if f := checkGrantTypes(t, s, c, nil, program(strs(fakeGrantTypes...))); len(f) > 0 {
				t.Errorf("all six grant types: failures %v", f)
			}
			f := checkGrantTypes(t, s, c, nil, program(strs("password", "client_credentials")))
			if len(f) != 1 || f[0].Property != "grantTypes" || !strings.Contains(f[0].Reason, `"client_credentials"`) {
				t.Fatalf("unsupported value: failures %v", f)
			}
			for _, gt := range fakeGrantTypes {
				if !strings.Contains(f[0].Reason, gt) {
					t.Errorf("the failure should list %s: %q", gt, f[0].Reason)
				}
			}
			if f := checkGrantTypes(t, s, c, nil, program(strs("password", "password"))); len(f) != 1 || !strings.Contains(f[0].Reason, `"password"`) {
				t.Errorf("duplicate: failures %v", f)
			}
			if f := checkGrantTypes(t, s, c, nil, program(property.New([]property.Value{unknown, str("password")}))); len(f) > 0 {
				t.Errorf("unknown entry: failures %v", f)
			}

			managed := program(strs("password"))
			f = checkGrantTypes(t, s, c, managed, without)
			if len(f) != 1 || f[0].Property != "grantTypes" || !strings.Contains(f[0].Reason, "grantTypes: []") {
				t.Errorf("removing a managed list: failures %v, want guidance to set grantTypes: []", f)
			}
			if f := checkGrantTypes(t, s, c, managed, program(strs())); len(f) > 0 {
				t.Errorf("grantTypes: [] after a managed list: failures %v", f)
			}
			if f := checkGrantTypes(t, s, c, managed, program(unknown)); len(f) > 0 {
				t.Errorf("unknown list after a managed list: failures %v", f)
			}
			if f := checkGrantTypes(t, s, c, program(strs()), without); len(f) > 0 {
				t.Errorf("removing an empty list: failures %v", f)
			}
			if f := checkGrantTypes(t, s, c, without, without); len(f) > 0 {
				t.Errorf("never managed: failures %v", f)
			}
		})
	}
}

// Without the input, grant types set in Dex are an output only: refresh does
// not move them into the inputs, and an update keeps them in Dex and in state.
func TestConnectorGrantTypes_unmanagedListIsAnOutput(t *testing.T) {
	for _, c := range connectorContracts() {
		t.Run(c.short(), func(t *testing.T) {
			d, _ := fakeContractDex(t, false)
			s, raw, urn := d.provider(t), d.raw(t), testURN(c.token)
			program := c.inputs("conn")
			checked, created := contractCreate(t, d, s, c, program)
			if _, ok := grantTypesOf(created.Properties); ok {
				t.Error("create without grantTypes reports grantTypes")
			}
			rawUpdate(t, raw, &api.UpdateConnectorReq{Id: "conn", NewGrantTypes: &api.GrantTypes{GrantTypes: []string{"password"}}})
			refreshed, err := s.Read(p.ReadRequest{ID: "conn", Urn: urn, Properties: created.Properties, Inputs: checked})
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := refreshed.Inputs.GetOk("grantTypes"); ok {
				t.Error("refresh moved the remote grant types into the inputs")
			}
			if got, _ := grantTypesOf(refreshed.Properties); !slices.Equal(got, []string{"password"}) {
				t.Errorf("refreshed state: grant types %v, want the remote list as an output", got)
			}
			renamed := with(program, map[string]property.Value{"name": str("Renamed")})
			next, err := s.Check(p.CheckRequest{Urn: urn, State: refreshed.Inputs, Inputs: property.NewMap(renamed)})
			if err != nil || len(next.Failures) > 0 {
				t.Fatalf("Check: %v %v", err, next.Failures)
			}
			for _, dryRun := range []bool{true, false} {
				updated, err := s.Update(p.UpdateRequest{ID: "conn", Urn: urn, State: refreshed.Properties, OldInputs: refreshed.Inputs, Inputs: next.Inputs, DryRun: dryRun})
				if err != nil {
					t.Fatalf("Update: %v", err)
				}
				// A preview may show the output as unknown, as for any output
				// that does not mirror an input; it must not drop it.
				if dryRun && updated.Properties.Get("grantTypes").IsComputed() {
					continue
				}
				if got, _ := grantTypesOf(updated.Properties); !slices.Equal(got, []string{"password"}) {
					t.Errorf("dryRun=%v: state after the update has grant types %v, want the list Dex kept", dryRun, got)
				}
			}
		})
	}
}

// An explicit empty list is managed: a restriction added in Dex shows up as a
// change, and the next update removes it.
func TestConnectorGrantTypes_explicitEmptyListRemovesARestriction(t *testing.T) {
	c := connectorContracts()[1] // GitHubConnector
	d, _ := fakeContractDex(t, false)
	s, raw, urn := d.provider(t), d.raw(t), testURN(c.token)
	program := with(c.inputs("conn"), map[string]property.Value{"grantTypes": strs()})
	checked, created := contractCreate(t, d, s, c, program)
	rawUpdate(t, raw, &api.UpdateConnectorReq{Id: "conn", NewGrantTypes: &api.GrantTypes{GrantTypes: []string{"password"}}})
	refreshed, err := s.Read(p.ReadRequest{ID: "conn", Urn: urn, Properties: created.Properties, Inputs: checked})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := grantTypesOf(refreshed.Inputs); !slices.Equal(got, []string{"password"}) {
		t.Fatalf("refreshed inputs: grant types %v, want the restriction added in Dex", got)
	}
	next, err := s.Check(p.CheckRequest{Urn: urn, State: refreshed.Inputs, Inputs: property.NewMap(program)})
	if err != nil || len(next.Failures) > 0 {
		t.Fatalf("Check: %v %v", err, next.Failures)
	}
	if _, err := s.Update(p.UpdateRequest{ID: "conn", Urn: urn, State: refreshed.Properties, OldInputs: refreshed.Inputs, Inputs: next.Inputs}); err != nil {
		t.Fatal(err)
	}
	if got := storedConnector(t, raw, "conn").GetGrantTypes(); len(got) != 0 {
		t.Errorf("after the update Dex has %v, want no restriction", got)
	}
}

func TestConnectorGrantTypes_refusedOnDex245(t *testing.T) {
	for _, c := range connectorContracts() {
		t.Run(c.short(), func(t *testing.T) {
			d, dex := fakeContractDex(t, true)
			s, urn := d.provider(t), testURN(c.token)
			for _, list := range [][]string{{"password"}, {}} {
				program := with(c.inputs("conn"), map[string]property.Value{"grantTypes": strs(list...)})
				checked, err := s.Check(p.CheckRequest{Urn: urn, Inputs: property.NewMap(program)})
				if err != nil || len(checked.Failures) > 0 {
					t.Fatalf("Check: %v %v", err, checked.Failures)
				}
				for _, dryRun := range []bool{true, false} {
					_, err := s.Create(p.CreateRequest{Urn: urn, Properties: checked.Inputs, DryRun: dryRun})
					if err == nil || !strings.Contains(err.Error(), "needs Dex v2.46") || !strings.Contains(err.Error(), `"v2.45.1"`) {
						t.Errorf("create %v, dryRun=%v: err = %v, want the version refusal", list, dryRun, err)
					}
				}
			}
			if fakeWrites(dex) != 0 {
				t.Errorf("the refused creates wrote to Dex (%d writes)", fakeWrites(dex))
			}

			// A connector without the field keeps working; adding it is refused.
			checked, created := contractCreate(t, d, s, c, c.inputs("conn"))
			before := fakeWrites(dex)
			program := with(c.inputs("conn"), map[string]property.Value{"grantTypes": strs("password")})
			next, err := s.Check(p.CheckRequest{Urn: urn, State: checked, Inputs: property.NewMap(program)})
			if err != nil || len(next.Failures) > 0 {
				t.Fatalf("Check: %v %v", err, next.Failures)
			}
			for _, dryRun := range []bool{true, false} {
				_, err := s.Update(p.UpdateRequest{ID: "conn", Urn: urn, State: created.Properties, OldInputs: checked, Inputs: next.Inputs, DryRun: dryRun})
				if err == nil || !strings.Contains(err.Error(), "needs Dex v2.46") {
					t.Errorf("update, dryRun=%v: err = %v, want the version refusal", dryRun, err)
				}
			}
			if fakeWrites(dex) != before {
				t.Error("the refused update wrote to Dex")
			}
		})
	}
}

func TestGetConnector_grantTypes(t *testing.T) {
	dex := seededDex()
	dex.connectors["ldap"].GrantTypes = []string{"password", "refresh_token"}
	k, err := invoke(t, dex, "getConnector", map[string]property.Value{"id": str("ldap")})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := grantTypesOf(k); !slices.Equal(got, []string{"password", "refresh_token"}) {
		t.Errorf("getConnector grantTypes = %v", got)
	}
}

func fakeWrites(dex *fakeDex) int {
	dex.mu.Lock()
	defer dex.mu.Unlock()
	return dex.writes
}
