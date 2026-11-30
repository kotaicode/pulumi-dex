package resources

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/pulumi/pulumi/sdk/v3/go/property"
)

// ============================================================================
// Refresh round-trip helpers
// ============================================================================

// typedOIDCConfigKeys are the Dex OIDC config keys that AzureOidcConnector and
// CognitoOidcConnector derive from their typed inputs. Every other key in a
// remote config came from extraOidc.
var typedOIDCConfigKeys = map[string]bool{
	"issuer": true, "clientID": true, "clientSecret": true, "redirectURI": true, "scopes": true, "userNameKey": true,
}

// extraOIDCFromConfig returns the config entries that have no typed field, so that
// extraOidc survives a refresh. When there are none, it mirrors the prior input:
// nil if extraOidc was omitted, an empty map if it was given empty.
func extraOIDCFromConfig(config map[string]any, prior map[string]any) map[string]any {
	extra := map[string]any{}
	for k, v := range config {
		if !typedOIDCConfigKeys[k] {
			extra[k] = v
		}
	}
	if len(extra) == 0 && prior == nil {
		return nil
	}
	return extra
}

// userNameSourceFromConfig reports the remote userNameKey as userNameSource. Create
// writes defaultKey when userNameSource is omitted, so that value is reported as
// omitted again unless the prior input set it explicitly. Any other value is real
// remote state and is reported as is.
func userNameSourceFromConfig(key, defaultKey string, prior *string) *string {
	if key == "" || (key == defaultKey && prior == nil) {
		return nil
	}
	return &key
}

// rawConfigFromRemote returns the remote connector config as rawConfig. If it is
// the same JSON document as the prior input, ignoring formatting and object key
// order, the prior string is kept so that reformatting alone never shows a change.
func rawConfigFromRemote(remote []byte, prior *string) string {
	if prior != nil && jsonEqual([]byte(*prior), remote) {
		return *prior
	}
	return string(remote)
}

// jsonEqual compares two JSON documents semantically. Numbers are compared by their
// literal text so that large integers are not rounded through float64.
func jsonEqual(a, b []byte) bool {
	var va, vb any
	if decodeJSONNumber(a, &va) != nil || decodeJSONNumber(b, &vb) != nil {
		return false
	}
	return reflect.DeepEqual(va, vb)
}

func decodeJSONNumber(data []byte, v *any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data after JSON value")
	}
	return nil
}

// ============================================================================
// List inputs that Dex treats as sets
// ============================================================================

// readListInput reports a list from Dex for the state and for the inputs, for
// restrictions that an omitted input leaves alone. A list the program manages
// (a prior input, even an empty one) is reported in both, in the prior order
// when it holds the same entries. A list set only in Dex is an output on
// refresh, so an omitted input never proposes a change; an import adopts it,
// so the restriction shows up in the program.
func readListInput(remote, prior []string, managed, refreshed bool) (state, inputs []string) {
	switch {
	case managed:
		list := inPriorOrder(remote, prior)
		if list == nil {
			list = []string{}
		}
		return list, list
	case len(remote) == 0:
		return nil, nil
	case refreshed:
		return remote, nil
	default:
		return remote, remote
	}
}

// inPriorOrder returns prior when it holds the same entries as remote, else
// remote. For lists that Dex treats as sets.
func inPriorOrder(remote, prior []string) []string {
	if len(remote) == len(prior) && slices.Equal(slices.Sorted(slices.Values(remote)), slices.Sorted(slices.Values(prior))) {
		return prior
	}
	return remote
}

// listSet reports whether inputs set a list input, even to an empty list,
// which infer decodes as nil; only the raw inputs show the difference from an
// omitted input. Without raw inputs, as in direct calls, a non-empty typed
// list counts.
func listSet(raw property.Map, key string, typed []string) bool {
	if typed != nil {
		return true
	}
	v, ok := raw.GetOk(key)
	return ok && !v.IsNull()
}

// duplicateEntries returns the known string entries that key lists more than
// once, quoted, in order of first repetition.
func duplicateEntries(inputs property.Map, key string) []string {
	v, ok := inputs.GetOk(key)
	if !ok || !v.IsArray() {
		return nil
	}
	seen := map[string]bool{}
	var dup []string
	for _, e := range v.AsArray().All() {
		if !e.IsString() {
			continue
		}
		s := e.AsString()
		if seen[s] {
			if q := fmt.Sprintf("%q", s); !slices.Contains(dup, q) {
				dup = append(dup, q)
			}
		}
		seen[s] = true
	}
	return dup
}
