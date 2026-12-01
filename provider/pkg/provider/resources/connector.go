package resources

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"regexp/syntax"
	"strings"

	api "github.com/dexidp/dex/api/v2"
	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi-go-provider/infer"
	"github.com/pulumi/pulumi/sdk/v3/go/property"

	"github.com/kotaicode/pulumi-dex/pkg/provider"
)

// ConnectorArgs defines the inputs for a dex.Connector resource.
type ConnectorArgs struct {
	ConnectorId string      `pulumi:"connectorId" provider:"replaceOnChanges"`
	Type        string      `pulumi:"type"`
	Name        string      `pulumi:"name"`
	OIDCConfig  *OIDCConfig `pulumi:"oidcConfig,optional"`
	RawConfig   *string     `pulumi:"rawConfig,optional" provider:"secret"`

	ConnectorGrantTypes
}

// ConnectorState defines the outputs/state for a dex.Connector resource.
type ConnectorState struct {
	ConnectorArgs
}

// OIDCConfig mirrors Dex's OIDC connector JSON configuration.
// This is intentionally close to the config used in simple-client/types.go.
// Note: JSON tags match pulumi tags (camelCase) for proper decoding. We convert to Dex format in buildConnectorConfigBytes.
type OIDCConfig struct {
	Issuer                    string            `pulumi:"issuer" json:"issuer"`
	ClientId                  string            `pulumi:"clientId" json:"clientId"`                           // Match pulumi tag for decoder
	ClientSecret              string            `pulumi:"clientSecret" json:"clientSecret" provider:"secret"` //nolint:gosec // G117: Intentionally exported secret field for Pulumi provider
	RedirectUri               string            `pulumi:"redirectUri" json:"redirectUri"`                     // Match pulumi tag for decoder
	Scopes                    []string          `pulumi:"scopes,optional" json:"scopes,omitempty"`
	InsecureSkipEmailVerified *bool             `pulumi:"insecureSkipEmailVerified,optional" json:"insecureSkipEmailVerified,omitempty"`
	InsecureIssuer            *bool             `pulumi:"insecureIssuer,optional" json:"insecureIssuer,omitempty"`
	UserNameKey               *string           `pulumi:"userNameKey,optional" json:"userNameKey,omitempty"`
	ClaimMapping              *OIDCClaimMapping `pulumi:"claimMapping,optional" json:"claimMapping,omitempty"`

	// Typed since 0.16.0; before, they could only be set through extra. The
	// JSON tags are Dex's keys.
	IssuerAlias                *string                 `pulumi:"issuerAlias,optional" json:"issuerAlias,omitempty"`
	ProviderDiscoveryOverrides *OIDCDiscoveryOverrides `pulumi:"providerDiscoveryOverrides,optional" json:"providerDiscoveryOverrides,omitempty"`
	BasicAuthUnsupported       *bool                   `pulumi:"basicAuthUnsupported,optional" json:"basicAuthUnsupported,omitempty"`
	RootCas                    []string                `pulumi:"rootCas,optional" json:"rootCAs,omitempty"`
	InsecureSkipVerify         *bool                   `pulumi:"insecureSkipVerify,optional" json:"insecureSkipVerify,omitempty"`
	InsecureEnableGroups       *bool                   `pulumi:"insecureEnableGroups,optional" json:"insecureEnableGroups,omitempty"`
	AllowedGroups              []string                `pulumi:"allowedGroups,optional" json:"allowedGroups,omitempty"`
	AcrValues                  []string                `pulumi:"acrValues,optional" json:"acrValues,omitempty"`
	GetUserInfo                *bool                   `pulumi:"getUserInfo,optional" json:"getUserInfo,omitempty"`
	UserIdKey                  *string                 `pulumi:"userIdKey,optional" json:"userIDKey,omitempty"`
	PromptType                 *string                 `pulumi:"promptType,optional" json:"promptType,omitempty"`
	PkceChallenge              *string                 `pulumi:"pkceChallenge,optional" json:"pkceChallenge,omitempty"`
	OverrideClaimMapping       *bool                   `pulumi:"overrideClaimMapping,optional" json:"overrideClaimMapping,omitempty"`
	ClaimModifications         *OIDCClaimModifications `pulumi:"claimModifications,optional" json:"claimModifications,omitempty"`

	Extra map[string]any `pulumi:"extra,optional" json:"-" provider:"secret"`
}

// OIDCClaimMapping represents claim mapping configuration.
type OIDCClaimMapping struct {
	PreferredUsernameKey *string `pulumi:"preferredUsernameKey,optional" json:"preferred_username,omitempty"`
	EmailKey             *string `pulumi:"emailKey,optional" json:"email,omitempty"`
	GroupsKey            *string `pulumi:"groupsKey,optional" json:"groups,omitempty"`
}

// OIDCDiscoveryOverrides replaces endpoints from the provider's discovery
// document. Dex v2.46 also accepts deviceAuthURL, which its OIDC connector
// never uses, so it has no typed field.
type OIDCDiscoveryOverrides struct {
	AuthUrl       *string `pulumi:"authUrl,optional" json:"authURL,omitempty"`
	TokenUrl      *string `pulumi:"tokenUrl,optional" json:"tokenURL,omitempty"`
	JwksUrl       *string `pulumi:"jwksUrl,optional" json:"jwksURL,omitempty"`
	UserInfoUrl   *string `pulumi:"userInfoUrl,optional" json:"userInfoURL,omitempty"`
	EndSessionUrl *string `pulumi:"endSessionUrl,optional" json:"endSessionURL,omitempty"`
}

// OIDCClaimModifications changes the groups Dex derives from the claims.
type OIDCClaimModifications struct {
	NewGroupFromClaims []OIDCNewGroupFromClaims `pulumi:"newGroupFromClaims,optional" json:"newGroupFromClaims,omitempty"`
	FilterGroupClaims  *OIDCFilterGroupClaims   `pulumi:"filterGroupClaims,optional" json:"filterGroupClaims,omitempty"`
	ModifyGroupNames   *OIDCModifyGroupNames    `pulumi:"modifyGroupNames,optional" json:"modifyGroupNames,omitempty"`
}

// OIDCNewGroupFromClaims builds one group from claim values.
type OIDCNewGroupFromClaims struct {
	Claims         []string `pulumi:"claims" json:"claims"`
	Delimiter      *string  `pulumi:"delimiter,optional" json:"delimiter,omitempty"`
	ClearDelimiter *bool    `pulumi:"clearDelimiter,optional" json:"clearDelimiter,omitempty"`
	Prefix         *string  `pulumi:"prefix,optional" json:"prefix,omitempty"`
}

// OIDCFilterGroupClaims keeps only the groups that match a regular expression.
type OIDCFilterGroupClaims struct {
	GroupsFilter string `pulumi:"groupsFilter" json:"groupsFilter"`
}

// OIDCModifyGroupNames adds a prefix and a suffix to every group name.
type OIDCModifyGroupNames struct {
	Prefix *string `pulumi:"prefix,optional" json:"prefix,omitempty"`
	Suffix *string `pulumi:"suffix,optional" json:"suffix,omitempty"`
}

// Connector represents a Dex connector resource (generic).
type Connector struct{}

// Annotate provides schema metadata for the Connector resource.
func (c *Connector) Annotate(a infer.Annotator) {
	a.Describe(c, "Manages a generic connector (upstream identity provider) in Dex. Use this resource for connectors not covered by specific connector types, or when you need full control over the connector configuration.")
}

// Annotate provides schema metadata for ConnectorArgs.
func (c *ConnectorArgs) Annotate(a infer.Annotator) {
	a.Describe(&c.ConnectorId, "Unique identifier for the connector.")
	a.Describe(&c.Type, "Type of connector (e.g., 'oidc', 'saml', 'ldap'). Must match a connector type supported by Dex.")
	a.Describe(&c.Name, "Human-readable name for the connector, displayed to users during login.")
	a.Describe(&c.OIDCConfig, "OIDC-specific configuration. Use this for OIDC-based connectors.")
	a.Describe(&c.RawConfig, "Raw JSON configuration for the connector. Use this for advanced configurations or connector types not directly supported. If provided, this takes precedence over OIDCConfig.")
}

// Annotate provides schema metadata for OIDCConfig.
func (c *OIDCConfig) Annotate(a infer.Annotator) {
	a.Describe(&c.Issuer, "The OIDC issuer URL (e.g., 'https://accounts.google.com').")
	a.Describe(&c.ClientId, "The OIDC client ID.")
	a.Describe(&c.ClientSecret, "The OIDC client secret.")
	a.Describe(&c.RedirectUri, "The redirect URI registered with the OIDC provider. Must match Dex's callback URL.")
	a.Describe(&c.Scopes, "List of OIDC scopes to request (e.g., 'openid', 'profile', 'email'). Defaults to ['openid', 'profile', 'email'] if not specified.")
	a.Describe(&c.InsecureSkipEmailVerified, "If true, skip verification of the 'email_verified' claim. Not recommended for production.")
	a.Describe(&c.InsecureIssuer, "Deprecated: Dex has no such setting, so this never had an effect. "+
		"The provider still writes it to the connector config. If your provider's discovery issuer differs from its issuer, use issuerAlias.")
	a.Deprecate(&c.InsecureIssuer, insecureIssuerDeprecation)
	a.Describe(&c.UserNameKey, "The claim key to use as the username (e.g., 'preferred_username', 'email', 'sub').")
	a.Describe(&c.ClaimMapping, "Mapping of OIDC claims to Dex user attributes.")
	a.Describe(&c.IssuerAlias, "The issuer that the provider's discovery document and ID tokens name, when it differs from issuer, "+
		"the URL Dex fetches the discovery document from. Without it, Dex refuses such a provider.")
	a.Describe(&c.ProviderDiscoveryOverrides, "Endpoints that replace the ones in the provider's discovery document.")
	a.Describe(&c.BasicAuthUnsupported, "If true, Dex sends the client ID and secret in the token request body instead of "+
		"HTTP basic authentication. Unset, Dex decides by the issuer: body for Okta, basic authentication otherwise.")
	a.Describe(&c.RootCas, "CA certificates Dex trusts for the provider, in addition to the system roots. "+
		"Dex reads each entry as a file path on the Dex host first, then as base64-encoded PEM, then as PEM text. "+
		"Inline PEM is recommended: the provider sends entries as written and never reads local files.")
	a.Describe(&c.InsecureSkipVerify, "If true, Dex does not verify the provider's TLS certificate. Not recommended for production.")
	a.Describe(&c.InsecureEnableGroups, "If true, Dex reads the user's groups from the groups claim (see claimMapping.groupsKey). "+
		"Without it, users get no groups from this connector, and allowedGroups and the group modifications have no groups to work on.")
	a.Describe(&c.AllowedGroups, "If set, only members of at least one of these groups can log in, and the user's groups are "+
		"limited to these. Needs insecureEnableGroups.")
	a.Describe(&c.AcrValues, "Authentication context class references Dex requests from the provider (the acr_values parameter), "+
		"in order of preference.")
	a.Describe(&c.GetUserInfo, "If true, Dex also reads the user's claims from the provider's userinfo endpoint.")
	a.Describe(&c.UserIdKey, "The claim Dex uses as the user ID. Defaults to 'sub'.")
	a.Describe(&c.PromptType, "The prompt parameter Dex sends to the provider when a client requests offline_access. "+
		"Defaults to 'consent'.")
	a.Describe(&c.PkceChallenge, "The PKCE method Dex uses with the provider: 'S256' or 'plain'. "+
		"Unset, Dex picks the best method the provider's discovery document offers, or none.")
	a.Describe(&c.OverrideClaimMapping, "If true, claimMapping applies even when the standard claim (preferred_username, email, "+
		"groups) is present. By default, claimMapping is used only when the standard claim is missing.")
	a.Describe(&c.ClaimModifications, "Changes to the groups Dex derives from the claims.")
	a.Describe(&c.Extra, "Additional OIDC configuration fields as key-value pairs. A key that a typed field sets cannot also be set here.")
}

// Annotate provides schema metadata for OIDCClaimMapping.
func (c *OIDCClaimMapping) Annotate(a infer.Annotator) {
	a.Describe(&c.PreferredUsernameKey, "The OIDC claim key that contains the user's preferred username.")
	a.Describe(&c.EmailKey, "The OIDC claim key that contains the user's email address.")
	a.Describe(&c.GroupsKey, "The OIDC claim key that contains the user's group memberships.")
}

// Annotate provides schema metadata for OIDCDiscoveryOverrides.
func (c *OIDCDiscoveryOverrides) Annotate(a infer.Annotator) {
	a.Describe(&c.AuthUrl, "The authorization endpoint Dex redirects users to.")
	a.Describe(&c.TokenUrl, "The token endpoint.")
	a.Describe(&c.JwksUrl, "The URL of the provider's signing keys.")
	a.Describe(&c.UserInfoUrl, "The userinfo endpoint, used with getUserInfo. Needs Dex v2.46 or later; must be an absolute http or https URL.")
	a.Describe(&c.EndSessionUrl, "The end-session endpoint Dex redirects to when a user logs out of Dex. "+
		"Dex v2.46 or later, with sessions enabled; must be an absolute http or https URL.")
}

// Annotate provides schema metadata for OIDCClaimModifications.
func (c *OIDCClaimModifications) Annotate(a infer.Annotator) {
	a.Describe(&c.NewGroupFromClaims, "Groups built from claim values, added after the user's groups in this order.")
	a.Describe(&c.FilterGroupClaims, "Keeps only the groups that match a regular expression.")
	a.Describe(&c.ModifyGroupNames, "Adds a prefix and a suffix to the name of every group read from the groups claim.")
}

// Annotate provides schema metadata for OIDCNewGroupFromClaims.
func (c *OIDCNewGroupFromClaims) Annotate(a infer.Annotator) {
	a.Describe(&c.Claims, "The claims whose values make up the group, in order. Claims that are missing or not strings are skipped.")
	a.Describe(&c.Delimiter, "The string that joins the prefix and the claim values.")
	a.Describe(&c.ClearDelimiter, "If true, Dex removes the delimiter from the claim values before joining them.")
	a.Describe(&c.Prefix, "The string placed before the first claim value.")
}

// Annotate provides schema metadata for OIDCFilterGroupClaims.
func (c *OIDCFilterGroupClaims) Annotate(a infer.Annotator) {
	a.Describe(&c.GroupsFilter, "A Go regular expression (RE2 syntax); groups that do not match are dropped. "+
		"It matches anywhere in the name unless anchored with ^ and $.")
}

// Annotate provides schema metadata for OIDCModifyGroupNames.
func (c *OIDCModifyGroupNames) Annotate(a infer.Annotator) {
	a.Describe(&c.Prefix, "The string added before every group name.")
	a.Describe(&c.Suffix, "The string added after every group name.")
}

// Annotate provides schema metadata for ConnectorState.
func (c *ConnectorState) Annotate(a infer.Annotator) {
	// ConnectorState embeds ConnectorArgs, so field descriptions are inherited
}

// WireDependencies marks credential-bearing outputs secret regardless of how the
// input was supplied, so plain literals, refresh and import never store them in plaintext.
func (c *Connector) WireDependencies(f infer.FieldSelector, _ *ConnectorArgs, state *ConnectorState) {
	f.OutputField(&state.RawConfig).AlwaysSecret()
	f.OutputField(&state.OIDCConfig).AlwaysSecret()
}

// insecureIssuerDeprecation explains oidcConfig.insecureIssuer, which Dex does
// not know. The key stays on the wire so that existing stacks refresh unchanged.
const insecureIssuerDeprecation = "Dex has no such setting; it never had an effect. " +
	"If your provider's discovery issuer differs from its issuer, use issuerAlias."

// Check enforces the input rules at preview: exactly one of oidcConfig and
// rawConfig, no oidcConfig.extra key that a typed oidcConfig field sets, and
// oidcConfig values Dex would only reject, or ignore, at login. It warns when
// oidcConfig sets the deprecated insecureIssuer, and when it sets a userinfo
// endpoint that Dex does not call.
func (c *Connector) Check(ctx context.Context, req infer.CheckRequest) (infer.CheckResponse[ConnectorArgs], error) {
	args, failures, err := infer.DefaultCheck[ConnectorArgs](ctx, req.NewInputs)
	if err != nil {
		return infer.CheckResponse[ConnectorArgs]{Failures: failures}, err
	}
	failures = append(failures, grantTypeFailures(req.OldInputs, req.NewInputs)...)
	failures = append(failures, checkConnectorInputMode(req.NewInputs)...)
	if oidc := req.NewInputs.Get("oidcConfig"); oidc.IsMap() {
		cfg := oidc.AsMap()
		failures = append(failures, checkExtensionKeys(cfg.Get("extra"), "oidcConfig.extra", genericOIDCKeysSet(cfg))...)
		failures = append(failures, oidcConfigFailures(cfg)...)
		if inputSet(cfg, "insecureIssuer") {
			p.GetLogger(ctx).Warning("oidcConfig.insecureIssuer is deprecated: " + insecureIssuerDeprecation)
		}
		if v := cfg.Get("pkceChallenge"); v.IsString() && v.AsString() == "plain" {
			p.GetLogger(ctx).Warning(pkcePlainWarning)
		}
		if inputSet(oidcOverrides(cfg), "userInfoUrl") && oidcFlag(cfg, "getUserInfo") == flagOff {
			p.GetLogger(ctx).Warning("oidcConfig.providerDiscoveryOverrides.userInfoUrl has no effect without " +
				"oidcConfig.getUserInfo: true: Dex calls the userinfo endpoint only then")
		}
	}
	return infer.CheckResponse[ConnectorArgs]{Inputs: args, Failures: failures}, nil
}

// pkcePlainWarning explains what Dex does with pkceChallenge "plain": Dex
// v2.45 and v2.46 send no code challenge with it, then send the verifier in
// the token request.
const pkcePlainWarning = `oidcConfig.pkceChallenge "plain": Dex v2.45 and v2.46 send no PKCE code challenge with this method, ` +
	`so the provider starts no PKCE flow, and a provider that checks PKCE refuses the login. Use "S256", or leave it out to let Dex choose`

// oidcConfigFailures checks oidcConfig values that Dex stores unchecked and
// then rejects or ignores at login. Unknown values are not judged.
func oidcConfigFailures(cfg property.Map) []p.CheckFailure {
	var failures []p.CheckFailure
	fail := func(prop, reason string) {
		failures = append(failures, p.CheckFailure{Property: "oidcConfig." + prop, Reason: reason})
	}
	// Dex refuses to open the connector, and so every login through it, when
	// the end-session endpoint is not an http or https URL.
	for _, key := range []string{"userInfoUrl", "endSessionUrl"} {
		if v := oidcOverrides(cfg).Get(key); v.IsString() && !absoluteHTTPURL(v.AsString()) {
			fail("providerDiscoveryOverrides."+key, "must be an absolute http or https URL")
		}
	}
	if v := cfg.Get("pkceChallenge"); v.IsString() && v.AsString() != "S256" && v.AsString() != "plain" {
		fail("pkceChallenge", `must be "S256" or "plain"; leave it out to let Dex pick the method from the provider's discovery document`)
	}
	if v := cfg.Get("rootCas"); v.IsArray() {
		for i, e := range v.AsArray().All() {
			// An entry with a PEM header is meant as inline PEM; Dex would read
			// any other entry as a path on its host or as base64 first.
			if e.IsString() && strings.Contains(e.AsString(), "-----BEGIN") && !x509.NewCertPool().AppendCertsFromPEM([]byte(e.AsString())) {
				fail(fmt.Sprintf("rootCas[%d]", i), "contains a PEM header but no PEM-encoded certificate")
			}
		}
	}
	if v := cfg.Get("allowedGroups"); v.IsArray() && v.AsArray().Len() > 0 && oidcFlag(cfg, "insecureEnableGroups") == flagOff {
		fail("allowedGroups", "allowedGroups needs insecureEnableGroups: true; without it Dex reads no groups, "+
			"ignores allowedGroups and lets every user log in")
	}
	if mods := cfg.Get("claimModifications"); mods.IsMap() {
		if v := mods.AsMap().Get("filterGroupClaims"); v.IsMap() {
			if f := v.AsMap().Get("groupsFilter"); f.IsString() {
				var syntaxErr *syntax.Error
				if _, err := regexp.Compile(f.AsString()); errors.As(err, &syntaxErr) {
					// Dex would ignore the filter and keep every group.
					fail("claimModifications.filterGroupClaims.groupsFilter", "is not a valid Go regular expression: "+string(syntaxErr.Code))
				}
			}
		}
		if v := mods.AsMap().Get("newGroupFromClaims"); v.IsArray() {
			for i, e := range v.AsArray().All() {
				if !e.IsMap() {
					continue
				}
				if claims := e.AsMap().Get("claims"); claims.IsArray() && claims.AsArray().Len() == 0 {
					fail(fmt.Sprintf("claimModifications.newGroupFromClaims[%d].claims", i), "needs at least one claim; Dex adds no group without one")
				}
			}
		}
	}
	return failures
}

// oidcOverrides returns oidcConfig.providerDiscoveryOverrides, or an empty
// map when it is not a known object.
func oidcOverrides(cfg property.Map) property.Map {
	if v := cfg.Get("providerDiscoveryOverrides"); v.IsMap() {
		return v.AsMap()
	}
	return property.Map{}
}

type flag int

const (
	flagOff flag = iota
	flagOn
	flagUnknown
)

// oidcFlag reports a boolean oidcConfig setting, set by its typed input or
// through extra, under any spelling of its Dex key, as Dex reads it.
func oidcFlag(cfg property.Map, input string) flag {
	values := []property.Value{cfg.Get(input)}
	if extra := cfg.Get("extra"); extra.IsComputed() {
		return flagUnknown
	} else if extra.IsMap() {
		for k, v := range extra.AsMap().All() {
			if strings.EqualFold(k, input) {
				values = append(values, v)
			}
		}
	}
	for _, v := range values {
		switch {
		case v.IsComputed():
			return flagUnknown
		case v.IsBool() && v.AsBool():
			return flagOn
		}
	}
	return flagOff
}

// controller is the shared lifecycle with the generic Connector's
// rules: the type is an input, any type is read back, and an "oidc" config
// decodes into oidcConfig unless the prior inputs used rawConfig.
func (c *Connector) controller() connectorController[ConnectorArgs, ConnectorState] {
	return connectorController[ConnectorArgs, ConnectorState]{
		kind:   "connector",
		token:  tokenConnector,
		id:     func(a ConnectorArgs) string { return a.ConnectorId },
		name:   func(a ConnectorArgs) string { return a.Name },
		state:  func(a ConnectorArgs) ConnectorState { return ConnectorState{ConnectorArgs: a} },
		args:   func(s ConnectorState) ConnectorArgs { return s.ConnectorArgs },
		encode: buildConnectorConfigBytes,
		decode: func(found *api.Connector, prior ConnectorArgs) (ConnectorArgs, error) {
			var priorExtra map[string]any
			if prior.OIDCConfig != nil {
				priorExtra = prior.OIDCConfig.Extra
			}
			args := decodeConnector(found, priorExtra)
			// decodeConnector maps every "oidc" config to oidcConfig. If the prior inputs
			// used rawConfig, keep that representation so refresh does not switch modes.
			// Import has no prior inputs and still gets the typed decoding.
			if prior.RawConfig != nil && *prior.RawConfig != "" {
				raw := rawConfigFromRemote(found.Config, prior.RawConfig)
				args.OIDCConfig, args.RawConfig = nil, &raw
			}
			return args, nil
		},
		requires:    requireOIDCFeatures,
		typeOf:      func(a ConnectorArgs) string { return a.Type },
		validate:    validateConnectorArgs,
		listFailure: "failed to list Dex connectors",
		idChanged: func(old, id string) error {
			return fmt.Errorf("connectorId cannot be changed (was %q, got %q)", old, id)
		},
		requireDeleteID: true,
	}
}

// Create creates a new connector in Dex.
func (c *Connector) Create(ctx context.Context, req infer.CreateRequest[ConnectorArgs]) (infer.CreateResponse[ConnectorState], error) {
	return c.controller().create(ctx, req)
}

// Read reads an existing connector from Dex.
func (c *Connector) Read(ctx context.Context, req infer.ReadRequest[ConnectorArgs, ConnectorState]) (infer.ReadResponse[ConnectorArgs, ConnectorState], error) {
	return c.controller().read(ctx, req)
}

// Update updates an existing connector in Dex.
func (c *Connector) Update(ctx context.Context, req infer.UpdateRequest[ConnectorArgs, ConnectorState]) (infer.UpdateResponse[ConnectorState], error) {
	return c.controller().update(ctx, req)
}

// Delete deletes a connector from Dex.
func (c *Connector) Delete(ctx context.Context, req infer.DeleteRequest[ConnectorState]) (infer.DeleteResponse, error) {
	return c.controller().delete(ctx, req)
}

// requireOIDCFeatures returns the features that the typed discovery
// overrides need: Dex v2.45 would store them without applying them. Keys
// carried in extra are not judged.
func requireOIDCFeatures(args ConnectorArgs) []provider.Feature {
	if args.OIDCConfig == nil || args.OIDCConfig.ProviderDiscoveryOverrides == nil {
		return nil
	}
	var needed []provider.Feature
	if args.OIDCConfig.ProviderDiscoveryOverrides.UserInfoUrl != nil {
		needed = append(needed, provider.ConnectorOIDCUserInfoURL)
	}
	if args.OIDCConfig.ProviderDiscoveryOverrides.EndSessionUrl != nil {
		needed = append(needed, provider.ConnectorOIDCEndSessionURL)
	}
	return needed
}

// validateConnectorArgs enforces high-level invariants for connectors.
func validateConnectorArgs(args ConnectorArgs) error {
	if args.ConnectorId == "" {
		return fmt.Errorf("connectorId is required")
	}
	if args.Type == "" {
		return fmt.Errorf("type is required")
	}
	if args.Name == "" {
		return fmt.Errorf("name is required")
	}

	oidcSet := args.OIDCConfig != nil
	rawSet := args.RawConfig != nil && *args.RawConfig != ""
	if oidcSet == rawSet {
		return fmt.Errorf("exactly one of oidcConfig or rawConfig must be set")
	}
	if args.Type != "oidc" && oidcSet {
		return fmt.Errorf("oidcConfig is only valid when type == \"oidc\"")
	}
	return nil
}

// buildConnectorConfigBytes produces the JSON config bytes to send to Dex.
func buildConnectorConfigBytes(args ConnectorArgs) ([]byte, error) {
	if args.OIDCConfig != nil {
		// Convert from Pulumi format (camelCase) to Dex format (PascalCase for clientID/redirectURI).
		base := map[string]any{}
		raw, err := json.Marshal(args.OIDCConfig) //nolint:gosec // G117: the secret is meant to go into the Dex connector config
		if err != nil {
			return nil, fmt.Errorf("failed to marshal OIDC config: %w", err)
		}
		if err := json.Unmarshal(raw, &base); err != nil {
			return nil, fmt.Errorf("failed to rehydrate OIDC config: %w", err)
		}
		// Convert camelCase keys to Dex format
		if clientId, ok := base["clientId"]; ok {
			base["clientID"] = clientId
			delete(base, "clientId")
		}
		if redirectUri, ok := base["redirectUri"]; ok {
			base["redirectURI"] = redirectUri
			delete(base, "redirectUri")
		}
		// Merge Extra fields
		for k, v := range args.OIDCConfig.Extra {
			base[k] = v
		}
		out, err := json.Marshal(base)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal merged OIDC config: %w", err)
		}
		return out, nil
	}

	// Raw JSON path.
	var raw json.RawMessage
	if err := json.Unmarshal([]byte(provider.PtrOr(args.RawConfig, "")), &raw); err != nil {
		return nil, fmt.Errorf("rawConfig must be valid JSON: %w", err)
	}
	return []byte(provider.PtrOr(args.RawConfig, "")), nil
}

// oidcPromotedFields are the Dex OIDC config keys that have a typed field
// since 0.16.0, with that field. Before, programs set them through extra, and
// extra may still set them: only setting one in both places fails, and a
// refresh keeps each key where the prior inputs had it.
var oidcPromotedFields = []struct{ key, input string }{
	{"issuerAlias", "issuerAlias"},
	{"providerDiscoveryOverrides", "providerDiscoveryOverrides"},
	{"basicAuthUnsupported", "basicAuthUnsupported"},
	{"rootCAs", "rootCas"},
	{"insecureSkipVerify", "insecureSkipVerify"},
	{"insecureEnableGroups", "insecureEnableGroups"},
	{"allowedGroups", "allowedGroups"},
	{"acrValues", "acrValues"},
	{"getUserInfo", "getUserInfo"},
	{"userIDKey", "userIdKey"},
	{"promptType", "promptType"},
	{"pkceChallenge", "pkceChallenge"},
	{"overrideClaimMapping", "overrideClaimMapping"},
	{"claimModifications", "claimModifications"},
}

// genericOIDCKeysSet returns the Dex keys that oidcConfig's typed inputs set:
// the keys typed before 0.16.0 always, the promoted ones when their input is set.
func genericOIDCKeysSet(cfg property.Map) map[string]string {
	keys := maps.Clone(genericOIDCTypedKeys)
	for _, f := range oidcPromotedFields {
		if inputSet(cfg, f.input) {
			keys[strings.ToLower(f.key)] = f.input
		}
	}
	return keys
}

// oidcExtraKeys moves the promoted keys of a stored config that stay in extra
// from config to the returned map: a key the prior inputs set through extra,
// under any spelling, and a value its typed field cannot hold exactly, such as
// discovery overrides with a key the typed model lacks.
func oidcExtraKeys(config, priorExtra map[string]any) map[string]any {
	inPriorExtra := map[string]bool{}
	for k := range priorExtra {
		inPriorExtra[strings.ToLower(k)] = true
	}
	extra := map[string]any{}
	for _, f := range oidcPromotedFields {
		var spellings []string
		for k := range config {
			if strings.EqualFold(k, f.key) {
				spellings = append(spellings, k)
			}
		}
		if len(spellings) == 0 {
			continue
		}
		if len(spellings) > 1 || inPriorExtra[strings.ToLower(f.key)] || !typedExactly(f.key, config[spellings[0]]) {
			for _, k := range spellings {
				extra[k] = config[k]
				delete(config, k)
			}
		}
	}
	return extra
}

// typedExactly reports whether oidcConfig's typed field for the Dex key holds
// value so that encoding writes the same JSON under that key.
func typedExactly(key string, value any) bool {
	stored, err := json.Marshal(value)
	if err != nil {
		return false
	}
	var typed OIDCConfig
	if json.Unmarshal(fmt.Appendf(nil, `{%q:%s}`, key, stored), &typed) != nil {
		return false
	}
	encoded, err := json.Marshal(typed) //nolint:gosec // G117: compared in memory, never written anywhere
	if err != nil {
		return false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(encoded, &fields) != nil {
		return false
	}
	got, ok := fields[key]
	return ok && jsonEqual(stored, got)
}

// decodeConnector converts a Dex Connector into ConnectorArgs. priorExtra is
// oidcConfig.extra before a refresh; on import it is nil.
func decodeConnector(con *api.Connector, priorExtra map[string]any) ConnectorArgs {
	args := ConnectorArgs{
		ConnectorId: con.Id,
		Type:        con.Type,
		Name:        con.Name,
	}

	// Try to parse as OIDC config when type == "oidc".
	if con.Type == "oidc" && len(con.Config) > 0 {
		// Map known fields into oidcConfig only when that is lossless: the config must
		// be a JSON object and every field typed before 0.16.0 must have the expected
		// type. Otherwise fall back to rawConfig below, which keeps the stored config
		// verbatim. Keys typed since 0.16.0 that stay in extra are set aside first.
		var base map[string]any
		oidc := &OIDCConfig{}
		var extra map[string]any
		var typed []byte
		if json.Unmarshal(con.Config, &base) == nil && base != nil {
			extra = oidcExtraKeys(base, priorExtra)
			typed, _ = json.Marshal(base) //nolint:errcheck // a map decoded from JSON encodes again
		}
		if typed != nil && json.Unmarshal(typed, oidc) == nil {

			// Convert from Dex format (clientID, redirectURI) to Pulumi format (clientId, redirectUri)
			if clientID, ok := base["clientID"]; ok {
				base["clientId"] = clientID
				delete(base, "clientID")
			}
			if redirectURI, ok := base["redirectURI"]; ok {
				base["redirectUri"] = redirectURI
				delete(base, "redirectURI")
			}
			// Remove known fields from base, whatever remains goes into Extra.
			delete(base, "issuer")
			delete(base, "clientId")
			delete(base, "clientSecret")
			delete(base, "redirectUri")
			delete(base, "scopes")
			delete(base, "insecureSkipEmailVerified")
			delete(base, "insecureIssuer")
			delete(base, "userNameKey")
			delete(base, "claimMapping")
			for k := range base {
				for _, f := range oidcPromotedFields {
					if strings.EqualFold(k, f.key) {
						delete(base, k)
					}
				}
			}

			maps.Copy(base, extra)
			if len(base) > 0 {
				oidc.Extra = base
			}

			args.OIDCConfig = oidc
		} else {
			// Fall back to rawConfig if the config cannot be mapped losslessly.
			rc := string(con.Config)
			args.RawConfig = &rc
		}
	} else if len(con.Config) > 0 {
		rc := string(con.Config)
		args.RawConfig = &rc
	}
	return args
}
