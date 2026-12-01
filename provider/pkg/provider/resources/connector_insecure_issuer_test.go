package resources

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"

	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi/sdk/v3/go/property"
)

// =============================================================================
// oidcConfig.insecureIssuer
//
// Dex has no insecureIssuer setting in any supported version, so the field
// never had an effect. It is deprecated: preview warns when it is set, and the
// stored config and refresh stay as they were, so existing stacks see no change.
// =============================================================================

// warningRecorder collects warnings the provider logs. Without an engine, as in
// the integration server, the provider logs through slog's default logger.
type warningRecorder struct {
	mu       sync.Mutex
	messages []string
}

func (r *warningRecorder) Enabled(_ context.Context, l slog.Level) bool { return l >= slog.LevelWarn }
func (r *warningRecorder) Handle(_ context.Context, rec slog.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.messages = append(r.messages, rec.Message)
	return nil
}
func (r *warningRecorder) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r *warningRecorder) WithGroup(string) slog.Handler      { return r }

func (r *warningRecorder) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.messages...)
}

func recordWarnings(t *testing.T) *warningRecorder {
	t.Helper()
	rec := &warningRecorder{}
	prev := slog.Default()
	slog.SetDefault(slog.New(rec))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return rec
}

func insecureIssuerWarnings(messages []string) int {
	n := 0
	for _, m := range messages {
		if strings.Contains(m, "insecureIssuer") {
			n++
		}
	}
	return n
}

func TestInsecureIssuer_warnsAtPreview(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value *property.Value
		warn  bool
	}{
		{"true", ptrValue(property.New(true)), true},
		{"false", ptrValue(property.New(false)), true},
		{"unknown", ptrValue(property.New(property.Computed)), true},
		{"absent", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := map[string]property.Value{
				"issuer": str("https://issuer.example.com"), "clientId": str("app"),
				"clientSecret": str(canary), "redirectUri": str("https://dex.example.com/callback"),
			}
			if tc.value != nil {
				cfg["insecureIssuer"] = *tc.value
			}
			rec := recordWarnings(t)
			failures := checkFailures(t, "dex:resources:Connector", map[string]property.Value{
				"connectorId": str("conn"), "type": str("oidc"), "name": str("Conn"), "oidcConfig": obj(cfg),
			})
			if len(failures) > 0 {
				t.Fatalf("insecureIssuer must stay accepted: %v", failures)
			}
			got := rec.all()
			if n := insecureIssuerWarnings(got); (n > 0) != tc.warn {
				t.Fatalf("insecureIssuer warnings = %d, want warning %v; all warnings: %q", n, tc.warn, got)
			}
			for _, m := range got {
				if strings.Contains(m, "insecureIssuer") {
					for _, want := range []string{"Dex has no such setting", "never had an effect", "issuerAlias"} {
						if !strings.Contains(m, want) {
							t.Errorf("warning %q does not say %q", m, want)
						}
					}
					if strings.Contains(m, canary) {
						t.Errorf("warning reveals a value: %q", m)
					}
				}
			}
		})
	}
}

func TestInsecureIssuer_deprecatedInSchema(t *testing.T) {
	resp, err := newTestProvider(t).GetSchema(p.GetSchemaRequest{})
	if err != nil {
		t.Fatalf("GetSchema: %v", err)
	}
	var schema struct {
		Types map[string]struct {
			Properties map[string]struct {
				DeprecationMessage string `json:"deprecationMessage"`
			} `json:"properties"`
		} `json:"types"`
	}
	if err := json.Unmarshal([]byte(resp.Schema), &schema); err != nil {
		t.Fatalf("decode schema: %v", err)
	}
	props := schema.Types["dex:resources:OIDCConfig"].Properties
	if msg := props["insecureIssuer"].DeprecationMessage; !strings.Contains(msg, "issuerAlias") {
		t.Errorf("insecureIssuer deprecation message = %q, want one that points to issuerAlias", msg)
	}
	for name, prop := range props {
		if name != "insecureIssuer" && prop.DeprecationMessage != "" {
			t.Errorf("%s is deprecated too: %q", name, prop.DeprecationMessage)
		}
	}
}

// The deprecation changes nothing on the wire: the key is still written, so a
// stack that sets it sees no difference between its state and Dex.
func TestInsecureIssuer_storedConfigUnchanged(t *testing.T) {
	dex := newFakeDex()
	s := newProviderAgainst(t, dex)
	urn := testURN("dex:resources:Connector")
	checked, err := s.Check(p.CheckRequest{Urn: urn, Inputs: property.NewMap(map[string]property.Value{
		"connectorId": str("conn"), "type": str("oidc"), "name": str("Conn"),
		"oidcConfig": obj(map[string]property.Value{
			"issuer": str("https://issuer.example.com"), "clientId": str("app"),
			"clientSecret": str(canary), "redirectUri": str("https://dex.example.com/callback"),
			"insecureIssuer": property.New(true),
		}),
	})})
	if err != nil || len(checked.Failures) > 0 {
		t.Fatalf("Check: %v %v", err, checked.Failures)
	}
	if _, err := s.Create(p.CreateRequest{Urn: urn, Properties: checked.Inputs}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	dex.mu.Lock()
	stored := dex.connectors["conn"].Config
	dex.mu.Unlock()
	want := `{"clientID":"app","clientSecret":"` + canary + `","insecureIssuer":true,` +
		`"issuer":"https://issuer.example.com","redirectURI":"https://dex.example.com/callback"}`
	if !jsonEqual(stored, []byte(want)) {
		t.Errorf("stored config changed:\n got  %s\n want %s", stored, want)
	}
}

func ptrValue(v property.Value) *property.Value { return &v }
