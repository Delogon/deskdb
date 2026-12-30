# Security

How to report a vulnerability, which versions get fixes, and how each item of the security baseline
([`ARCHITECTURE.md`](ARCHITECTURE.md) section 6) is tested. The [threat model](THREAT_MODEL.md) says what it defends against. Nothing here is a promise that a test
cannot keep: where the baseline is not a test, the CI check that holds it is named. For what operators get without doing anything, what needs one step and what is not possible yet, see [What is protected](admin/protection.md).

## Reporting a vulnerability

Report privately, not in a public issue or pull request:

- Use **Report a vulnerability** on the repository's Security tab (GitHub private vulnerability
  reporting, <https://github.com/Delogon/deskdb/security/advisories/new>). It opens a private
  advisory that only the maintainers see.
- Say what you found, how to reproduce it, which version or commit it affects and what an attacker
  gains. A failing test or a request transcript is the best report.
- Do not test against an instance you do not run, do not read or change other people's data beyond
  what is needed to show the problem, and give us a reasonable time to fix it before you publish.

What to expect: an acknowledgement within three working days, an assessment and a fix plan within
ten, and a coordinated disclosure. The fix ships as a patch release with a published advisory that
credits you, unless you prefer not to be named. DeskDB collects no telemetry, so we learn about
problems only from reports, the CI scans below and our own review.

## Supported versions

| Version | Receives security fixes |
|---|---|
| The latest minor release of the current major version | Yes |
| The previous minor release | For 90 days after the next minor release, for high and critical issues |
| Anything older | No: upgrade ([`UPGRADING.md`](UPGRADING.md)) |
| `main` before a release | Fixed in the open once the advisory is public |

Within a major version migrations only move forward and the API only grows
([`API.md`](API.md#versioning)), so upgrading to the latest minor release is always possible and is
the supported way to get a fix. The images are rebuilt on every Go security release.

Before 1.0 the same rule holds for the `0.x` series: fixes go into the newest release only, and an
older one stops getting them the day the next one is out. The end of support of a version is written in the notes
of the release that ends it.

## How findings are handled

This applies to what our own scans find ([CI gates](#ci-gates)) as well as to what people report.

**Vulnerable dependencies.** A pull request that brings in a dependency with a known vulnerability of
moderate or higher severity, or malware, is not merged. A new advisory for something we already use is fixed by an update or by
removing the dependency: critical and high within 14 days, everything else within 60. A finding that
does not affect DeskDB may be waived for at most 90 days, with the reason, in the files named under CI gates.

**Licences.** A dependency outside the [allow-list](ARCHITECTURE.md#4-dependency-policy) is not
merged. There is no grace period.

**Weaknesses in our own code.** A CodeQL finding of medium or higher severity is fixed, or
dismissed on GitHub with a reason, before the pull request is merged. If one appears on `main`, the same
time limits as for dependencies apply. Low findings are fixed when the code is next changed.

**Releases.** No release is made while a finding above these limits is open. The release workflow
runs `govulncheck` again before it builds anything.

**Publication.** A vulnerability in DeskDB itself is published as a
[GitHub security advisory](https://github.com/Delogon/deskdb/security/advisories) with the affected
versions, the fix and any workaround, and is named in the release notes.

## Secrets of the project

- **Where they live.** Only in GitHub Actions secrets. Never in the repository, an issue, a log or a chat. Local
  settings go into `.env`, which git ignores.
- **As few as possible.** Releases are signed without a stored key (Sigstore, with GitHub's identity), and workflows use the
  short-lived token GitHub gives each run. The only stored secret is the key of the AI provider for the agent evaluation, which a
  maintainer starts by hand.
- **Who can reach them.** The maintainers ([GOVERNANCE.md](../GOVERNANCE.md)). Pull requests from forks get none.
- **Rotation.** Once a year, when somebody with access leaves, and at once when a secret may have leaked. A leaked
  secret is revoked first and removed from the code second.
- **Checks.** GitHub blocks pushes that contain known kinds of secrets, and `gitleaks` scans the whole history in CI.

How DeskDB stores the secrets of its users is under [Stored secrets](#stored-secrets).

## What the baseline is made of

Each row of the baseline table is a test or a CI check. This table says which. Names are tests
(`go test` finds them by `-run`); `CI` names a job in `.github/workflows/ci.yml`.

| Baseline item | Held by |
|---|---|
| First run | `TestSetupCreatesTheFirstAdminThenCloses`, `TestSetupRefusesBadInputBeforeItTouchesAnything` |
| Registration | `TestRegistrationPolicy`, `TestRegistrationIsClosedToOtherDomainsAndByDefault`, invitations in `invitations_test.go`; a password sign-up proves its address first (`TestAnUnverifiedSignUpCannotTakeOverAProxyUser`, `TestSignUpIsVerifiedByEMail`, `TestLinkByEmailNeedsAVerifiedAccount`) |
| Cookies and sessions | `TestSignOutEndsTheSessionForGood`, `TestIdentitiesAndSecuritySettingsAreSessionOnlyAndNeedARecentSignIn`, `TestEnablingTwoFactorEndsOtherSessionsAndPasswordNoLongerConfirms` |
| Cross-site requests | The harness sends the browser's `Sec-Fetch-Site` and `Origin` headers; `attachments_test.go` and `identity_test.go` send a cross-site request and expect it to be refused |
| Headers | `TestServeFSSetsCSPOnIndexAndFallback`, `TestPoliciesLeaveNoInlineStylesExceptTheReference`, the `/csp-report` tests (`internal/httpx`), and the Playwright suite, which fails on any `securitypolicyviolation` (CI, e2e) |
| WebSocket | `TestHandshakeChecksTheOrigin`, `realtime_test.go`, `realtime_recheck_test.go` and `realtime_tokens_test.go`; the route itself is in the matrix below |
| SQL | The three rules in section 5.4 are held by `internal/db/sqlbuilder` being the only place that formats a name into SQL, and by the fuzz targets `FuzzBuilder`, `FuzzCompileQuery` and `FuzzCompile` |
| Tenant isolation | `TestEveryRoleIsAllowedExactlyWhatTheMatrixSays`, `TestNothingLeaksBetweenWorkspaces`, `TestAStrangerSeesNothingOfAnotherWorkspace`, `TestForeignIdsInRequestsAreRefusedAndChangeNothing` (a member names another workspace's ids in paths and bodies) |
| Uploads | `TestAttachmentsPreserveFilesAndRequireRecordAccess`, `internal/attachments/headers_test.go` |
| Outbound requests | `internal/outbound` tests (private ranges, DNS rebinding, no redirects, no proxy from the environment) and `TestOnlyTheGuardedClientMakesConnections` |
| Passwords | `internal/auth` tests, `TestSignInAnswersTheSameForAWrongEmailAndAWrongPassword`, `TestCommonPasswordsAreRefusedWithTheirOwnProblemType` |
| Admin sign-in defaults | `TestAnAdminWithoutASecondFactorCanOnlyEnrol`, `TestSetupCannotFinishWithoutAFactor`, `TestAnAdminSessionEndsAfterTheIdleTimeout`, `TestMoreAdminActionsNeedARecentSignIn` |
| Secret key and recovery kit | `TestLoadOrCreateMakesTheKeyOnceWithMode0600`, `TestLoadOrCreateLeavesConfiguredKeysAlone`, `TestLoadOrCreateFailsClosedWhenTheDirectoryIsNotWritable` (the server makes the key at its first start), `TestTheKitIsShownUntilItIsConfirmed`, `TestOnlyAdminsReachTheKit`, `TestTheControlSocketShowsAndRotatesTheKit`, `TestWithoutASecretKeyThereIsNoKit` |
| Secrets at rest | `TestNoSecretLookingColumnIsStoredInTheClear`, `TestSealedColumnsHoldSealedValues` (which also scans every text, JSON and bytea column of the `deskdb` schema for the plain value), `TestMailedLinksAreNotKeptAfterTheJobEnds` and `TestAWaitingMessageIsSealed` (links in mail), `TestTheGenericSettingsEndpointLeavesMailAndBackupKeysAlone`, `internal/secrets` tests. Mail bodies in `deskdb.jobs` are sealed with the secret key while a message waits and removed when the job ends; without a key they are stored as text until then. |
| Reverse proxy | `TestProxyHeadersFromElsewhereAreIgnored`, `TestATrustedProxySignsInThePersonItNames` |
| Audit log | `audit_test.go`, including `TestAFailedAuditWriteUndoesTheChange` |
| Audit log tamper evidence | `TestAuditChainLinksRowsAndVerifies`, `TestAuditChainDetectsUpdateDeleteAndReorder`, `TestAuditChainRuntimeRoleCannotChangeRows`, `TestAuditChainPruningKeepsItVerifiable`, `TestAuditChainBackfillOfExistingRows`, `TestAuditChainConcurrentWritersDoNotFork`, `TestAuditChainSurvivesBackupAndRestore`, `TestAuditAnchorIsInTheBackupManifestAndAnnounced`, `TestAuditAnchorsAreSignedAndTheCheckVerifiesThem` |
| PostgreSQL logins | An extra right closes a login: `TestAnExtraRightClosesTheLogin`, `TestARightOfPublicClosesReadLogins`, `TestARoleWithoutARowIsClosed`, `TestAnAppCannotGetAnotherLoginDisabled`. A new password ends the old sessions, also after a crash: `TestSessionsOfAnOldPasswordEndAfterACrash`. The owner of an app database cannot stop its backups or its drop with settings: `TestAnOwnerCannotLockDeskDBOut`. An app database is its login's alone: `TestAppDatabaseIsItsOwnersAlone`. Code in one gets no rights from a backup or restore: `TestHostileContentOfAnAppDatabaseGetsNoRights`. No password in what PostgreSQL gets: `TestAPasswordLeavesNoTrace`. The server cannot make roles: `TestTheServerCannotMakeLogins`, `TestOnlyTheOwnerRoleMayCreateRoles`. After a restore: `TestLoginsAndBackups` |
| Read connections | A connection reads the member's views and nothing else, as its real role: `TestSQLAttacksReadConnection`, `TestAReadConnectionReadsTheMembersViews`. What is taken away is closed with the change: `TestAConnectionFollowsTheMembersRights`, `TestABuildThatMissesAChangeStaysClosed`, `TestAMemberWhoLeavesLosesTheConnection`, `TestAnExpiredConnectionIsClosed`. Personal data needs both flags: `TestPersonalDataNeedsBothFlags`. No token makes one: `TestMakingAConnectionNeedsARecentSignIn`. A session cannot hold DeskDB up: `TestAConnectionCannotBlockDeskDB` ([POSTGRES.md](POSTGRES.md#read-connections)) |
| App databases in backups | Only a sound copy replaces a database: `TestOneAppDatabaseIsReplacedOnlyByASoundCopy`. A missing database is not made empty by itself: `TestAMissingAppDatabaseIsNotMadeEmpty`. A database that does not dump is named: `TestAnAppDatabaseThatDoesNotDumpIsNamed` ([BACKUP.md](BACKUP.md#app-databases)) |
| Database roles | `TestTheRuntimeRoleCannotReachTheHostOrChangeTheSchema`, `TestEveryObjectInABaseSchemaBelongsToDeskdbBases`, `TestBackupAndRestoreWorkAsTheOwnerAndAsServeRunsThem`, `TestTheDBRoleCheckDecides` |
| Backups | `TestAFreshInstanceBacksUpDailyWithTheRecoveryKey`, `TestSwitchingBackupsOffOrEncryptionOffIsRespectedAndFailsTheScorecard`, `TestUpgradedM4InstancesGetTheDefaultScheduleUnlessTheyChoseOne`, `TestRestoreDrillNeedsOnlyTheArchiveAndTheKit`, `TestEveryBackupIsReadBackFromEachTargetAndRecorded`, `TestTheDrillRestoresTheNewestBackupAndTheScorecardAndMetricsSeeIt`, `TestTheScrubFindsMissingAndChangedAttachmentFiles`, `TestBackupSignatureIsHybridAndBothMustVerify`, the fuzz targets below, and the target conformance tests (`internal/backup/targets/conformance_test.go`) |
| Point-in-time recovery | `internal/pitr` tests (chains, retention, spool, shipper, backpressure), `cmd/deskdb/restore_pitr_test.go`, `TestPITRCheck`; CI's `container` job runs `deploy/scripts/pitr-e2e.sh` (restore to a moment) and `archive-semantics.sh` |
| Disk-full guard | `TestTheInstanceGoesReadOnlyBelowCriticalAndBackAboveWarning`, `TestEveryWriteRouteRefusesInReadOnlyMode`, `TestReadsAndSignInKeepWorkingInReadOnlyMode`, `TestTheDiskAlertsOpenAndClear`, `TestReleasingTheBallastIsAnAdminActionAndAudited` |
| Alerts | `TestTheAlertBannerReachesAdminsLiveAndOnlyAdmins`, `TestAlertsAreNotifiedOncePerKeyChannelAndDay`, `TestAlertChannelsAreHeldToTheOutboundGuard`, `TestAlertSecretsNeedASecretKey` |
| Database health and sorting | `internal/admin/scorecard_checks_database_test.go`, `TestWorkspaceSortLocale`, `TestCollationReindexStartsAJob`, `TestGoldenOrder` |
| Transport and post-quantum | See "Transport security" and "Post-quantum status and policy" below: `TestConfigRefusesRemoteDatabaseWithoutVerifyFull`, `TestPlaintextNeedsAnExplicitSetting`, `TestTLSPolicy`, the `internal/tlsserve` tests, `TestRecordsHybridAndClassical`, `TestRequireHybridFailsClosed`, `TestDatabaseRequireHybridSetting`, `TestHybridSignature` |
| Telemetry | None to test: the server makes no connection that a user or operator did not configure (`TestOnlyTheGuardedClientMakesConnections` lists the places that connect) |
| Requests | Timeouts and size limits are tested next to the code that sets them (`TestTimeouts` in `internal/outbound`, the upload and import limits) |
| AI agents (MCP) | `TestMCPEndpointIsOffUntilAnAdminTurnsItOn`, `TestMCPAuthentication`, `TestMCPOriginBodyLimitAndMethods`, `TestMCPHostAndOriginAreValidated`, `TestMCPToolsListFollowsTheToken`, `TestMCPReadToolsKeepHiddenThingsHidden`, `TestMCPReadToolsStayInsideTheTokensBases`, `TestMCPWriteToolsFollowTheCapability`, `TestMCPSchemaAndDeleteToolsFollowTheirCapability`, `TestMCPNoToolRemovesStructure`, `TestMCPAnotherTokensChangeCannotBeUndone`, `TestMCPRefusesATokenOverItsRequestLimit`, the capability tests in `token_capabilities_test.go` and `token_grants_test.go`; the tools and the injection marking are described in [MCP.md](MCP.md) and [what is protected](admin/protection.md#5-ai-agents-and-ai-features) |
| OAuth for hosted apps | `TestOAuthIsOffUntilAnAdminTurnsItOnWithHTTPSAndMCP`, `TestOAuthAuthorizeNeverRedirectsToAnUnregisteredAddress`, `TestOAuthCodesAreSingleUseShortLivedAndBound`, `TestOAuthRefreshReplayEndsTheConnection`, `TestOAuthTokensAreBoundToThisMCPEndpoint`, `TestOAuthApproveRules`, `TestOAuthConsentShowsTheClientTruthfully`, `TestOAuthConnectionsEndWhenAccessEnds`, `TestOAuthEndpointsAreRateLimited` ([OAUTH.md](OAUTH.md)); client description documents are fetched with the guarded outbound client |
| Read-only SQL for agents | `TestSQLAttacksWritesAndDDLFail`, `TestSQLAttacksRoleChangesFail`, `TestSQLAttacksIndirectionAndCatalogSecretsFail`, `TestSQLAttacksOtherBasesReadNothing`, `TestSQLAttacksLongAndHugeStatementsAreCut`, `TestSQLAttacksSessionStateDoesNotOutliveAStatement`, and the role self-check in `sql_access_test.go` ([SQL.md](SQL.md)) |
| Personal data | `TestAnAgentWithoutTheCapabilityGetsNothingPersonal`, `TestATokenSeesPersonalDataOnlyWithTheCapability`, `TestMembersWithoutThePermissionNeverSeePersonalData`, `TestRealtimeAndSearchHonourPersonalData`, `TestWebhooksAndAutomationsCarryPersonalDataOnlyOnRequest` and `ai_personal_test.go` ([what is protected](admin/protection.md#4-personal-data)) |
| Supply chain | The CI checks listed under "CI gates" below |

### Authorisation on every route

`internal/integration/authz_matrix_test.go`, with `roles_test.go`, `tokens_test.go` and
`admin_test.go`, gives every way into the server an expected outcome and fails when one has none.

| Kind of route | Where its outcome is written | Callers tried |
|---|---|---|
| Workspace operation of the API | `roleCases` in `roles_test.go`, checked by `TestEveryEndpointIsInTheRoleMatrix` | Every role (allowed or 403), a stranger (404), tokens of each capability set, for the whole workspace and limited to a base, and a token for another base, in `token_capabilities_test.go`, and in `TestNothingLeaksBetweenWorkspaces` the owner of a different workspace (404) with a scan of every answer for the other workspace's data |
| Instance administration (`/api/v1/admin/...`) | Found from the API description by `TestAdminOperationsAreInvisibleToEveryoneButInstanceAdmins`; `TestOnlyInstanceAdminsReachTheAdminAPI` keeps its own list too | Anonymous (401), a stranger, every role, tokens and an admin's own token (404: the panel does not exist for them) |
| Account operation (the caller's own tokens, notifications, factors) | `notInTheMatrix` in `roles_test.go`, with the test that covers it | `TestAccountEndpointsActOnTheCallerOnly` shows another account cannot reach what they hold |
| Public operation (sign-in, setup, link tokens) | `publicOperations` in `authz_matrix_test.go`, with what protects it | `TestPublicOperationsNeverFailWithoutACredential`, `TestPublicRoutesRevealOnlyWhatTheirTokenNames` |
| Every protected operation | The API description itself | `TestProtectedOperationsRefuseCallersWithoutACredential`: no credential or an unknown token gets 401 |
| Route outside the API (`/healthz`, `/readyz`, `/csp-report`, `/shared/{token}`, the WebSocket, `/metrics`, `/api/` and the web app) | `nonAPIRoutes` in `authz_matrix_test.go` | `TestEveryRouteOutsideTheAPIHasAnOutcome` tries each as anonymous, a stranger, every role, both token kinds and an admin, and compares the table with `httpx.Server.Patterns()`, so a route mounted without an entry fails |

**Adding a route.** An API operation in a workspace gets a case in `roleCases`. An instance admin
operation under `/api/v1/admin/` needs nothing in the matrix (it is found automatically); add it
to the `routes` list in `TestOnlyInstanceAdminsReachTheAdminAPI`, which says so when it is missing.
A public operation goes into `publicOperations`. A route mounted with `Server.Handle` goes into
`nonAPIRoutes` under the pattern the failure message prints.

### Fuzzing

Fuzz targets sit next to the code: `FuzzBuilder` (`internal/db/sqlbuilder`), `FuzzCompileQuery`
(filter, sort and cursor parsing, `internal/records`), `FuzzParseCSV` (`internal/transfer`),
`FuzzVerifyArchive` and `FuzzEncryptedArchive` (`internal/backup`), `FuzzCompile`
(`internal/formulas`), and `FuzzParseAuthorize`, `FuzzParseTokenRequest`, `FuzzRedirectAllowed` and
`FuzzCheckMetadata` (`internal/oauth`). `scripts/fuzz.sh [time]` runs all of them and fails when a `Fuzz` function
is missing from its list. CI runs it for 20 seconds per target in the server job; the nightly
workflow (`.github/workflows/nightly.yml`) runs it for 10 minutes per target (set another time
with the workflow's input). An input that breaks a target is uploaded as an artifact; commit it
under the package's `testdata/fuzz` and it is a regression test from then on.

### Outbound requests

Every request that a user can aim goes through `internal/outbound`: webhooks and automation URL
actions. `TestOnlyTheGuardedClientMakesConnections` parses the non-test Go source and fails when a
package outside its list uses `http.DefaultClient`, `http.DefaultTransport`, builds an
`http.Client` or `http.Transport`, or dials (`net.Dial`, `tls.Dial`, `smtp.Dial`). Entries on the
list say why: an operator, not a user, chooses the target. They are:

- **Single sign-on** (`internal/auth`): the issuer and endpoints come from `DESKDB_OIDC_*` and the provider-specific settings
  settings ([`SSO.md`](SSO.md)). The client has a time limit.
- **Breached-password check** (optional, off by default): the first five hex characters of a new
  password's SHA-1 go to the Pwned Passwords range service through the guarded client
  (`internal/outbound`), as an instance admin turned on in Sign-in security
  ([`ADMIN.md`](ADMIN.md#sign-in-security-m5-s11)).
- **S3 backup endpoint** (the AWS SDK, in `internal/backup/targets`): set by an instance admin in
  the backup settings ([`BACKUP.md`](BACKUP.md)). It may point at a private address on purpose,
  for a MinIO on the local network.
- **SMTP server** (`internal/mail`): set by an instance admin or `DESKDB_SMTP_*`.
- **The command line** (`cmd/deskdb`): the local control socket, and the server's own `/healthz`
  for the container health check.

### Transport security

Every link that leaves the process is encrypted and verified by default (M5-S14): the database (a host that is not local needs `sslmode=verify-full`, [INSTALL.md](INSTALL.md#database-connection-security); compose uses TLS 1.3 with the hybrid group), e-mail (`starttls` or `tls`; plain text only by an explicit `none`), S3 and WebDAV backup targets (`https`, except loopback and the outbound allow-list), and the built-in HTTPS listener. `internal/tlsguard` parses the non-test Go source and fails when a `tls.Config` sets `InsecureSkipVerify`, a `MinVersion` below TLS 1.2, or `CurvePreferences` that do not start with `tls.X25519MLKEM768` (leaving it unset is the rule, because Go's defaults offer the hybrid groups). An exception needs a `// tlspolicy:allow <reason>` comment; there are none. The WebSocket library option `InsecureSkipVerify` in `internal/realtime` is an origin check switch of that library, not TLS, and is not matched.

### Post-quantum status and policy

Status: M5-S15. Code: `internal/tlsseen`, `internal/pqsign`, the Encryption section of the admin panel. The wording we stand behind is: **hybrid post-quantum key exchange where the other side supports it, verified in the admin scorecard.** It is not "post-quantum everywhere", and this table says where it is not.

| Area | State | What it means here |
|---|---|---|
| Already safe (symmetric) | not affected | XChaCha20-Poly1305 and AES-256 with 256-bit keys (sealed secrets, encrypted backups), SHA-256, HMAC, Argon2id: Grover's algorithm halves the effective key length, which leaves 128 bits. Nothing to change. |
| Database link in the compose files | on by default | TLS 1.3 with `X25519MLKEM768` as the only group the PostgreSQL of the compose files accepts (`ssl_groups`, S14); the app side verifies it with `DESKDB_DATABASE_REQUIRE_HYBRID=on`, which is off unless set. |
| Outbound TLS: SMTP, S3 and WebDAV targets, attachment storage, single sign-on, webhooks, automations, alert channels, the update check | on by default (offered) | Go offers `X25519MLKEM768` first; whether it is used depends on the other side. The group each connection negotiated is recorded per destination (Encryption section, scorecard row). "Require hybrid" per class refuses a connection that does not negotiate one. |
| SFTP backup targets | depends on the peer | SSH, not TLS: the key exchange (`mlkem768x25519-sha256` when the server offers it) is recorded as such; otherwise it is shown as classical. |
| Browser to DeskDB | depends on the peer, and on you | With a reverse proxy the proxy ends TLS and DeskDB cannot see the hop: the panel says so and shows the command that checks it. With the built-in HTTPS (`DESKDB_TLS`) DeskDB shows the groups browsers negotiated. |
| PostgreSQL outside the compose files | depends on the peer | PostgreSQL 18 and 19 offer no hybrid group until `ssl_groups` names one, and a Unix socket needs no network encryption. |
| Backup and audit signatures | on by default | Ed25519 plus ML-DSA-65, both must verify (see [BACKUP.md](BACKUP.md#signed-archives) and [AUDIT.md](AUDIT.md)). |
| Certificates (WebPKI), passkeys, identity-provider tokens, Sigstore signatures | not available yet | No publicly trusted post-quantum web certificate exists; passkey authenticators and OpenID Connect providers do not sign with post-quantum algorithms; Sigstore has no post-quantum signing yet. These depend on third parties. |
| Backups kept for years | not applicable | The archive is encrypted with a symmetric key; the recovery key is random and never sent over a network. Nothing that needs a post-quantum key exchange is stored in it. |

`internal/tlsguard` keeps the client side honest: no `tls.Config` may restrict the key exchange groups unless it starts with the hybrid group, and the require-hybrid policy is a `VerifyConnection` check rather than a group restriction, so a connection that fails it fails before any data is sent, with an error that names the setting.

### Stored secrets

A secret the server must read back is sealed with `internal/secrets`; one it only compares is
stored as a hash and named `*_hash`. `TestNoSecretLookingColumnIsStoredInTheClear` reads the schema
and fails for a column whose name looks like a secret (`secret`, `password`, `token`, `passphrase`,
`credential`, `api_key`, `private`, `access_key`, `signing`, `seed`, `otp`, `salt`, `verifier`) that is
neither a `*_hash`, nor on `sealedColumns`, nor on `notSecrets` with a reason.
`TestSealedColumnsHoldSealedValues` creates every kind of secret through the application and checks
the raw column: a sealed value of the current key that does not hold the plain text. The kinds are
the SMTP password, the S3 keys and the backup passphrase, webhook signing secrets (current and
previous), automation secret headers and authenticator seeds. Single sign-on client secrets are
not stored in the database: they come from the environment. The PKCE verifier of a sign-in in
progress (`sso_states.code_verifier`) is kept as it is for the few minutes the sign-in takes, and
is deleted when used.

### CI gates

All run on every pull request (`.github/workflows/ci.yml`); the scanners run in a job with no
secrets and read-only permissions, and every third-party action is pinned to a full commit SHA.
The tools that are built with `go run` are pinned to the commit of a release, and the Go checksum
database verifies them.

| Gate | What fails it |
|---|---|
| Licences, Go | `go-licenses` against the allow-list in section 4 |
| Licences, web | `scripts/check-web-licenses.mjs` reads `pnpm licenses list --json` and applies the same allow-list to what ships (`dependencies`); development tools may also carry MPL-2.0, 0BSD, BlueOak-1.0.0, Python-2.0, Unlicense and CC0-1.0. A package outside the list needs an entry with a reason and a review date in `.github/security/web-licence-exceptions.json`, and an entry that is no longer needed fails the check |
| Vulnerabilities | `govulncheck` for Go code paths; `osv-scanner` on `pnpm-lock.yaml` and `go.mod` (`go.sum` holds checksums only, and `go.mod` names every module version) |
| Image | Trivy on the built main image: high and critical findings fail |
| Secrets in the repository | `gitleaks` over the whole history |
| Dependency review | `actions/dependency-review-action` on pull requests: fails on a new or changed dependency with a moderate or higher advisory, and warns when a new dependency has an OpenSSF Scorecard below 3 |
| Static analysis | CodeQL for Go, JavaScript and TypeScript, and the workflows (`.github/workflows/codeql.yml`), on pull requests, on main and weekly |
| Workflows | `actionlint` for syntax and shell, `zizmor` for injection, excessive permissions, unpinned actions and cache poisoning |
| Waivers | Known issues may be waived only in `.github/security/osv-scanner.toml` and `.github/security/trivyignore.yaml`, each with a reason and an expiry date at most 90 days away; `scripts/check-security-ignores.mjs` fails an entry without either, and the scanners stop honouring an expired one |
| Fuzzing | The smoke run above |

`.github/workflows/scorecard.yml` runs OpenSSF Scorecard on main and weekly, publishes the result
and uploads it to code scanning, so a regression in the repository's own supply-chain practices
(unpinned actions, wide token permissions, missing branch protection) shows up as an alert. Some of its points need a second maintainer:
Code-Review counts approvals by another person, and most of Branch-Protection asks for required
approvals. With one maintainer nobody could approve, so `main` requires a pull request and green
checks instead, and those scores stay low until someone else joins.

The nightly workflow repeats the dependency scans, since a new advisory appears without a change to
the code, and runs the long fuzz.

### Dependency updates

Dependabot (`.github/dependabot.yml`) opens a weekly pull request, at most five per ecosystem,
for GitHub Actions, Go modules, npm (the pnpm workspace; Dependabot reads `pnpm-lock.yaml`) and
the Docker base images. Minor and patch updates are grouped for actions, Go and npm; a major
update arrives alone. A cooldown holds back a new release before it is proposed, so a malicious
publish that is pulled within days never reaches a pull request: seven days, and fourteen for a
major release of a Go module or an npm package. The
cooldown applies to version updates only; security updates are not delayed.

pnpm enforces its own rules at install time (`pnpm-workspace.yaml`):

- `minimumReleaseAge` (three days) with `minimumReleaseAgeStrict`: a release younger than that is
  never resolved, and the install fails instead of falling back. Dependabot's cooldown is longer,
  so its pull requests always install.
- `trustPolicy: no-downgrade`: the install fails when a version has weaker publishing trust (for
  example no provenance or trusted publishing) than earlier versions, which is what a stolen npm
  token looks like.
- `blockExoticSubdeps`: transitive dependencies may not come from git or tarball URLs.
- `strictDepBuilds` with `allowBuilds`: a dependency build script runs only when it is listed.

`.github/workflows/dependabot-auto-merge.yml` turns on auto-merge for Dependabot's patch and minor
updates, so they merge once the checks the main ruleset requires have passed. A major update, or
one whose type Dependabot does not know, waits for a person. The workflow runs on `pull_request`
only for pull requests Dependabot opened, checks out no code, and holds just `contents: write` and
`pull-requests: write`.

**Escape hatch.** For an urgent security fix newer than three days, add the exact package to
`minimumReleaseAgeExclude` in a reviewed pull request, and remove the entry once the release is
old enough. A package that fails the trust policy needs a `trustPolicyExclude` entry with an exact
`name@version` and a comment giving the reason.
