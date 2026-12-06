# Pulumi Provider for Dex

A Pulumi provider for managing Dex (https://dexidp.io/) resources via the Dex gRPC Admin API. This provider allows you to manage Dex OAuth2 clients and connectors (IdPs) as infrastructure-as-code.

## Features

- **OAuth2 Client Management**: Create, update, and delete Dex OAuth2 clients
- **Generic Connector Support**: Manage any Dex connector type (OIDC, LDAP, SAML, etc.)
- **OIDC Connector Support**: First-class support for OIDC connectors with typed configuration
- **Azure/Entra ID Integration**: 
  - `AzureOidcConnector` - Uses generic OIDC connector (type: `oidc`)
  - `AzureMicrosoftConnector` - Uses Dex's Microsoft-specific connector (type: `microsoft`)
- **AWS Cognito Integration**: `CognitoOidcConnector` for managing Cognito user pools as IdPs
- **GitLab Integration**: `GitLabConnector` for GitLab.com and self-hosted GitLab instances
- **GitHub Integration**: `GitHubConnector` for GitHub.com and GitHub Enterprise
- **Google Integration**: `GoogleConnector` for Google Workspace and Google accounts
- **Password login**: `LocalConnector` adds a login with passwords stored in Dex
- **LDAP Integration**: `LdapConnector` for OpenLDAP, Active Directory and other LDAP directories
- **Access restrictions, sessions and logout** (Dex v2.46): which connectors and grant types a client may use, refresh tokens that end with the browser session, logout redirects, back-channel logout and single sign-on between clients

## Installation

### Prerequisites

- [Pulumi CLI](https://www.pulumi.com/docs/get-started/install/) 3.89.0 or later (see [Dex Compatibility](#dex-compatibility))
- Go 1.24+ (for building the provider)
- Access to a Dex instance with gRPC API enabled

### Building the Provider

```bash
# Clone the repository
git clone https://github.com/kotaicode/pulumi-dex.git
cd pulumi-dex

# Build the provider binary and install it as a local plugin
make install
```

### Generating Language SDKs

After building the provider, generate SDKs for your preferred language:

```bash
# Generate TypeScript SDK
pulumi package gen-sdk bin/pulumi-resource-dex --language typescript --out sdk/typescript

# Generate Go SDK
pulumi package gen-sdk bin/pulumi-resource-dex --language go --out sdk/go

# Generate Python SDK (optional)
pulumi package gen-sdk bin/pulumi-resource-dex --language python --out sdk/python
```

## Configuration

The provider requires configuration to connect to your Dex gRPC API:

```typescript
import * as dex from "@kotaicode/pulumi-dex";
import * as fs from "fs";

// TLS is the default. caCert is needed when Dex's certificate comes from a
// private CA; clientCert and clientKey when Dex requires client certificates (mTLS).
const provider = new dex.Provider("dex", {
    host: "dex.internal:5557", // Dex gRPC host:port
    caCert: fs.readFileSync("certs/ca.crt", "utf-8"),
    clientCert: fs.readFileSync("certs/client.crt", "utf-8"),
    clientKey: fs.readFileSync("certs/client.key", "utf-8"),
});

// A local Dex whose gRPC API has no TLS, such as the docker-compose setup in this repository:
const localProvider = new dex.Provider("dex-local", {
    host: "localhost:5557",
    plaintext: true,
});
```

### Connection Security

| Configuration | Connection |
| --- | --- |
| no TLS options | TLS 1.2 or later; Dex's certificate and host name are verified against the system's root CAs |
| `caCert` | TLS; only this CA is trusted, instead of the system's root CAs |
| `clientCert` and `clientKey` | TLS with a client certificate (mTLS); one without the other is an error |
| `insecureSkipVerify: true` | TLS without certificate verification (development only); still encrypted |
| `plaintext: true` | unencrypted; only for a Dex without TLS on a trusted network, such as localhost or inside a cluster |

`plaintext: true` cannot be combined with `caCert`, `clientCert`, `clientKey` or `insecureSkipVerify`. The provider never falls back from TLS to plaintext. If it reaches a Dex without TLS, the error names `plaintext: true` as the fix.

The provider reads no environment variables. To take connection settings from the environment, read them in your program (for example `process.env.DEX_HOST`) or use Pulumi config (`pulumi config set dex:host ...`, `pulumi config set --secret dex:caCert -- "$(cat ca.crt)"`).

## Dex Compatibility

| Provider | Dex servers | Tested in CI against |
| --- | --- | --- |
| 0.16.x | v2.45.x, v2.46.x | v2.45.1, v2.46.1 (release images, pinned by digest); LDAP logins against OpenLDAP, including access restrictions on v2.46.1; browser logins and logout against a second v2.46.1 with sessions; OIDC logins through a v2.46.1 acting as upstream provider, with and without TLS; the authorization requests of GitLab, Google and Microsoft connectors |
| 0.15.x | v2.45.x, v2.46.x | v2.45.1, v2.46.1 (release images, pinned by digest); LDAP logins against OpenLDAP, including access restrictions on v2.46.1, and browser logins and logout against a second v2.46.1 with sessions |
| 0.14.x | v2.45.x, v2.46.x | v2.45.1, v2.46.1 (release images, pinned by digest); LDAP logins against OpenLDAP, including access restrictions on v2.46.1 |
| 0.13.x | v2.45.x, v2.46.x | v2.45.1, v2.46.1 (release images, pinned by digest); LDAP logins against OpenLDAP |
| 0.12.x | v2.45.x, v2.46.x | v2.45.1, v2.46.1 (release images, pinned by digest) |

Every resource, including `LdapConnector`, works on both lines unless noted here: `LocalUser.groups` needs Dex v2.46 (Dex v2.45 would drop the groups silently, so the provider refuses them there), and so does `LdapConnector` with more than one `userSearch.usernameAttributes` entry (Dex v2.45 would store the list and then fail every login). `Client.allowedConnectors` and `grantTypes` on connectors need Dex v2.46 too; see [Restricting Access](#restricting-access). So do the client's session and logout settings (`refreshTokenLifetime`, `postLogoutRedirectUris`, `backchannelLogoutUri`, `ssoSharedWith`), which also need sessions turned on in Dex; see [Sessions and Logout](#sessions-and-logout). On the generic `Connector`, `oidcConfig.providerDiscoveryOverrides.userInfoUrl` and `endSessionUrl` need Dex v2.46 as well; see [`dex.Connector`](#dexconnector). So do `GitLabConnector.inheritedGroups: true` and, on `AzureMicrosoftConnector`, `clientAssertion`, `batchGroupLookups: true` and `preferredUsernameField`. When it connects, the provider asks Dex for its version (Dex v2.45 reports API version 3, v2.46 API version 4). A feature that needs a newer Dex is refused with a message naming the required version; if the version cannot be determined, such features are refused too, with the underlying error. For a Dex outside the supported lines, the provider prints a warning, and existing resources keep working. CI runs a lifecycle suite (create, refresh, preview without changes, update, delete) against a real Dex of each line; to run it locally against your own Dex, see `provider/pkg/provider/resources/live_dex_test.go`.

The provider needs **Pulumi CLI 3.89.0 or later**. A preview compares the program with the inputs the provider last applied, not with the outputs read from Dex. The Pulumi engine sends those old inputs to Diff and Update since 3.74.0 ([pulumi/pulumi#13139](https://github.com/pulumi/pulumi/pull/13139)) and to Delete since 3.89.0 ([pulumi/pulumi#14051](https://github.com/pulumi/pulumi/pull/14051)); the provider framework uses them only when the engine announces both. With an older CLI, it compares with the outputs instead, so every output without a matching input shows up as a change in every preview: a client secret that Dex generated, and an access restriction or session setting set directly in Dex while the program leaves the field out. Tested with Pulumi CLI 3.278.0.

The provider talks to Dex through its gRPC API, using Dex's official Go bindings `github.com/dexidp/dex/api/v2`. Dex has not tagged these bindings since v2.4.0 (August 2025), although Dex v2.46.0 changed the API, so the provider pins them at the commit of the Dex v2.46.1 release (`75eb19238e10`, Go module version `v2.4.1-0.20261021142137-75eb19238e10`). When Dex publishes a tag (`api/v2.5.0` or later), the provider moves to it; Dependabot proposes that update.

## Usage Examples

### Managing an OAuth2 Client

```typescript
import * as dex from "@kotaicode/pulumi-dex";

const webClient = new dex.Client("webClient", {
    clientId: "my-web-app",
    name: "My Web App",
    redirectUris: ["https://app.example.com/callback"],
    // secret is optional - will be auto-generated if omitted
}, { provider });

export const clientSecret = webClient.secret; // Pulumi secret
```

### Azure/Entra ID Connector (Generic OIDC)

```typescript
const azureConnector = new dex.AzureOidcConnector("azure-tenant-a", {
    connectorId: "azure-tenant-a",
    name: "Azure AD (Tenant A)",
    tenantId: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
    clientId: "your-azure-app-client-id",
    clientSecret: "your-azure-app-client-secret", // Pulumi secret
    redirectUri: "https://dex.example.com/callback",
    scopes: ["openid", "profile", "email", "offline_access"],
    userNameSource: "preferred_username", // or "upn" or "email"
}, { provider });
```

### Azure/Entra ID Connector (Microsoft-Specific)

```typescript
const azureMsConnector = new dex.AzureMicrosoftConnector("azure-ms", {
    connectorId: "azure-ms",
    name: "Azure AD (Microsoft Connector)",
    // "common", "organizations", "consumers", a tenant ID or a domain such as "contoso.onmicrosoft.com"
    tenant: "contoso.onmicrosoft.com",
    clientId: "your-azure-app-client-id",
    clientSecret: "your-azure-app-client-secret",
    redirectUri: "https://dex.example.com/callback",
    // Optional: only members of these groups may log in. Requires a specific tenant
    // (ID or domain); Dex ignores the list for "common", "organizations" and "consumers".
    allowedGroups: ["dex-admins", "dex-users"],
}, { provider });
```

`allowedGroups` replaces the removed `groups` string, which Dex could not read: a connector with it failed to initialize, so nobody could log in through it.

Instead of `clientSecret`, Dex v2.46 can authenticate with a client assertion: set `clientAssertion` to the path of a file on the Dex host that holds a signed JWT, such as the projected service account token of Azure workload identity. Dex reads the file at every login. Set exactly one of `clientSecret` and `clientAssertion`; preview fails otherwise. The resource also takes `onlySecurityGroups`, `groupNameFormat` (`name`, Dex's default, or `id`; it also decides how `allowedGroups` is matched), `useGroupsAsWhitelist`, `emailToLowercase`, `batchGroupLookups`, `apiUrl` and `graphUrl` (for national clouds), `promptType`, `domainHint`, `scopes` and `preferredUsernameField` (`name`, `email`, `mailNickname` or `onPremisesSamAccountName`). `clientAssertion`, `batchGroupLookups: true` and `preferredUsernameField` need Dex v2.46; on Dex v2.45, which ignores them, the provider refuses them.

### AWS Cognito Connector

```typescript
const cognitoConnector = new dex.CognitoOidcConnector("cognito-eu", {
    connectorId: "cognito-eu",
    name: "Cognito (EU)",
    region: "eu-central-1",
    userPoolId: "eu-central-1_XXXXXXX",
    clientId: "your-cognito-app-client-id",
    clientSecret: "your-cognito-app-client-secret",
    redirectUri: "https://dex.example.com/callback",
    userNameSource: "email", // or "sub"
}, { provider });
```

### GitLab Connector

```typescript
const gitlabConnector = new dex.GitLabConnector("gitlab", {
    connectorId: "gitlab",
    name: "GitLab",
    clientId: "your-gitlab-client-id",
    clientSecret: "your-gitlab-client-secret",
    redirectUri: "https://dex.example.com/callback",
    baseURL: "https://gitlab.com", // Optional, defaults to https://gitlab.com
    groups: ["my-group"], // Optional: groups whitelist
    useLoginAsID: false, // Optional: use username as ID instead of internal ID
    getGroupsPermission: false, // Optional: include group permissions in groups claim
    // inheritedGroups: true, // Optional, Dex v2.46+: include groups inherited from parent groups
    // rootCaPem: fs.readFileSync("gitlab-ca.pem", "utf8"), // Optional: CA for a self-hosted instance
}, { provider });
```

`inheritedGroups` makes Dex read group names from GitLab's `/api/v4/groups`, so groups the user belongs to through a parent group count too. Dex then also requests GitLab's `read_api` scope when it asks for groups, so the GitLab application must allow `read_api`. It needs Dex v2.46; on Dex v2.45, which ignores it, the provider refuses `inheritedGroups: true`. `rootCaPem` is PEM text that the provider sends base64-encoded as Dex's `rootCAData`; Dex trusts it in addition to the system roots, and preview fails if it holds no certificate.

### GitHub Connector

```typescript
const githubConnector = new dex.GitHubConnector("github", {
    connectorId: "github",
    name: "GitHub",
    clientId: "your-github-client-id",
    clientSecret: "your-github-client-secret",
    redirectUri: "https://dex.example.com/callback",
    orgs: [
        { name: "my-organization" },
        { 
            name: "my-organization-with-teams",
            teams: ["red-team", "blue-team"]
        }
    ],
    teamNameField: "slug", // Optional: "name", "slug", or "both" - default: "slug"
    useLoginAsID: false, // Optional: use username as ID
    // For GitHub Enterprise:
    // hostName: "git.example.com",
    // rootCA: "/etc/dex/ca.crt",
}, { provider });
```

### Google Connector

```typescript
const googleConnector = new dex.GoogleConnector("google", {
    connectorId: "google",
    name: "Google",
    clientId: "your-google-client-id",
    clientSecret: "your-google-client-secret",
    redirectUri: "https://dex.example.com/callback",
    promptType: "consent", // Optional: default is "consent"
    hostedDomains: ["example.com"], // Optional: domain whitelist for G Suite
    groups: ["admins@example.com"], // Optional: group whitelist for G Suite
    // For group fetching:
    // serviceAccountFilePath: "/path/to/googleAuth.json",
    // domainToAdminEmail: {
    //     "*": "super-user@example.com",
    //     "my-domain.com": "super-user@my-domain.com"
    // },
    // fetchTransitiveGroupMembership: true, // Optional: include groups of groups
    // scopes: ["profile", "email", "groups"], // Optional: requested after "openid"
}, { provider });
```

`scopes` replaces Dex's default `profile` and `email`; Dex always requests `openid` first. With `groups` among them, Dex reads the user's groups through the directory service, which needs `serviceAccountFilePath` and `domainToAdminEmail`. `fetchTransitiveGroupMembership` also adds groups the user belongs to through other groups.

### Password Login (LocalConnector)

```typescript
// Adds a login with the passwords stored in Dex's password database.
// Remove the resource to turn this password login off.
const passwordLogin = new dex.LocalConnector("passwords", {
    connectorId: "passwords", // "local" is Dex's built-in password login when enablePasswordDB is true
    name: "Email and password",
}, { provider });
```

### Password Users (LocalUser)

```typescript
// A user in Dex's password database. Dex needs a password login for it:
// enablePasswordDB in its configuration, or a LocalConnector.
const alice = new dex.LocalUser("alice", {
    email: "alice@example.com",       // identifies the user; cannot change
    userId: "8f3e6d1c-alice",          // subject of the user's tokens; cannot change
    username: "Alice",
    passwordHash: pulumi.secret(process.env.ALICE_PASSWORD_HASH!), // bcrypt, never the password
    groups: ["dex-users"],             // needs Dex v2.46 or later
}, { provider });
```

Create the bcrypt hash outside Pulumi, so the password itself never reaches the program or the state, for example with `htpasswd -nBC 12 "" | tr -d ':\n'` (prompts for the password) or `python3 -c 'import bcrypt, getpass; print(bcrypt.hashpw(getpass.getpass().encode(), bcrypt.gensalt(12)).decode())'`. Dex accepts `$2a$`, `$2b$` and `$2y$` hashes with cost 10 to 16.

- Dex does not return the hash, so the provider keeps the last one you supplied; a password changed directly in Dex is not detected. A new `passwordHash` changes the password.
- Dex cannot change a user's `email` or `userId`, remove its `username`, or remove all its `groups`; such changes fail in preview. To change the email or userId, add a new `LocalUser` and remove the old one.
- `pulumi import dex:resources:LocalUser <name> <email>` imports a user without its password hash. The program can omit `passwordHash` afterwards; updates then leave the password unchanged.
- Deleting a `LocalUser` removes only its password record. Sessions and tokens that Dex already issued stay valid until they expire.

### LDAP Connector (OpenLDAP)

```typescript
import * as fs from "fs";

const config = new pulumi.Config();

// Users under ou=people, groupOfNames groups under ou=groups. Dex checks this
// configuration only when someone logs in: test a login after every change.
const ldap = new dex.LdapConnector("ldap", {
    connectorId: "ldap",
    name: "OpenLDAP",
    host: "ldap.example.com:636",                     // LDAPS; for StartTLS: "ldap.example.com:389" and startTls: true
    rootCaPem: fs.readFileSync("ldap-ca.pem", "utf8"), // CA that signed the LDAP server's certificate
    bindDn: "cn=dex,ou=services,dc=example,dc=org",   // leave out bindDn and bindPassword to search anonymously
    bindPassword: config.requireSecret("ldapBindPassword"),
    userSearch: {
        baseDn: "ou=people,dc=example,dc=org",
        filter: "(objectClass=inetOrgPerson)",
        usernameAttributes: ["uid"],                  // several attributes need Dex v2.46
        idAttr: "uid",                                // the user ID in Dex: changing it changes every user's identity
        emailAttr: "mail",
        nameAttr: "cn",
    },
    groupSearch: {
        baseDn: "ou=groups,dc=example,dc=org",
        filter: "(objectClass=groupOfNames)",
        // recursionGroupAttr adds groups that contain the user's groups, at any depth
        userMatchers: [{ userAttr: "DN", groupAttr: "member", recursionGroupAttr: "member" }],
        nameAttr: "cn",
    },
}, { provider });
```

CI tests this kind of configuration with real logins through Dex's password grant against OpenLDAP, on Dex v2.45 and v2.46: LDAPS and StartTLS, anonymous and bound search, group claims including nested groups, and refused logins (wrong password, a user outside the filter, a username that matches two entries, a CA that did not sign the server certificate, StartTLS against a server without it).

### LDAP Connector (Active Directory, untested)

This example follows Dex's documentation for Active Directory; the provider's tests do not cover Active Directory.

```typescript
const activeDirectory = new dex.LdapConnector("active-directory", {
    connectorId: "ad",
    name: "Active Directory",
    host: "dc1.corp.example.com:636",
    rootCaPem: fs.readFileSync("corp-ca.pem", "utf8"),
    bindDn: "CN=dex,CN=Users,DC=corp,DC=example,DC=com",
    bindPassword: config.requireSecret("adBindPassword"),
    usernamePrompt: "Email address",
    userSearch: {
        baseDn: "CN=Users,DC=corp,DC=example,DC=com",
        filter: "(objectClass=person)",
        usernameAttributes: ["userPrincipalName"],
        idAttr: "DN",
        emailAttr: "userPrincipalName",
        nameAttr: "cn",
    },
    groupSearch: {
        baseDn: "CN=Users,DC=corp,DC=example,DC=com",
        filter: "(objectClass=group)",
        userMatchers: [{ userAttr: "DN", groupAttr: "member" }],
        nameAttr: "cn",
    },
}, { provider });
```

### Generic Connector (OIDC)

```typescript
const genericOidcConnector = new dex.Connector("keycloak", {
    connectorId: "keycloak",
    type: "oidc",
    name: "Keycloak",
    oidcConfig: {
        issuer: "https://keycloak.example.com/realms/main",
        clientId: "dex",
        clientSecret: "your-secret",
        redirectUri: "https://dex.example.com/callback",
        scopes: ["openid", "email", "profile", "groups"],
        // Optional: trust a private CA (inline PEM), take groups from the token,
        // and admit only members of these groups.
        rootCas: [fs.readFileSync("keycloak-ca.pem", "utf8")],
        insecureEnableGroups: true,
        allowedGroups: ["dex-admins", "dex-users"],
        claimMapping: { preferredUsernameKey: "preferred_username" },
    },
}, { provider });
```

See [`dex.Connector`](#dexconnector) for every OIDC setting, grouped by what it does.

### Generic Connector (Raw JSON)

```typescript
const githubConnector = new dex.Connector("github", {
    connectorId: "github",
    type: "github",
    name: "GitHub",
    rawConfig: JSON.stringify({
        clientID: "your-github-client-id",
        clientSecret: "your-github-client-secret",
        redirectURI: "https://dex.example.com/callback",
        orgs: ["kotaicode"],
    }),
}, { provider });
```

## Restricting Access

Dex v2.46 can restrict which connectors a client may use and which grant types a connector may be used for. Three settings decide whether a login works, and each one is checked separately:

1. **Dex's server-wide `oauth2.grantTypes`** (in Dex's configuration file, not managed by this provider) decides which grant types exist at all. Allowing a grant type on a connector does not enable it.
2. **`grantTypes` on a connector** decides which of those grant types may use the connector. Every connector resource has it: `Connector`, the typed connectors, `LdapConnector` and `LocalConnector`.
3. **`allowedConnectors` on a client** decides which connectors the client may use.

Dex enforces both lists on every token request, including refresh, in the authorization flow, and on the login page, which lists only the connectors a client may use and that allow the requested grant type. A token request that the lists exclude fails with "Connector not allowed for this client." or "Requested connector does not support this grant type." A connector that does not allow `refresh_token` gets no refresh tokens, even when `offline_access` is requested.

```typescript
const ldap = new dex.LdapConnector("ldap", {
    // ... as in the LDAP example above
    grantTypes: ["authorization_code", "refresh_token"], // no password grant through this connector
}, { provider });

const portal = new dex.Client("portal", {
    clientId: "portal",
    name: "Portal",
    redirectUris: ["https://portal.example.com/callback"],
    allowedConnectors: [ldap.connectorId], // an output: Pulumi creates the connector first
}, { provider });
```

What each form of the input does:

| In the program | `grantTypes` (connector) | `allowedConnectors` (client) |
| --- | --- | --- |
| Left out | Pulumi leaves whatever Dex has. A restriction set outside Pulumi stays; refresh shows it as an output, import adopts it into the inputs. | Same. |
| A list | Dex allows only these. Changing the list changes Dex. | Same; the list can be narrowed or changed. |
| `[]` | Removes the restriction: every grant type is allowed. The preview shows the change. | Allowed only while there is no restriction. Over an existing one, preview fails: Dex's API cannot remove it. |
| Removed after it was set | Preview fails, so that the restriction is not left behind unmanaged. Set `[]` to remove it, or keep the list. | Preview fails: Dex's API cannot remove a restriction. To lift it, delete the client and create it again (this generates a new secret unless `secret` is set). |

Lists are sets: Dex only checks whether an entry is in the list, so a different order is no change, and duplicates fail at preview. Connector `grantTypes` accepts exactly the values Dex accepts: `authorization_code`, `refresh_token`, `implicit`, `password`, `urn:ietf:params:oauth:grant-type:device_code` and `urn:ietf:params:oauth:grant-type:token-exchange`; preview rejects others.

Dex does not check that the IDs in `allowedConnectors` exist, and a typo silently locks the client out of that connector. Pass the `connectorId` outputs of connector resources instead of strings: Pulumi then creates the connectors before the client, and an ID cannot drift from the connector it names. Connectors defined in Dex's configuration file have no resource; name them by their ID, for example `local` for the built-in password login. Like Dex, the provider does not check that a named connector exists.

CI logs in through Dex v2.46.1 to prove both restrictions: with the password grant and refresh for both, and through the authorization endpoint and the login page for `allowedConnectors`. The device-code and token-exchange grants go through the same Dex check but are not tested in CI.

| Setting | Dex v2.45 | Dex v2.46 |
| --- | --- | --- |
| `Client.allowedConnectors`, `getClient` result | Refused at preview; `getClient` returns none | Supported |
| `grantTypes` on connectors, `getConnector` result | Refused at preview; `getConnector` returns none | Supported |

Dex v2.45 does not know these settings and would accept and drop them without an error, so the provider refuses them there before writing anything. Programs that leave them out work on both lines as before.

## Sessions and Logout

Dex v2.46 can keep a browser session after a login and end it through logout. Four client settings use it:

- **`refreshTokenLifetime`**: `"session"` ends the client's refresh tokens with the browser session that issued them; `"standalone"`, Dex's default, keeps them until they expire on their own. Tokens from the password grant have no browser session and are not affected.
- **`postLogoutRedirectUris`**: where Dex may send the browser after a logout the client starts (`/logout` with `post_logout_redirect_uri` and `id_token_hint`). Dex compares the URI exactly and refuses any other with "Unregistered post_logout_redirect_uri."
- **`backchannelLogoutUri`**: where Dex posts a logout token (OpenID Connect Back-Channel Logout, form field `logout_token`, `aud` is the client ID) when a browser session the client takes part in ends through logout.
- **`ssoSharedWith`**: the clients that may reuse a browser session in which the user logged in to this client: their login completes without the login form. `"*"` means every client. Sharing goes one way and only from a direct login, so A sharing with B and B with C does not let A's login reach C.

**These settings only do something when Dex runs with sessions**: the feature flag `DEX_SESSIONS_ENABLED=true` in Dex's environment and a `sessions` block in its configuration. Without sessions, Dex stores the settings but has no `/logout` endpoint, sends no logout tokens, never shares a login, and never binds a refresh token to a session. The provider cannot tell whether sessions are on (Dex's API does not report it), so it neither warns nor refuses; check your Dex configuration.

```yaml
# Dex configuration (environment: DEX_SESSIONS_ENABLED=true)
sessions:
  ssoSharedWithDefault: none   # Dex's default; "all" shares every client's sessions with every client
```

```typescript
const portal = new dex.Client("portal", {
    clientId: "portal",
    name: "Portal",
    redirectUris: ["https://portal.example.com/callback"],
    refreshTokenLifetime: "session",
    postLogoutRedirectUris: ["https://portal.example.com/signed-out"],
    backchannelLogoutUri: "https://portal.example.com/backchannel-logout",
    ssoSharedWith: [wiki.clientId], // an output: Pulumi creates the other client first
}, { provider });
```

Use `refreshTokenLifetime: "session"` for clients that users only reach through a browser, so that logging out also ends their refresh tokens. Keep `"standalone"` for command-line clients such as kubectl, which use refresh tokens long after the browser login and would otherwise have to log in again after every logout or session expiry.

What each form of the input does (the same rule as for `allowedConnectors`: a setting the program leaves out is not managed):

| In the program | `refreshTokenLifetime` | `postLogoutRedirectUris` | `backchannelLogoutUri` | `ssoSharedWith` |
| --- | --- | --- | --- | --- |
| Left out | Pulumi leaves whatever Dex has. A value set outside Pulumi stays; refresh shows it as an output, import adopts it into the inputs. | Same. | Same. | Same; without a list, Dex applies `sessions.ssoSharedWithDefault`. |
| A value | `"standalone"` or `"session"`; preview rejects others. | A list of absolute http or https URLs. | An absolute http or https URL. | A list of client IDs, or `["*"]` alone. |
| Empty | `""` is rejected; set `"standalone"` for the default. | `[]` is allowed only while Dex has no list; over one, preview fails. | `""` removes the URI from Dex. The preview shows it as removing the old value. | `[]` is always rejected, see below. |
| Removed after it was set | Preview fails: set `"standalone"` to go back to the default, or keep the value. | Preview fails: Dex's API cannot empty the list. To remove it, delete the client and create it again (this generates a new secret unless `secret` is set). | Preview fails: set `""` to remove the URI, or keep it. | Preview fails, as for `postLogoutRedirectUris`. |

The lists are sets: a different order is no change, and duplicates fail at preview. Dex does not check the URIs or that the client IDs in `ssoSharedWith` exist; preview checks that the URIs are absolute http or https URLs (HTTPS is not required, so local development works) and names a rejected entry by its position, not its value.

**Sharing with no one cannot be set through Dex's API.** Dex distinguishes a client without a list, which follows `sessions.ssoSharedWithDefault`, from an empty list, which shares with no one. Its API receives an empty list as no list, on create as well as on update ([dexidp/dex#5220](https://github.com/dexidp/dex/issues/5220)), so `ssoSharedWith: []` would silently follow the server default, which may be `"all"`. Preview therefore rejects `[]`. To share with no one, leave the field out on a Dex whose `ssoSharedWithDefault` is `"none"` (the default), or define the client statically in Dex's configuration file. `getClient` returns an empty list in both cases.

Ending a session refuses its refresh tokens in two ways. A logout revokes the tokens of every `"session"` client in the session, so a later refresh fails with "Refresh token is invalid or has already been claimed by another client." A session that ends without a logout, for example because it expired or another user logged in in the same browser, leaves the tokens in place, and Dex refuses them at the next refresh with "The session this refresh token belongs to has ended."

CI runs a second Dex v2.46.1 with sessions and logs in through the browser flow, with the login form of an LDAP connector, to prove each setting: refresh tokens refused after logout and after a session ended under `"session"` and kept under `"standalone"`, password-grant tokens kept; logout redirects only to registered URIs; exactly one logout token per logout for a client with a back-channel URI and none without; the login form skipped only for clients a login is shared with.

| Setting | Dex v2.45 | Dex v2.46 |
| --- | --- | --- |
| `refreshTokenLifetime`, `postLogoutRedirectUris`, `backchannelLogoutUri`, `ssoSharedWith`; `getClient` results | Refused at preview; `getClient` returns none | Supported; effective only with sessions enabled |

Dex v2.45 does not know these settings and would accept and drop them without an error, so the provider refuses them there before writing anything. Programs that leave them out work on both lines as before.

## Looking Up Dex Objects

Three functions read one object from Dex without managing it: `getClient({ id })`, `getConnector({ id })` (the generic shape: type, name, the configuration as raw JSON and `grantTypes`) and `getLocalUser({ email })`. `getClient` also returns `allowedConnectors` and the session settings (`refreshTokenLifetime`, `postLogoutRedirectUris`, `backchannelLogoutUri`, `ssoSharedWith`). They never write to Dex and never take over an object. If the object does not exist, they fail with an error naming the ID; other failures, such as a refused or lost connection, are reported as such.

```typescript
const web = dex.resources.getClientOutput({ id: "my-web-app" }, { provider });
export const webRedirects = web.redirectUris;
```

The client secret (`getClient`) and the connector configuration (`getConnector`) are returned as secrets. Use the `...Output` form (`getClientOutput`, `get_client_output`, `LookupClientOutput`) to keep them secret; the plain form (`getClient`, which returns a promise or value) hands back plain values, as Pulumi does for every function. In Pulumi YAML, `fn::invoke` marks the whole result secret. `getLocalUser` returns no password hash: Dex does not return it.

## Importing Existing Dex Objects

Creating a resource whose ID already exists in Dex fails with a conflict, even when the existing object has an identical configuration. The provider never takes over an object it did not create: an equal ID is no proof that this stack owns it, and taking it over would let this stack delete an object that another stack or another tool manages. The error names the command to run instead:

```bash
pulumi import <type> <name> <id>
# for example
pulumi import dex:resources:Client webClient my-web-app
pulumi import dex:resources:GitHubConnector github github
```

| Resource | Type token |
| --- | --- |
| Client | `dex:resources:Client` |
| Generic connector (any Dex connector type) | `dex:resources:Connector` |
| Azure/Entra ID (generic OIDC) | `dex:resources:AzureOidcConnector` |
| Azure/Entra ID (Microsoft connector) | `dex:resources:AzureMicrosoftConnector` |
| AWS Cognito | `dex:resources:CognitoOidcConnector` |
| GitHub | `dex:resources:GitHubConnector` |
| GitLab | `dex:resources:GitLabConnector` |
| Google | `dex:resources:GoogleConnector` |
| Password login | `dex:resources:LocalConnector` |
| LDAP | `dex:resources:LdapConnector` |
| Password user | `dex:resources:LocalUser` (import ID: the email) |

- Import only reads from Dex; it never creates or changes the object. Run `pulumi up` afterwards to apply your program's settings.
- Importing an ID that Dex does not have fails with a "not found in Dex" error; nothing is added to the stack. `pulumi refresh` still removes resources whose objects were deleted in Dex from the stack.
- A typed connector resource only imports a connector of the matching Dex type (for example `github` for `GitHubConnector`). Import a connector of any other type with `dex:resources:Connector`.
- A generic `dex:resources:Connector` of type `oidc` is imported as `oidcConfig` when every stored field fits it (fields without a typed input go into `oidcConfig.extra`). Otherwise, for example when a known field has another type, it is imported as `rawConfig` with the stored configuration unchanged. Connectors of every other type are imported as `rawConfig`.
- If a create times out or the connection drops, the object may or may not have been created. The error says so; check whether the ID exists in Dex and import it instead of running `pulumi up` again.
- `pulumi import` prints the imported credentials in the generated program; see [Security Considerations](#security-considerations).

### Moving an LDAP connector from `dex.Connector` to `dex.LdapConnector`

The connector keeps its ID and configuration, and only one resource manages it at any time. This was tested with the Pulumi CLI against Dex v2.45 and v2.46.

1. Set `retainOnDelete: true` on the `dex.Connector` and run `pulumi up`. Nothing changes in Dex.
2. In the same program, remove the `dex.Connector` and add a `dex.LdapConnector` with the same `connectorId`, the `import` resource option set to that ID, and inputs that describe the stored configuration (`rawConfig.bindPW` becomes `bindPassword`, `rootCAData` becomes `rootCaPem` with the decoded PEM, `userSearch.username` becomes `usernameAttributes`).
3. Run `pulumi preview`. It must show only `= import` for the `LdapConnector` and `- delete[retain]` for the `Connector`. If it also shows `~ update` for the `LdapConnector`, your inputs differ from what Dex has: the Pulumi CLI imports the connector and then applies the difference. Correct the inputs until the update disappears, unless you intend that change.
4. Run `pulumi up`, then remove the `import` option.

Instead of step 1, `pulumi state delete <urn of the Connector>` removes the old resource from the stack without touching Dex; then continue with step 2.

- If the stored configuration has settings `LdapConnector` does not model, such as `kerberos`, the import fails and names them; keep such a connector on `dex.Connector`.
- An alias from `dex.Connector` to `dex.LdapConnector` does not work: the preview fails because the old state cannot be read as an `LdapConnector`, and nothing changes.
- Keep `userSearch.idAttr` as it was. A different `idAttr` gives every user a new user ID, and the applications that use Dex then treat them as new users.

## Connector Field Coverage

Which Dex settings each connector resource covers, the Dex version each needs, and how CI shows that Dex applies it. "Login" means a browser login through the connector to a real provider (a Dex v2.46.1 acting as upstream OIDC provider); "request" means the authorization request Dex sends to the provider, which CI reads without a provider; "encoding" means wire-format, refresh and import tests only, because the effect needs the real provider. Unless marked v2.46, a field works on both Dex lines; the provider refuses v2.46 fields on Dex v2.45 before anything is written.

**`Connector` with `oidcConfig`** (Dex type `oidc`):

| Dex setting | `oidcConfig` field | Dex | Shown in CI by |
| --- | --- | --- | --- |
| `issuer`, `clientID`, `clientSecret`, `redirectURI`, `scopes` | `issuer`, `clientId`, `clientSecret`, `redirectUri`, `scopes` | both | login |
| `issuerAlias` | `issuerAlias` | both | login; refused without it |
| `providerDiscoveryOverrides.authURL` | `providerDiscoveryOverrides.authUrl` | both | request |
| `providerDiscoveryOverrides.tokenURL`, `jwksURL` | `tokenUrl`, `jwksUrl` | both | login fails with a wrong URL |
| `providerDiscoveryOverrides.userInfoURL` | `userInfoUrl` | v2.46 | login; fails with a wrong URL |
| `providerDiscoveryOverrides.endSessionURL` | `endSessionUrl` | v2.46, with sessions | logout redirects to it |
| `providerDiscoveryOverrides.deviceAuthURL` | none: accepted by Dex, unused by its OIDC connector (v2.46.1) | v2.46 | — |
| `basicAuthUnsupported` | `basicAuthUnsupported` | both | encoding |
| `rootCAs` | `rootCas` | both | login with PEM and base64 entries; refused with another CA |
| `insecureSkipVerify` | `insecureSkipVerify` | both | login without a CA |
| `insecureSkipEmailVerified` | `insecureSkipEmailVerified` | both | encoding |
| `insecureEnableGroups`, `allowedGroups` | `insecureEnableGroups`, `allowedGroups` | both | login; a user outside the groups is refused, and let in when `extra` sets `allowedGroups` without `insecureEnableGroups: true` (preview warns) |
| `acrValues`, `promptType`, `pkceChallenge` | `acrValues`, `promptType`, `pkceChallenge` | both | request, and login |
| `getUserInfo` | `getUserInfo` | both | login |
| `userIDKey`, `userNameKey` | `userIdKey`, `userNameKey` | both | login |
| `claimMapping` (`preferred_username`, `email`, `groups`), `overrideClaimMapping` | `claimMapping` (`preferredUsernameKey`, `emailKey`, `groupsKey`), `overrideClaimMapping` | both | login |
| `claimModifications` (`filterGroupClaims`, `modifyGroupNames`, `newGroupFromClaims`) | `claimModifications` | both | login, with the order kept |
| `hostedDomains` | none: deprecated in Dex, which refuses connectors that set it; preview warns when `extra` sets it | — | login fails |
| none | `insecureIssuer`: deprecated, Dex has no such setting | — | — |

**`GitLabConnector`** (Dex type `gitlab`):

| Dex setting | Field | Dex | Shown in CI by |
| --- | --- | --- | --- |
| `baseURL`, `clientID`, `redirectURI` | `baseURL`, `clientId`, `redirectUri` | both | request |
| `clientSecret`, `groups`, `useLoginAsID`, `getGroupsPermission` | same names (`clientSecret`, `groups`, `useLoginAsID`, `getGroupsPermission`) | both | encoding |
| `inheritedGroups` | `inheritedGroups` | v2.46 | request: Dex adds the `read_api` scope |
| `rootCAData` | `rootCaPem` (PEM; sent base64-encoded) | both | Dex opens the connector with it, and not with invalid data |

**`GoogleConnector`** (Dex type `google`). Dex's Google connector fetches Google's discovery document when it opens, so this check needs the Dex server to reach `accounts.google.com`:

| Dex setting | Field | Dex | Shown in CI by |
| --- | --- | --- | --- |
| `clientID`, `redirectURI`, `scopes` | `clientId`, `redirectUri`, `scopes` | both | request |
| `clientSecret`, `promptType`, `hostedDomains`, `groups`, `serviceAccountFilePath`, `domainToAdminEmail`, `fetchTransitiveGroupMembership` | same names | both | encoding |
| `adminEmail` | none: deprecated in Dex; use `domainToAdminEmail` with the key `*` | — | — |

**`AzureMicrosoftConnector`** (Dex type `microsoft`):

| Dex setting | Field | Dex | Shown in CI by |
| --- | --- | --- | --- |
| `tenant`, `clientID`, `redirectURI`, `apiURL`, `promptType`, `domainHint`, `scopes` | `tenant`, `clientId`, `redirectUri`, `apiUrl`, `promptType`, `domainHint`, `scopes` | both | request |
| `groupNameFormat` | `groupNameFormat` | both | Dex opens the connector with `id`, and not with an unknown value |
| `clientAssertion` | `clientAssertion` | v2.46 | Dex opens the connector without a secret |
| `clientSecret`, `groups`, `onlySecurityGroups`, `useGroupsAsWhitelist`, `emailToLowercase`, `graphURL` | `clientSecret`, `allowedGroups`, `onlySecurityGroups`, `useGroupsAsWhitelist`, `emailToLowercase`, `graphUrl` | both | encoding |
| `batchGroupLookups`, `preferredUsernameField` | `batchGroupLookups`, `preferredUsernameField` | v2.46 | encoding |

`GitHubConnector` covers every setting of Dex's GitHub connector except the deprecated `org` (use `orgs`). `AzureOidcConnector` and `CognitoOidcConnector` keep their typed fields and take every other OIDC setting through `extraOidc`. `LdapConnector` and `LocalConnector` cover their Dex connectors completely.

### Files on the Dex host and inline values

Some settings name a file that Dex reads on its own host; others carry the content inline. The provider never reads local files: it sends both as written, so a path must exist on the Dex server, not on the machine that runs Pulumi.

| Setting | What Dex does with it |
| --- | --- |
| `Connector.oidcConfig.rootCas` entries | Reads a file at that path on the Dex host; if there is none, decodes the entry as base64 of PEM; otherwise uses it as PEM text. Inline PEM is recommended. |
| `AzureMicrosoftConnector.clientAssertion` | Reads the file on the Dex host at every login. |
| `GoogleConnector.serviceAccountFilePath` | Reads the service account file on the Dex host when the connector opens. |
| `GitHubConnector.rootCA` | Reads the CA file on the Dex host. |
| `LdapConnector.rootCa`, `clientCert`, `clientKey` | Read on the Dex host. |
| `LdapConnector.rootCaPem`, `GitLabConnector.rootCaPem` | Inline PEM, sent base64-encoded as Dex's `rootCAData`. |

## Resources

### `dex.Client`

Manages an OAuth2 client in Dex.

**Inputs:**
- `clientId` (string, required) - Unique identifier for the client
- `name` (string, required) - Display name
- `secret` (string, optional, secret) - Client secret (auto-generated if omitted)
- `redirectUris` (string[], required) - Allowed redirect URIs
- `trustedPeers` (string[], optional) - Trusted peer client IDs
- `public` (boolean, optional) - Public (non-confidential) client
- `logoUrl` (string, optional) - Logo image URL
- `allowedConnectors` (string[], optional) - Connectors the client may use; needs Dex v2.46. Left out, Dex's setting stays as it is. Once set, it can be changed but not emptied or removed. See [Restricting Access](#restricting-access)
- `refreshTokenLifetime` (string, optional) - `"standalone"` or `"session"`; needs Dex v2.46 with sessions. Left out, Dex's setting stays as it is; set `"standalone"` to go back to the default. See [Sessions and Logout](#sessions-and-logout)
- `postLogoutRedirectUris` (string[], optional) - Where Dex may redirect after a logout the client starts; needs Dex v2.46 with sessions. Once set, it can be changed but not emptied or removed
- `backchannelLogoutUri` (string, optional) - Where Dex posts logout tokens; needs Dex v2.46 with sessions. `""` removes it from Dex
- `ssoSharedWith` (string[], optional) - Clients that may reuse this client's browser logins; `["*"]` for all; needs Dex v2.46 with sessions. Never empty; once set, it can be changed but not removed

**Note:** Dex's API cannot clear `logoUrl`, `trustedPeers`, `redirectUris` or `name`; it ignores empty values. An update that would remove one of them fails in preview instead of reporting a change that Dex never applies. To remove such a value, delete the client and create it again; this generates a new secret unless `secret` is set.

**Changes Dex cannot apply in place:**

| Change | What happens |
| --- | --- |
| `clientId` (Client) or `connectorId` (all connectors) | Replacement: the object with the new ID is created, then the old one is deleted. A replaced client gets a new secret unless `secret` is set. |
| `secret` set to a different value | Fails in preview. Dex cannot change a client's secret. To rotate it, create a client with a new client ID, move its users to the new client, then remove the old one. An omitted, generated secret stays unchanged. |
| `public` | Fails in preview, for the same reason and with the same remedy. |
| connector `type` and settings stored in a connector's config (for example `tenant`, `tenantId`, `region`, `userPoolId`, `hostName`, `baseURL`) | Updated in place: Dex replaces the connector's type and config. |

**Outputs:**
- `id` - Resource ID (same as clientId)
- `clientId` - The client ID
- `secret` - The client secret (Pulumi secret)
- `createdAt` - Creation timestamp
- `allowedConnectors` - The client's connector restriction in Dex, also when the program leaves it out
- `refreshTokenLifetime`, `postLogoutRedirectUris`, `backchannelLogoutUri`, `ssoSharedWith` - The client's session settings in Dex, also when the program leaves them out

Every connector resource below also takes `grantTypes` (string[], optional): the grant types the connector may be used for; needs Dex v2.46. Left out, Dex's setting stays as it is and refresh reports it as an output; `[]` removes a restriction. See [Restricting Access](#restricting-access).

### `dex.Connector`

Manages a generic connector in Dex.

**Inputs:**
- `connectorId` (string, required) - Unique identifier
- `type` (string, required) - Connector type (e.g., "oidc", "ldap", "saml", "github")
- `name` (string, required) - Display name
- `oidcConfig` (OIDCConfig, optional) - OIDC configuration (use when type="oidc"). Its `clientSecret` and `extra` fields are secret, and the whole object is a secret output.
- `rawConfig` (string, optional, secret) - Raw JSON configuration (for non-OIDC connectors)

**Note:** Exactly one of `oidcConfig` or `rawConfig` must be provided; preview fails otherwise. `oidcConfig` is only valid with `type: "oidc"`. `oidcConfig.extra` cannot contain keys that a typed `oidcConfig` field sets, in any spelling or letter case (for example `clientID` or `redirectURI`): Dex reads config keys case-insensitively, so such a key would replace the typed value.

#### OIDC settings

Since 0.16.0 every setting of Dex's OIDC connector has a typed `oidcConfig` field; see [Connector Field Coverage](#connector-field-coverage) for the list, the Dex version each needs and how CI shows it. Grouped by what they do:

- **Provider and discovery.** `issuer` is the URL Dex fetches the discovery document from. `issuerAlias` is the issuer that the discovery document and the ID tokens name, when it differs; without it Dex refuses such a provider. `providerDiscoveryOverrides` replaces discovered endpoints: `authUrl`, `tokenUrl` and `jwksUrl` on both Dex lines, `userInfoUrl` and `endSessionUrl` on Dex v2.46 only (the provider refuses them on v2.45 before anything is written). `endSessionUrl` is where Dex sends the browser when a user logs out of Dex, so it also needs sessions enabled. Both must be absolute http or https URLs: Dex refuses to open a connector whose end-session URL has another scheme, which fails every login through it. Dex v2.46 also accepts `deviceAuthURL`, but its OIDC connector never uses it, so it has no typed field.
- **Authentication.** `clientId`, `clientSecret`, `redirectUri` and `scopes`. `basicAuthUnsupported: true` sends the client credentials in the token request body instead of HTTP basic authentication; unset, Dex decides by the issuer. `pkceChallenge` accepts Dex's values, `S256` and `plain`. With `plain`, Dex v2.45 and v2.46 send no PKCE code challenge, so the provider starts no PKCE flow, and a provider that checks PKCE refuses the login; preview warns. Use `S256`, or leave it out to let Dex choose from the discovery document. `promptType` is the `prompt` parameter, sent only when the client requests `offline_access` (default `consent`); `acrValues` becomes `acr_values`. `getUserInfo: true` makes Dex also read claims from the userinfo endpoint; preview warns about a `userInfoUrl` without it, because Dex calls the endpoint only then.
- **Claims.** `userIdKey` (default `sub`) and `userNameKey` (default `name`) pick the claims for the user ID and name. `claimMapping` (`preferredUsernameKey`, `emailKey`, `groupsKey`) names the claims to use when the standard `preferred_username`, `email` or `groups` claim is missing; with `overrideClaimMapping: true` it applies even when they are present. `insecureSkipEmailVerified` treats a missing `email_verified` claim as true.
- **Groups.** Dex reads groups only with `insecureEnableGroups: true`. Then, in this order: `claimModifications.filterGroupClaims.groupsFilter` (a Go regular expression; Dex ignores an invalid one and keeps every group, so preview refuses it) drops groups that do not match; `allowedGroups` refuses users in none of the listed groups and keeps only those groups; `claimModifications.modifyGroupNames` adds a prefix and suffix; `claimModifications.newGroupFromClaims` appends groups built from claim values, in the order listed (each entry needs at least one claim). `allowedGroups` without `insecureEnableGroups: true` (typed or in `extra`) is refused at preview: Dex would read no groups, ignore the list and let every user log in. Set through `extra`, it is accepted with a warning.
- **Trust.** `rootCas` lists CA certificates that Dex trusts for the provider, in addition to the system roots. Dex reads each entry in this order: as a file path on the Dex host, then as base64-encoded PEM, then as PEM text. Inline PEM is recommended: the provider sends entries as written and never reads local files, and an entry that holds a PEM header but no certificate fails at preview. `insecureSkipVerify: true` turns certificate checks off. On Dex v2.45 with any `providerDiscoveryOverrides` set, two checks fetch the provider's signing keys with the system roots instead of `rootCas`: the signature of userinfo responses that the provider signs as JWTs, and of ID tokens that clients present in a token exchange. Browser logins over TLS with `rootCas` and overrides, with and without `getUserInfo`, work on both lines.

**`extra` and programs from before 0.16.0.** `extra` still takes any Dex key without a typed field. Programs that set a now-typed key through `extra` keep working unchanged: the key stays accepted in `extra`, refresh keeps it there, and only setting it both typed and in `extra` fails at preview. Keys in `extra` are not checked against the Dex version. Import puts each key in its typed field when that field holds the stored value exactly, and in `extra` otherwise; a stored `providerDiscoveryOverrides` with `deviceAuthURL` therefore stays in `extra` as a whole.

**Deprecated:** `oidcConfig.insecureIssuer`. Dex has no such setting in any version, so it never had an effect: it did not skip any issuer check. Preview warns when it is set. The provider still writes the key to the connector config, so existing stacks refresh without changes. If your provider's discovery document names a different issuer than the one you connect to, set `oidcConfig.issuerAlias`.

### `dex.AzureOidcConnector`

Manages an Azure AD/Entra ID connector using generic OIDC.

**Inputs:**
- `connectorId` (string, required)
- `name` (string, required)
- `tenantId` (string, required) - Azure tenant ID (UUID)
- `clientId` (string, required) - Azure app client ID
- `clientSecret` (string, required, secret) - Azure app client secret
- `redirectUri` (string, required)
- `scopes` (string[], optional) - Defaults to `["openid", "profile", "email", "offline_access"]`
- `userNameSource` (string, optional) - "preferred_username" (default), "upn", or "email"
- `extraOidc` (map, optional, secret) - Additional OIDC config fields. Keys that typed inputs set (`issuer`, `clientID`, `clientSecret`, `redirectURI`, `scopes`, `userNameKey`, in any letter case) are rejected. Preview warns when it sets `allowedGroups` without `insecureEnableGroups: true` (Dex then reads no groups and lets every user log in) or sets `hostedDomains` (Dex then refuses to open the connector, so every login fails)

### `dex.AzureMicrosoftConnector`

Manages an Azure AD/Entra ID connector using Dex's Microsoft-specific connector.

**Inputs:**
- `connectorId` (string, required)
- `name` (string, required)
- `tenant` (string, required) - "common", "organizations", "consumers", a tenant ID (UUID) or a tenant domain
- `clientId` (string, required)
- `clientSecret` (string, optional, secret) - set exactly one of `clientSecret` and `clientAssertion`
- `clientAssertion` (string, optional) - path of a client assertion file on the Dex host (Dex v2.46 or later)
- `redirectUri` (string, required)
- `allowedGroups` (string[], optional) - only members of these groups may log in; needs a specific tenant
- `onlySecurityGroups`, `useGroupsAsWhitelist`, `emailToLowercase` (boolean, optional)
- `batchGroupLookups` (boolean, optional) - Dex v2.46 or later
- `groupNameFormat` (string, optional) - `name` or `id`
- `apiUrl`, `graphUrl` (string, optional) - absolute http or https URLs
- `promptType`, `domainHint` (string, optional)
- `scopes` (string[], optional)
- `preferredUsernameField` (string, optional) - `name`, `email`, `mailNickname` or `onPremisesSamAccountName` (Dex v2.46 or later)

### `dex.CognitoOidcConnector`

Manages an AWS Cognito user pool connector.

**Inputs:**
- `connectorId` (string, required)
- `name` (string, required)
- `region` (string, required) - AWS region (e.g., "eu-central-1")
- `userPoolId` (string, required) - Cognito user pool ID
- `clientId` (string, required) - Cognito app client ID
- `clientSecret` (string, required, secret) - Cognito app client secret
- `redirectUri` (string, required)
- `scopes` (string[], optional) - Defaults to `["openid", "email", "profile"]`
- `userNameSource` (string, optional) - "email" (default) or "sub"
- `extraOidc` (map, optional, secret) - Additional OIDC config fields. Keys that typed inputs set (`issuer`, `clientID`, `clientSecret`, `redirectURI`, `scopes`, `userNameKey`, in any letter case) are rejected. Preview warns when it sets `allowedGroups` without `insecureEnableGroups: true` (Dex then reads no groups and lets every user log in) or sets `hostedDomains` (Dex then refuses to open the connector, so every login fails)

### `dex.GitLabConnector`

Manages a GitLab connector in Dex.

**Inputs:**
- `connectorId` (string, required)
- `name` (string, required)
- `clientId` (string, required) - GitLab application client ID
- `clientSecret` (string, required, secret) - GitLab application client secret
- `redirectUri` (string, required)
- `baseURL` (string, optional) - GitLab instance URL, defaults to `https://gitlab.com`
- `groups` (string[], optional) - Groups whitelist
- `useLoginAsID` (bool, optional) - Use username as ID instead of internal ID, default: `false`
- `getGroupsPermission` (bool, optional) - Add the user's role in each group to the groups claim (`group:owner`), default: `false`
- `inheritedGroups` (bool, optional) - Include groups inherited from parent groups; Dex then requests the `read_api` scope (Dex v2.46 or later)
- `rootCaPem` (string, optional) - PEM-encoded CA certificates for a self-hosted instance, sent inline as Dex's `rootCAData`

### `dex.GitHubConnector`

Manages a GitHub connector in Dex.

**Inputs:**
- `connectorId` (string, required)
- `name` (string, required)
- `clientId` (string, required) - GitHub OAuth app client ID
- `clientSecret` (string, required, secret) - GitHub OAuth app client secret
- `redirectUri` (string, required)
- `orgs` (GitHubOrg[], optional) - List of organizations and teams
  - `name` (string, required) - Organization name
  - `teams` (string[], optional) - Team names within the organization
- `loadAllGroups` (bool, optional) - Load all user orgs/teams, default: `false`
- `teamNameField` (string, optional) - "name", "slug", or "both", default: "slug"
- `useLoginAsID` (bool, optional) - Use username as ID, default: `false`
- `preferredEmailDomain` (string, optional) - Preferred email domain
- `hostName` (string, optional) - GitHub Enterprise hostname
- `rootCA` (string, optional) - Root CA certificate path for GitHub Enterprise

### `dex.GoogleConnector`

Manages a Google connector in Dex.

**Inputs:**
- `connectorId` (string, required)
- `name` (string, required)
- `clientId` (string, required) - Google OAuth client ID
- `clientSecret` (string, required, secret) - Google OAuth client secret
- `redirectUri` (string, required)
- `promptType` (string, optional) - OIDC prompt parameter, default: "consent"
- `hostedDomains` (string[], optional) - Domain whitelist for G Suite
- `groups` (string[], optional) - Group whitelist for G Suite
- `serviceAccountFilePath` (string, optional) - Service account JSON file path for group fetching
- `domainToAdminEmail` (map[string]string, optional) - Domain to admin email mapping for group fetching
- `scopes` (string[], optional) - Scopes requested after `openid`, default: `profile`, `email`
- `fetchTransitiveGroupMembership` (bool, optional) - Also include groups of groups

### `dex.LocalConnector`

Adds a password login to Dex: a connector of type `local`, through which users log in with the passwords stored in Dex's password database.

**Inputs:**
- `connectorId` (string, required) - `local` is reserved for Dex's built-in password login when `enablePasswordDB: true`; creating it fails with an error that says so
- `name` (string, required)
- `enabled` (bool, optional, deprecated) - Has no effect in Dex; `false` fails in preview

**Note:** Dex offers password login through every connector of type `local`, even when `enablePasswordDB` is `false` in its configuration. There is no disabled state: to turn this password login off, remove the resource. Removing it does not delete password users. Users are managed separately, through Dex's static passwords or its gRPC API.

### `dex.LdapConnector`

Manages an LDAP connector in Dex (type `ldap`). Users log in with their directory username and password.

**Inputs:**
- `connectorId` (string, required)
- `name` (string, required)
- `host` (string, required) - `host:port` of the LDAP server. Without a port, Dex uses 389 with `insecureNoSsl` and 636 otherwise, also with `startTls`
- `insecureNoSsl` (bool, optional) - Connect without TLS
- `startTls` (bool, optional) - Connect without TLS, then upgrade with StartTLS; requires a port in `host`
- `insecureSkipVerify` (bool, optional) - Do not verify the server's certificate
- `rootCa` (string, optional) - Path of a CA file on the Dex host; or `rootCaPem` (string, optional) with the PEM inline
- `clientCert`, `clientKey` (string, optional) - Paths on the Dex host, set together
- `bindDn` (string, optional), `bindPassword` (string, optional, secret) - Search account, set together; without both, Dex searches anonymously
- `usernamePrompt` (string, optional) - Label of the username field on the login page
- `userSearch` (object, required) - `baseDn` (required), `usernameAttributes` (string[], required; more than one needs Dex v2.46), `filter`, `scope`, `idAttr`, `emailAttr`, `nameAttr`, `preferredUsernameAttr`, `emailSuffix`
- `groupSearch` (object, optional) - `baseDn`, `userMatchers` (`userAttr`, `groupAttr`, `recursionGroupAttr`) and `nameAttr` (required), `filter`, `scope`

**Notes:**
- Dex stores an LDAP configuration without checking it and reports problems only at login. Preview rejects the combinations that cannot work: `insecureNoSsl` with `startTls` or `insecureSkipVerify`, `startTls` without a port, both `rootCa` and `rootCaPem`, a `rootCaPem` without a certificate, and only one of `clientCert`/`clientKey` or `bindDn`/`bindPassword`.
- Refresh and import fail on settings in Dex that the resource does not model, such as `kerberos` or the deprecated `groupSearch.userAttr`, `groupAttr` and `recursionGroupAttr`; an update would remove them. Manage such a connector with `dex.Connector` and `rawConfig`.
- Changing `userSearch.idAttr` changes the user ID of every user, so applications that use Dex see them as new users.

### `dex.LocalUser`

Manages a user in Dex's password database.

**Inputs:**
- `email` (string, required) - Login email; identifies the user and is stored in lower case. Cannot change
- `userId` (string, required) - Stable user ID, the subject of the user's tokens. Cannot change
- `username` (string, optional) - Display name. Can change, but cannot be removed once set
- `passwordHash` (string, secret) - bcrypt hash of the password. Required to create the user; optional after import
- `groups` (string[], optional) - Groups added to the user's tokens. Needs Dex v2.46; cannot be removed entirely once set

## Local Development and Testing

### Running Dex Locally with Docker Compose

See `docker-compose.yml` for a local Dex setup with gRPC API enabled.

```bash
# Start Dex
docker-compose up -d

# Dex gRPC will be available at localhost:5557
# Dex web UI will be available at http://localhost:5556
```

### Example Pulumi Program

See the `examples/` directory for complete example programs.

## Dex Configuration Requirements

Your Dex instance must have the gRPC API enabled. Add this to your Dex configuration:

```yaml
grpc:
  addr: 127.0.0.1:5557
  tlsCert: /etc/dex/grpc.crt
  tlsKey: /etc/dex/grpc.key
  tlsClientCA: /etc/dex/client.crt
  reflection: true

# Enable connector CRUD (required for connector management)
enablePasswordDB: false
```

And set the environment variable:
```bash
export DEX_API_CONNECTORS_CRUD=true
```

## Security Considerations

- **Secrets**: Client secrets, TLS keys and opaque configuration that may contain credentials (`rawConfig`, `oidcConfig`, `extraOidc`) are marked as Pulumi secrets and encrypted in state, even when supplied as plain values or read back by `pulumi refresh` / `pulumi import`.
- **Importing**: `pulumi import` prints a program that reproduces the imported inputs, and that program includes the client and connector credentials read from Dex. Pulumi marks them `secret`, but the values are still in plain text. Use `pulumi import --generate-code=false` to print no code, or `--out <file>` to write it to a file instead of the console, and treat that file as sensitive. State is protected either way.
- **mTLS**: Strongly recommended for production use. Configure TLS certificates properly
- **Network**: Ensure Dex gRPC API is only accessible from trusted networks

## Contributing

Contributions are welcome! Please open an issue or submit a pull request.

## Dex Version Compatibility

See [Dex Compatibility](#dex-compatibility) for the supported Dex lines and what CI tests. The provider needs Dex's gRPC API, and managing connectors needs `DEX_API_CONNECTORS_CRUD=true` on the Dex server.

## Development

### Prerequisites
- Go 1.24.1+
- Pulumi CLI
- Docker and Docker Compose (for local testing)

### Building

```bash
make build
```

### Running Tests

```bash
# Unit tests
make test

# Integration tests (requires Dex running)
make dex-up
make test  # Run tests with integration tag
make dex-down
```

### Code Quality

```bash
# Run linter
golangci-lint run

# Format code
go fmt ./...
```

## Contributing

Contributions are welcome! Please see our [Contributing Guide](CONTRIBUTING.md) for details.

1. Fork the repository
2. Create a feature branch
3. Make your changes
4. Add tests
5. Submit a pull request

## License

[License TBD - Add MIT or Apache 2.0]

## Support

- **GitHub Issues**: https://github.com/kotaicode/pulumi-dex/issues
- **Documentation**: https://github.com/kotaicode/pulumi-dex#readme

