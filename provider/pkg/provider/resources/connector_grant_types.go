package resources

import (
	"fmt"
	"slices"
	"strings"

	api "github.com/dexidp/dex/api/v2"
	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi-go-provider/infer"
	"github.com/pulumi/pulumi/sdk/v3/go/property"
)

// ConnectorGrantTypes is the grantTypes input of every connector resource.
// Each connector's inputs embed it; connectorController sends and reads it.
type ConnectorGrantTypes struct {
	GrantTypes []string `pulumi:"grantTypes,optional"`
}

// Annotate provides schema metadata for ConnectorGrantTypes.
func (g *ConnectorGrantTypes) Annotate(a infer.Annotator) {
	a.Describe(&g.GrantTypes, "Grant types this connector may be used for (Dex v2.46 or later): "+
		strings.Join(dexGrantTypes, ", ")+". An empty list allows every grant type. "+
		"Leave it out to keep whatever Dex has; refresh then shows Dex's list as an output. "+
		"Once set, removing it from the program fails at preview: set an empty list to remove the restriction. "+
		"Which grant types Dex offers at all is set server-wide in Dex's oauth2.grantTypes.")
}

func (g *ConnectorGrantTypes) grantTypesInput() *ConnectorGrantTypes { return g }

// grantTypesField returns the embedded ConnectorGrantTypes of a pointer to a
// connector's inputs or state. Every connector embeds it, so a type without
// it is a programming error.
func grantTypesField(v any) *ConnectorGrantTypes {
	g, ok := v.(interface{ grantTypesInput() *ConnectorGrantTypes })
	if !ok {
		panic(fmt.Sprintf("%T does not embed ConnectorGrantTypes", v))
	}
	return g.grantTypesInput()
}

// managesGrantTypes reports whether the inputs set grantTypes, even to an
// empty list, which only the raw inputs show.
func managesGrantTypes(raw property.Map, args any) bool {
	return listSet(raw, "grantTypes", grantTypesField(args).GrantTypes)
}

// dexGrantTypes are the values Dex accepts for a connector (Dex v2.46.1,
// server/connectors/policy.go); Dex refuses any other.
var dexGrantTypes = []string{
	"authorization_code", "refresh_token", "implicit", "password",
	"urn:ietf:params:oauth:grant-type:device_code", "urn:ietf:params:oauth:grant-type:token-exchange",
}

// grantTypeFailures checks grantTypes at preview: only Dex's values, no
// duplicates, and a managed list is not removed from the program, which would
// leave Dex's restriction in place unmanaged. Unknown values are not judged.
func grantTypeFailures(oldInputs, newInputs property.Map) []p.CheckFailure {
	var failures []p.CheckFailure
	fail := func(reason string) {
		failures = append(failures, p.CheckFailure{Property: "grantTypes", Reason: reason})
	}
	if v, ok := newInputs.GetOk("grantTypes"); ok && v.IsArray() {
		var unsupported []string
		for _, e := range v.AsArray().All() {
			if e.IsString() && !slices.Contains(dexGrantTypes, e.AsString()) {
				unsupported = append(unsupported, fmt.Sprintf("%q", e.AsString()))
			}
		}
		if len(unsupported) > 0 {
			fail(fmt.Sprintf("Dex does not support grant type %s; use %s",
				strings.Join(unsupported, ", "), strings.Join(dexGrantTypes, ", ")))
		}
	}
	if dup := duplicateEntries(newInputs, "grantTypes"); len(dup) > 0 {
		fail(fmt.Sprintf("lists %s more than once; Dex only checks whether a grant type is in the list", strings.Join(dup, ", ")))
	}
	old, ok := oldInputs.GetOk("grantTypes")
	if ok && old.IsArray() && old.AsArray().Len() > 0 {
		if v, ok := newInputs.GetOk("grantTypes"); !ok || v.IsNull() {
			fail("removing grantTypes from the program would leave the restriction in Dex without Pulumi managing it. " +
				"Set grantTypes: [] to allow every grant type, or keep the list")
		}
	}
	return failures
}

// newGrantTypes is UpdateConnector's new_grant_types: nil leaves Dex's list,
// an empty wrapper clears it.
func newGrantTypes(managed bool, grantTypes []string) *api.GrantTypes {
	if !managed {
		return nil
	}
	return &api.GrantTypes{GrantTypes: grantTypes}
}
