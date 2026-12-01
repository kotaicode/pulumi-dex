package resources

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"time"

	api "github.com/dexidp/dex/api/v2"
	p "github.com/pulumi/pulumi-go-provider"
	"github.com/pulumi/pulumi-go-provider/infer"
	"github.com/pulumi/pulumi/sdk/v3/go/property"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/kotaicode/pulumi-dex/pkg/provider"
)

// ClientArgs defines the inputs for a dex.Client resource.
type ClientArgs struct {
	ClientId     string   `pulumi:"clientId" provider:"replaceOnChanges"`
	Name         string   `pulumi:"name"`
	Secret       *string  `pulumi:"secret,optional" provider:"secret"` //nolint:gosec // G117: Intentionally exported secret field for Pulumi provider
	RedirectUris []string `pulumi:"redirectUris"`
	TrustedPeers []string `pulumi:"trustedPeers,optional"`
	Public       *bool    `pulumi:"public,optional"`
	LogoUrl      *string  `pulumi:"logoUrl,optional"`

	AllowedConnectors []string `pulumi:"allowedConnectors,optional"`

	PostLogoutRedirectUris []string `pulumi:"postLogoutRedirectUris,optional"`
	RefreshTokenLifetime   *string  `pulumi:"refreshTokenLifetime,optional"`
	BackchannelLogoutUri   *string  `pulumi:"backchannelLogoutUri,optional"`
	SsoSharedWith          []string `pulumi:"ssoSharedWith,optional"`
}

// ClientState defines the outputs/state for a dex.Client resource.
type ClientState struct {
	ClientArgs
	CreatedAt *string `pulumi:"createdAt,optional"`
}

// Client represents a Dex OAuth2 client resource.
type Client struct{}

// Annotate provides schema metadata for the Client resource.
func (c *Client) Annotate(a infer.Annotator) {
	a.Describe(c, "Manages an OAuth2 client in Dex. OAuth2 clients are applications that can authenticate users through Dex.")
}

// Annotate provides schema metadata for ClientArgs.
func (c *ClientArgs) Annotate(a infer.Annotator) {
	a.Describe(&c.ClientId, "Unique identifier for the OAuth2 client. This is used as the client_id in OAuth2 flows.")
	a.Describe(&c.Name, "Human-readable name for the OAuth2 client.")
	a.Describe(&c.Secret, "Client secret for the OAuth2 client. If not provided, a secure random secret will be generated automatically.")
	a.Describe(&c.RedirectUris, "List of allowed redirect URIs for OAuth2 authorization flows. Must be valid HTTP/HTTPS URLs.")
	a.Describe(&c.TrustedPeers, "List of trusted peer client IDs that can exchange tokens with this client.")
	a.Describe(&c.Public, "If true, this client is a public client (e.g., mobile app) and does not require a client secret.")
	a.Describe(&c.LogoUrl, "URL to a logo image for the OAuth2 client. Used in consent screens.")
	a.Describe(&c.AllowedConnectors, "IDs of the connectors this client may log users in with (Dex v2.46 or later). "+
		"An empty list allows every connector. Leave it out to keep whatever Dex has; refresh then shows Dex's list as an output. "+
		"Dex's API cannot remove a restriction, so once set the list can be narrowed or changed but not emptied or removed. "+
		"Dex does not check that the connectors exist: pass the connectorId outputs of connector resources.")
	a.Describe(&c.PostLogoutRedirectUris, "URIs that Dex may send the browser to after a logout that this client starts "+
		"(post_logout_redirect_uri, matched exactly; Dex v2.46 or later, with sessions enabled). Absolute http or https URLs. "+
		"Leave it out to keep whatever Dex has; refresh then shows Dex's list as an output. "+
		"Dex's API cannot empty the list, so once set it can be changed but not emptied or removed.")
	a.Describe(&c.RefreshTokenLifetime, "How long this client's refresh tokens live (Dex v2.46 or later): "+
		"\"standalone\" (Dex's default) keeps them until they expire on their own; \"session\" ends them with the browser session "+
		"that issued them, at logout or when the session expires. Tokens from the password grant have no session and are not affected. "+
		"Takes effect only when Dex runs with sessions enabled. Leave it out to keep whatever Dex has; "+
		"to go back to the default, set \"standalone\".")
	a.Describe(&c.BackchannelLogoutUri, "URI to which Dex posts a logout token (OpenID Connect Back-Channel Logout) "+
		"when a browser session that this client takes part in ends through logout (Dex v2.46 or later, with sessions enabled). "+
		"An absolute http or https URL; \"\" removes the URI from Dex. "+
		"Leave it out to keep whatever Dex has; refresh then shows Dex's value as an output.")
	a.Describe(&c.SsoSharedWith, "IDs of the clients that may reuse a browser session in which the user logged in to this client, "+
		"without logging in again (single sign-on; Dex v2.46 or later, with sessions enabled). \"*\" shares with every client "+
		"and must stand alone. Dex does not check that the client IDs exist. "+
		"Leave it out to keep whatever Dex has; refresh then shows Dex's list as an output. Without a list, Dex applies "+
		"its sessions.ssoSharedWithDefault (\"none\" unless set). The list can be changed but not emptied or removed: "+
		"Dex's API cannot store an empty list, so sharing with no one is only possible by leaving the field out "+
		"with ssoSharedWithDefault: none, or for static clients in Dex's config file.")
}

// Annotate provides schema metadata for ClientState.
func (c *ClientState) Annotate(a infer.Annotator) {
	a.Describe(&c.CreatedAt, "Timestamp when the client was created (RFC3339 format).")
}

// WireDependencies marks credential-bearing outputs secret regardless of how the
// input was supplied, so plain literals, refresh and import never store them in plaintext.
func (c *Client) WireDependencies(f infer.FieldSelector, _ *ClientArgs, state *ClientState) {
	f.OutputField(&state.Secret).AlwaysSecret()
}

// Check rejects a change of public on an existing client at preview: Dex's
// UpdateClient cannot apply it. It runs here because only the raw inputs show
// whether the new value is still unknown.
func (c *Client) Check(ctx context.Context, req infer.CheckRequest) (infer.CheckResponse[ClientArgs], error) {
	args, failures, err := infer.DefaultCheck[ClientArgs](ctx, req.NewInputs)
	if err != nil {
		return infer.CheckResponse[ClientArgs]{Failures: failures}, err
	}
	if publicChanged(req.OldInputs, req.NewInputs) {
		failures = append(failures, p.CheckFailure{Property: "public",
			Reason: "Dex cannot change public of an existing client. " + newClientGuidance})
	}
	if dup := duplicateEntries(req.NewInputs, "allowedConnectors"); len(dup) > 0 {
		failures = append(failures, p.CheckFailure{Property: "allowedConnectors",
			Reason: fmt.Sprintf("lists %s more than once; Dex only checks whether a connector is in the list", strings.Join(dup, ", "))})
	}
	failures = append(failures, uriListFailures(req.NewInputs, "postLogoutRedirectUris")...)
	failures = append(failures, ssoSharedWithFailures(req.OldInputs, req.NewInputs)...)
	if v, ok := req.NewInputs.GetOk("refreshTokenLifetime"); ok && v.IsString() && !slices.Contains(refreshTokenLifetimes, v.AsString()) {
		failures = append(failures, p.CheckFailure{Property: "refreshTokenLifetime",
			Reason: fmt.Sprintf("must be %q or %q", refreshTokenLifetimes[0], refreshTokenLifetimes[1])})
	}
	// Only a value the program managed can be removed by the program; without
	// old inputs, as after pulumi import, there is nothing to compare with.
	for _, key := range []string{"allowedConnectors", "postLogoutRedirectUris"} {
		if old, ok := req.OldInputs.GetOk(key); ok && old.IsArray() && old.AsArray().Len() > 0 && cleared(req.NewInputs, key) {
			failures = append(failures, p.CheckFailure{Property: key, Reason: cannotClear(key)})
		}
	}
	if v, ok := req.NewInputs.GetOk("backchannelLogoutUri"); ok && v.IsString() && v.AsString() != "" && !absoluteHTTPURL(v.AsString()) {
		failures = append(failures, p.CheckFailure{Property: "backchannelLogoutUri",
			Reason: "must be an absolute http or https URL, or \"\" to remove the URI from Dex"})
	}
	if v, ok := req.OldInputs.GetOk("backchannelLogoutUri"); ok && v.IsString() && v.AsString() != "" && !inputSet(req.NewInputs, "backchannelLogoutUri") {
		failures = append(failures, p.CheckFailure{Property: "backchannelLogoutUri",
			Reason: "removing backchannelLogoutUri would leave Dex's value as it is; set it to \"\" to remove the URI from Dex"})
	}
	if inputSet(req.OldInputs, "refreshTokenLifetime") && !inputSet(req.NewInputs, "refreshTokenLifetime") {
		failures = append(failures, p.CheckFailure{Property: "refreshTokenLifetime",
			Reason: "removing refreshTokenLifetime would leave Dex's value as it is; " +
				"set it to \"standalone\" to go back to Dex's default"})
	}
	return infer.CheckResponse[ClientArgs]{Inputs: args, Failures: failures}, nil
}

// Create creates a new OAuth2 client in Dex.
func (c *Client) Create(ctx context.Context, req infer.CreateRequest[ClientArgs]) (infer.CreateResponse[ClientState], error) {
	args := req.Inputs
	raw, _ := infer.GetRawRequest[p.CreateRequest](ctx)
	if err := requireClientFeatures(ctx, req.DryRun, "create", args, raw.Properties); err != nil {
		return infer.CreateResponse[ClientState]{}, err
	}

	// In preview/dry-run mode, skip actual Dex API calls and return expected state
	// This check MUST be first, before any other operations or config checks
	if req.DryRun {
		// For preview, we just mirror the inputs into state and do NOT call Dex.
		state := ClientState{
			ClientArgs: args,
		}
		return infer.CreateResponse[ClientState]{
			ID:     args.ClientId,
			Output: state,
		}, nil
	}

	cfg := infer.GetConfig[provider.DexConfig](ctx)
	if cfg.Client == nil {
		return infer.CreateResponse[ClientState]{}, fmt.Errorf("dex client not configured")
	}

	// Generate secret if not provided
	secret := ""
	if args.Secret != nil && *args.Secret != "" {
		secret = *args.Secret
	} else {
		// Generate a secure random secret (32 bytes = 256 bits, base64 encoded)
		secretBytes := make([]byte, 32)
		if _, err := rand.Read(secretBytes); err != nil {
			return infer.CreateResponse[ClientState]{}, provider.WrapError("create", "client", args.ClientId, fmt.Errorf("failed to generate secret: %w", err))
		}
		secret = base64.URLEncoding.EncodeToString(secretBytes)
	}

	// Build the Dex Client message
	client := &api.Client{
		Id:           args.ClientId,
		Secret:       secret,
		RedirectUris: args.RedirectUris,
		TrustedPeers: args.TrustedPeers,
		Name:         args.Name,
		LogoUrl:      provider.PtrOr(args.LogoUrl, ""),

		AllowedConnectors: args.AllowedConnectors,

		PostLogoutRedirectUris: args.PostLogoutRedirectUris,
		RefreshTokenLifetime:   provider.PtrOr(args.RefreshTokenLifetime, ""),
		BackchannelLogoutUri:   provider.PtrOr(args.BackchannelLogoutUri, ""),
		SsoSharedWith:          args.SsoSharedWith,
	}
	if args.Public != nil {
		client.Public = *args.Public
	}

	// Call Dex CreateClient
	createCtx, cancel := context.WithTimeout(ctx, time.Duration(provider.PtrOr(cfg.TimeoutSeconds, 5))*time.Second)
	defer cancel()

	resp, err := cfg.Client.CreateClient(createCtx, &api.CreateClientReq{
		Client: client,
	})
	target := createTarget{kind: "client", token: tokenClient, name: req.Name, id: args.ClientId}
	if err != nil {
		return infer.CreateResponse[ClientState]{}, target.failed(err)
	}
	if resp.GetAlreadyExists() {
		return infer.CreateResponse[ClientState]{}, target.alreadyExists()
	}

	// Build the state
	now := time.Now().Format(time.RFC3339)
	state := ClientState{
		ClientArgs: ClientArgs{
			ClientId:     args.ClientId,
			Name:         args.Name,
			Secret:       &secret,
			RedirectUris: args.RedirectUris,
			TrustedPeers: args.TrustedPeers,
			Public:       args.Public,
			LogoUrl:      args.LogoUrl,

			AllowedConnectors: args.AllowedConnectors,

			PostLogoutRedirectUris: args.PostLogoutRedirectUris,
			RefreshTokenLifetime:   args.RefreshTokenLifetime,
			BackchannelLogoutUri:   args.BackchannelLogoutUri,
			SsoSharedWith:          args.SsoSharedWith,
		},
		CreatedAt: &now,
	}

	return infer.CreateResponse[ClientState]{
		ID:     args.ClientId,
		Output: state,
	}, nil
}

// Read retrieves an existing OAuth2 client from Dex.
func (c *Client) Read(ctx context.Context, req infer.ReadRequest[ClientArgs, ClientState]) (infer.ReadResponse[ClientArgs, ClientState], error) {
	cfg := infer.GetConfig[provider.DexConfig](ctx)
	if cfg.Client == nil {
		return infer.ReadResponse[ClientArgs, ClientState]{}, fmt.Errorf("dex client not configured")
	}

	// Call Dex GetClient
	getCtx, cancel := context.WithTimeout(ctx, time.Duration(provider.PtrOr(cfg.TimeoutSeconds, 5))*time.Second)
	defer cancel()

	resp, err := cfg.Client.GetClient(getCtx, &api.GetClientReq{
		Id: req.ID,
	})
	if err != nil {
		if clientAbsent(ctx, cfg, req.ID, err) {
			// Resource doesn't exist - return empty response to indicate deletion
			return infer.ReadResponse[ClientArgs, ClientState]{}, nil
		}
		return infer.ReadResponse[ClientArgs, ClientState]{}, fmt.Errorf("failed to get Dex client: %w", err)
	}

	if resp.Client == nil {
		return infer.ReadResponse[ClientArgs, ClientState]{}, fmt.Errorf("failed to get Dex client %q: response contained no client", req.ID)
	}

	client := resp.Client

	// Dex cannot distinguish an omitted optional field from its zero value. Report a
	// zero value the way the prior input had it, so refresh alone shows no change;
	// any non-zero remote value is real state and is reported as is.
	public := &client.Public
	if !client.Public && req.Inputs.Public == nil {
		public = nil
	}
	logoUrl := PtrOrString(client.LogoUrl)
	if logoUrl == nil && req.Inputs.LogoUrl != nil && *req.Inputs.LogoUrl == "" {
		logoUrl = req.Inputs.LogoUrl
	}
	refreshed := req.Inputs.ClientId != ""
	raw, _ := infer.GetRawRequest[p.ReadRequest](ctx)
	allowedState, allowedInputs := readListInput(client.AllowedConnectors, req.Inputs.AllowedConnectors,
		listSet(raw.Inputs, "allowedConnectors", req.Inputs.AllowedConnectors), refreshed)
	postLogoutState, postLogoutInputs := readListInput(client.PostLogoutRedirectUris, req.Inputs.PostLogoutRedirectUris,
		listSet(raw.Inputs, "postLogoutRedirectUris", req.Inputs.PostLogoutRedirectUris), refreshed)
	// Dex stores no lifetime as "", which means standalone.
	lifetimeState, lifetimeInputs := readStringInput(client.RefreshTokenLifetime, req.Inputs.RefreshTokenLifetime,
		refreshTokenLifetimes[0], refreshed)
	backchannelState, backchannelInputs := readStringInput(client.BackchannelLogoutUri, req.Inputs.BackchannelLogoutUri, "", refreshed)
	ssoState, ssoInputs := readListInput(client.SsoSharedWith, req.Inputs.SsoSharedWith,
		listSet(raw.Inputs, "ssoSharedWith", req.Inputs.SsoSharedWith), refreshed)

	// Build the state from Dex response
	state := ClientState{
		ClientArgs: ClientArgs{
			ClientId:     client.Id,
			Name:         client.Name,
			Secret:       &client.Secret,
			RedirectUris: client.RedirectUris,
			TrustedPeers: client.TrustedPeers,
			Public:       public,
			LogoUrl:      logoUrl,

			AllowedConnectors: allowedState,

			PostLogoutRedirectUris: postLogoutState,
			RefreshTokenLifetime:   lifetimeState,
			BackchannelLogoutUri:   backchannelState,
			SsoSharedWith:          ssoState,
		},
		// Note: Dex API doesn't expose createdAt, so we keep the existing value if present
		CreatedAt: req.State.CreatedAt,
	}

	// Build inputs from the state (for normalization)
	inputs := ClientArgs{
		ClientId:     state.ClientId,
		Name:         state.Name,
		Secret:       state.Secret,
		RedirectUris: state.RedirectUris,
		TrustedPeers: state.TrustedPeers,
		Public:       state.Public,
		LogoUrl:      state.LogoUrl,

		AllowedConnectors: allowedInputs,

		PostLogoutRedirectUris: postLogoutInputs,
		RefreshTokenLifetime:   lifetimeInputs,
		BackchannelLogoutUri:   backchannelInputs,
		SsoSharedWith:          ssoInputs,
	}
	// A secret that Dex generated is state, not an input: on refresh, report it
	// as an input only if the program set one, or the next preview would
	// propose removing it. An import has no prior inputs and reads it in.
	if refreshed && req.Inputs.Secret == nil {
		inputs.Secret = nil
	}

	return infer.ReadResponse[ClientArgs, ClientState]{
		ID:     client.Id,
		Inputs: inputs,
		State:  state,
	}, nil
}

// Update updates an existing OAuth2 client in Dex.
func (c *Client) Update(ctx context.Context, req infer.UpdateRequest[ClientArgs, ClientState]) (infer.UpdateResponse[ClientState], error) {
	args := req.Inputs
	oldState := req.State

	// Runs before the dry-run return so that preview already shows the error. It
	// needs no config or Dex access.
	raw, _ := infer.GetRawRequest[p.UpdateRequest](ctx)
	manageAllowed := listSet(raw.Inputs, "allowedConnectors", args.AllowedConnectors)
	managePostLogout := listSet(raw.Inputs, "postLogoutRedirectUris", args.PostLogoutRedirectUris)
	manageSSO := listSet(raw.Inputs, "ssoSharedWith", args.SsoSharedWith)
	cleared := clearedClientFields(oldState.ClientArgs, args)
	// An empty list is sent as no list, so Dex would keep a list that refresh
	// reported, even one set outside the program.
	if manageAllowed && len(args.AllowedConnectors) == 0 && len(oldState.AllowedConnectors) > 0 {
		cleared = append(cleared, "allowedConnectors")
	}
	if managePostLogout && len(args.PostLogoutRedirectUris) == 0 && len(oldState.PostLogoutRedirectUris) > 0 {
		cleared = append(cleared, "postLogoutRedirectUris")
	}
	if manageSSO && len(args.SsoSharedWith) == 0 && len(oldState.SsoSharedWith) > 0 {
		cleared = append(cleared, "ssoSharedWith")
	}
	if len(cleared) > 0 {
		return infer.UpdateResponse[ClientState]{}, fmt.Errorf("dex update client %q: %s",
			oldState.ClientId, cannotClear(strings.Join(cleared, ", ")))
	}

	// Also before the dry-run return: Dex's UpdateClient has no secret field, so
	// recording a new secret as applied would leave state and Dex disagreeing
	// without notice. Only the state knows a generated secret, so this check
	// cannot run in Check. An unknown secret decodes as unset and is not judged.
	if secretChanged(oldState, args) {
		return infer.UpdateResponse[ClientState]{}, fmt.Errorf(
			"dex update client %q: Dex cannot change the secret of an existing client. %s",
			oldState.ClientId, newClientGuidance)
	}
	if err := requireClientFeatures(ctx, req.DryRun, "update", args, raw.Inputs); err != nil {
		return infer.UpdateResponse[ClientState]{}, err
	}
	// Without the input, the update leaves Dex's value as it is.
	allowed := args.AllowedConnectors
	if !manageAllowed {
		allowed = oldState.AllowedConnectors
	}
	postLogout := args.PostLogoutRedirectUris
	if !managePostLogout {
		postLogout = oldState.PostLogoutRedirectUris
	}
	lifetime := args.RefreshTokenLifetime
	if lifetime == nil {
		lifetime = oldState.RefreshTokenLifetime
	}
	backchannel := args.BackchannelLogoutUri
	if backchannel == nil {
		backchannel = oldState.BackchannelLogoutUri
	}
	sso := args.SsoSharedWith
	if !manageSSO {
		sso = oldState.SsoSharedWith
	}

	// In preview/dry-run mode, skip actual Dex API calls and return expected state
	// This check MUST come before any config checks or Dex calls
	if req.DryRun {
		state := ClientState{
			ClientArgs: args,
		}
		state.AllowedConnectors = allowed
		state.PostLogoutRedirectUris = postLogout
		state.RefreshTokenLifetime = lifetime
		state.BackchannelLogoutUri = backchannel
		state.SsoSharedWith = sso
		return infer.UpdateResponse[ClientState]{
			Output: state,
		}, nil
	}

	cfg := infer.GetConfig[provider.DexConfig](ctx)
	if cfg.Client == nil {
		return infer.UpdateResponse[ClientState]{}, fmt.Errorf("dex client not configured")
	}

	// Validate that clientId hasn't changed (it's immutable)
	if args.ClientId != oldState.ClientId {
		return infer.UpdateResponse[ClientState]{}, fmt.Errorf("clientId cannot be changed (was %q, got %q)", oldState.ClientId, args.ClientId)
	}

	// Build the update request
	// Note: UpdateClientReq doesn't support Secret or Public changes - these are immutable
	updateReq := &api.UpdateClientReq{
		Id:           args.ClientId,
		Name:         args.Name,
		RedirectUris: args.RedirectUris,
		TrustedPeers: args.TrustedPeers,
		LogoUrl:      provider.PtrOr(args.LogoUrl, ""),

		AllowedConnectors: args.AllowedConnectors,

		PostLogoutRedirectUris: args.PostLogoutRedirectUris,
		RefreshTokenLifetime:   args.RefreshTokenLifetime,
		// Sent when set, so "" removes the URI; Dex applies it by presence.
		BackchannelLogoutUri: args.BackchannelLogoutUri,
		SsoSharedWith:        args.SsoSharedWith,
	}

	// Call Dex UpdateClient
	updateCtx, cancel := context.WithTimeout(ctx, time.Duration(provider.PtrOr(cfg.TimeoutSeconds, 5))*time.Second)
	defer cancel()

	resp, err := cfg.Client.UpdateClient(updateCtx, updateReq)
	if err != nil {
		return infer.UpdateResponse[ClientState]{}, fmt.Errorf("failed to update Dex client: %w", err)
	}
	if resp.GetNotFound() {
		return infer.UpdateResponse[ClientState]{}, provider.NotFoundError("update", "client", args.ClientId)
	}

	// Build the updated state
	// Keep the existing secret since it can't be updated via UpdateClient
	state := ClientState{
		ClientArgs: ClientArgs{
			ClientId:     args.ClientId,
			Name:         args.Name,
			Secret:       oldState.Secret, // Keep existing secret
			RedirectUris: args.RedirectUris,
			TrustedPeers: args.TrustedPeers,
			Public:       args.Public,
			LogoUrl:      args.LogoUrl,

			AllowedConnectors: allowed,

			PostLogoutRedirectUris: postLogout,
			RefreshTokenLifetime:   lifetime,
			BackchannelLogoutUri:   backchannel,
			SsoSharedWith:          sso,
		},
		CreatedAt: oldState.CreatedAt, // Preserve createdAt
	}

	return infer.UpdateResponse[ClientState]{
		Output: state,
	}, nil
}

// Delete deletes an OAuth2 client from Dex.
func (c *Client) Delete(ctx context.Context, req infer.DeleteRequest[ClientState]) (infer.DeleteResponse, error) {
	cfg := infer.GetConfig[provider.DexConfig](ctx)
	if cfg.Client == nil {
		return infer.DeleteResponse{}, fmt.Errorf("dex client not configured")
	}

	// Use the ID from the request, or fall back to the state if available
	deleteID := req.ID
	if deleteID == "" && req.State.ClientId != "" {
		deleteID = req.State.ClientId
	}
	if deleteID == "" {
		return infer.DeleteResponse{}, fmt.Errorf("cannot delete client: no ID provided in request or state (req.ID=%q, req.State.ClientId=%q)", req.ID, req.State.ClientId)
	}

	// Note: Pulumi does not call Delete during preview, so no preview check needed

	// Call Dex DeleteClient
	deleteCtx, cancel := context.WithTimeout(ctx, time.Duration(provider.PtrOr(cfg.TimeoutSeconds, 5))*time.Second)
	defer cancel()

	_, err := cfg.Client.DeleteClient(deleteCtx, &api.DeleteClientReq{
		Id: deleteID,
	})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			// Already deleted, treat as success
			return infer.DeleteResponse{}, nil
		}
		return infer.DeleteResponse{}, fmt.Errorf("failed to delete Dex client %q: %w", deleteID, err)
	}

	// Verify the delete actually happened by checking if the client still exists
	// This helps catch cases where DeleteClient returns success but doesn't actually delete
	// Use ListClients instead of GetClient for more reliable verification
	// Add a small delay to allow Dex to process the delete
	time.Sleep(200 * time.Millisecond)

	listCtx, listCancel := context.WithTimeout(ctx, time.Duration(provider.PtrOr(cfg.TimeoutSeconds, 5))*time.Second)
	defer listCancel()

	listResp, listErr := cfg.Client.ListClients(listCtx, &api.ListClientReq{})
	if listErr != nil {
		// Can't verify, but delete call succeeded - return error to be safe
		// This ensures we don't silently ignore verification failures
		return infer.DeleteResponse{}, fmt.Errorf("delete reported success but verification failed (ListClients error): %w", listErr)
	}

	// Check if the client still exists in the list
	for _, client := range listResp.Clients {
		if client.Id == deleteID {
			// Client still exists - the delete didn't work
			// This is a critical error - the delete call succeeded but the resource still exists
			return infer.DeleteResponse{}, fmt.Errorf("delete reported success but client %q still exists in Dex (found in ListClients response with %d total clients)", deleteID, len(listResp.Clients))
		}
	}

	// Client not found in list - delete was successful
	return infer.DeleteResponse{}, nil
}

// clientAbsent reports whether a failed GetClient proves the client does not exist.
//
// Dex's GetClient returns storage errors unwrapped, so a missing client arrives as
// codes.Unknown ("not found") rather than codes.NotFound (Dex v2.46.1,
// server/apiserver/clients.go). Rather than matching on the message, an Unknown
// error is confirmed against a successful ListClients. Any other status, or a
// failed list, is not proof of absence.
func clientAbsent(ctx context.Context, cfg provider.DexConfig, id string, getErr error) bool {
	code := status.Code(getErr)
	if code == codes.NotFound {
		return true
	}
	if code != codes.Unknown {
		return false
	}

	listCtx, cancel := context.WithTimeout(ctx, time.Duration(provider.PtrOr(cfg.TimeoutSeconds, 5))*time.Second)
	defer cancel()

	listResp, err := cfg.Client.ListClients(listCtx, &api.ListClientReq{})
	if err != nil {
		return false
	}
	for _, client := range listResp.GetClients() {
		if client.GetId() == id {
			return false
		}
	}
	return true
}

// clearedClientFields lists the fields that would change from a value to empty.
// Dex's UpdateClient applies name and logoUrl only when non-empty, and
// redirectUris and trustedPeers only when non-empty (an empty list arrives as nil
// on the wire), so these removals never take effect (Dex v2.46.1,
// server/apiserver/clients.go). allowedConnectors and postLogoutRedirectUris
// behave the same; Update and Check judge them, because an omitted list is not
// a removal.
func clearedClientFields(old, desired ClientArgs) []string {
	var cleared []string
	if old.Name != "" && desired.Name == "" {
		cleared = append(cleared, "name")
	}
	if provider.PtrOr(old.LogoUrl, "") != "" && provider.PtrOr(desired.LogoUrl, "") == "" {
		cleared = append(cleared, "logoUrl")
	}
	if len(old.RedirectUris) > 0 && len(desired.RedirectUris) == 0 {
		cleared = append(cleared, "redirectUris")
	}
	if len(old.TrustedPeers) > 0 && len(desired.TrustedPeers) == 0 {
		cleared = append(cleared, "trustedPeers")
	}
	return cleared
}

// cannotClear explains why fields that Dex's UpdateClient ignores when empty
// cannot be cleared.
func cannotClear(fields string) string {
	return "cannot clear " + fields + ": Dex's UpdateClient API ignores empty values, " +
		"so Dex would keep the previous value while Pulumi records it as removed. " +
		"Keep a non-empty value, or delete the client and create it again to remove it " +
		"(this generates a new secret unless `secret` is set)"
}

// requireClientFeatures refuses client fields from Dex v2.46 on a Dex that
// would drop them. In a preview whose provider configuration is not known yet,
// the check waits for the create or update itself.
func requireClientFeatures(ctx context.Context, dryRun bool, op string, args ClientArgs, rawInputs property.Map) error {
	var needed []provider.Feature
	if listSet(rawInputs, "allowedConnectors", args.AllowedConnectors) {
		needed = append(needed, provider.ClientAllowedConnectors)
	}
	if listSet(rawInputs, "postLogoutRedirectUris", args.PostLogoutRedirectUris) {
		needed = append(needed, provider.ClientPostLogoutRedirectUris)
	}
	if args.RefreshTokenLifetime != nil || inputSet(rawInputs, "refreshTokenLifetime") {
		needed = append(needed, provider.ClientRefreshTokenLifetime)
	}
	if args.BackchannelLogoutUri != nil || inputSet(rawInputs, "backchannelLogoutUri") {
		needed = append(needed, provider.ClientBackchannelLogoutUri)
	}
	if listSet(rawInputs, "ssoSharedWith", args.SsoSharedWith) {
		needed = append(needed, provider.ClientSsoSharedWith)
	}
	if len(needed) == 0 {
		return nil
	}
	cfg := infer.GetConfig[provider.DexConfig](ctx)
	if dryRun && cfg.Server == nil {
		return nil
	}
	for _, f := range needed {
		if err := cfg.Require(f); err != nil {
			return provider.WrapError(op, "client", args.ClientId, err)
		}
	}
	return nil
}

// ssoSharedWithFailures checks ssoSharedWith: a non-empty list without
// duplicates in which "*" stands alone. An empty list is refused even on a new
// client, because Dex receives it as no list and applies its server-wide
// default, which may share with every client; so is removing a managed list.
func ssoSharedWithFailures(oldInputs, newInputs property.Map) []p.CheckFailure {
	const noOne = "Dex's API cannot store an empty list: it receives one as no list and applies sessions.ssoSharedWithDefault. " +
		"To share with no one, leave the field out on a Dex whose ssoSharedWithDefault is \"none\" (Dex's default), " +
		"or define the client statically in Dex's config file"
	var failures []p.CheckFailure
	fail := func(reason string) {
		failures = append(failures, p.CheckFailure{Property: "ssoSharedWith", Reason: reason})
	}
	if old, ok := oldInputs.GetOk("ssoSharedWith"); ok && old.IsArray() && old.AsArray().Len() > 0 && !inputSet(newInputs, "ssoSharedWith") {
		fail(cannotClear("ssoSharedWith") + ". " + noOne)
	}
	v, ok := newInputs.GetOk("ssoSharedWith")
	if !ok || !v.IsArray() {
		return failures
	}
	if v.AsArray().Len() == 0 {
		fail("cannot be empty. " + noOne)
	}
	if dup := duplicateEntries(newInputs, "ssoSharedWith"); len(dup) > 0 {
		fail(fmt.Sprintf("lists %s more than once", strings.Join(dup, ", ")))
	}
	if v.AsArray().Len() > 1 {
		for _, e := range v.AsArray().All() {
			if e.IsString() && e.AsString() == "*" {
				fail("\"*\" shares with every client and must be the only entry")
				break
			}
		}
	}
	return failures
}

// refreshTokenLifetimes are the values Dex accepts for a client's refresh
// token lifetime, the default first. Dex also accepts "", its stored form of
// the default.
var refreshTokenLifetimes = []string{"standalone", "session"}

// newClientGuidance is how to get a different secret or public flag, which
// Dex's UpdateClient cannot change.
const newClientGuidance = "To rotate the secret or change public, create a client with a new client ID, " +
	"move its users to the new client, then remove the old one"

// secretChanged reports whether the program sets a secret that differs from
// the client's current one. An omitted, generated secret never counts.
func secretChanged(old ClientState, desired ClientArgs) bool {
	s := provider.PtrOr(desired.Secret, "")
	return s != "" && s != provider.PtrOr(old.Secret, "")
}

// publicChanged reports whether the program changes the effective public flag
// of an existing client; omitted and false both mean confidential. Unknown
// values are not judged.
func publicChanged(oldInputs, newInputs property.Map) bool {
	if oldInputs.Len() == 0 {
		return false // a new client
	}
	effective := func(m property.Map) (public, known bool) {
		v, ok := m.GetOk("public")
		switch {
		case !ok || v.IsNull():
			return false, true
		case v.IsBool():
			return v.AsBool(), true
		default:
			return false, false
		}
	}
	oldPublic, oldKnown := effective(oldInputs)
	newPublic, newKnown := effective(newInputs)
	return oldKnown && newKnown && oldPublic != newPublic
}

// PtrOrString returns the value pointed to by p, or nil if p is empty or nil.
func PtrOrString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
