# Passkey / WebAuthn as a Login Second Factor (branch: `passkey`)

Status: **implemented** (merged to `main`). Backend (config, storage, service,
endpoints, login flow) and web UI (login second factor + Security settings) are
in place; see [Phases](#phases).

## Goal

Let a user add a **passkey** (platform authenticator / device key) and use it as
the **second factor** at login, alongside the existing TOTP authenticator app and
backup codes:

- iPhone / iPad **Face ID / Touch ID** (iCloud Keychain passkey)
- macOS **Touch ID**, Windows **Windows Hello**
- Android **fingerprint / face** (Google Password Manager)
- Hardware **security keys** (YubiKey and other FIDO2/CTAP2 keys)

All of these are served by the same **WebAuthn** browser API. There is no
per-vendor client code.

## Why passkeys are a *second* factor here — not passwordless

e2Mail's login password is **not only an IMAP credential**. It is the Argon2id
**master key that wraps the per-user DEK**:

```
users.salt + login password
        │  DeriveMasterKey()          backend/internal/crypto
        ▼
    master key ── AES-GCM unwrap ──► DEK ──► decrypts keyrings, 2FA secret,
                                             per-account IMAP/SMTP passwords
```

See `backend/internal/api/handler/auth.go:358` (`resolveCredential`) and
`backend/internal/api/handler/auth.go:522` (2FA completion path,
`completeLogin`).

Consequences:

1. The password must reach the server **before** the vault can be unlocked, so a
   passkey **cannot replace** the first step without redesigning key wrapping.
2. WebAuthn assertions prove possession of a private key; they do **not** hand the
   server a symmetric key. Truly passwordless login would require the WebAuthn
   **PRF extension** (or `largeBlob`) to derive a KEK, or storing a server-side
   copy of the DEK. Both are out of scope and have uneven browser support.

Therefore this feature keeps the existing order and only replaces the
**second** step:

```
password ──► IMAP bind (proves mail credential) ──► [ pending login ]
                                                         │
              ┌──────────────────────────────────────────┤
              ▼                                          ▼
        TOTP / backup code                        passkey assertion
              └─────────────── completeLogin() ─────────┘
```

## Decisions

| # | Decision | Choice |
|---|----------|--------|
| 1 | Role | **Second factor only** (password still required first) |
| 2 | Relationship to TOTP | **Coexist** — either method can complete login; each can be enabled/disabled independently |
| 3 | Backend library | `github.com/go-webauthn/webauthn` |
| 4 | Frontend helper | `@simplewebauthn/browser` (frontend only, not shared/mobile) |
| 5 | Relying Party config | **`WEBAUTHN_*` environment variables**; feature disabled when unset |
| 6 | Multiple passkeys per user | Yes (primary device + backup key) |
| 7 | Branch base | `main` (no `mobile/` or `shared/` on this branch) |

## WebAuthn constraints (must hold for this to work)

- **Secure context**: WebAuthn only runs over **HTTPS** (or `localhost` in dev).
  A plain-HTTP LAN deployment cannot use passkeys. Session cookies are always
  marked `Secure`; TLS may be terminated by a reverse proxy.
- **RP ID**: must be a **registrable-domain suffix of the page origin** and must
  match exactly, e.g. origin `https://mail.example.com` → RP ID
  `mail.example.com` (or `example.com`). It cannot be an IP address.
- **Changing the RP ID / domain invalidates existing passkeys.** The user must
  re-register after a domain move.
- Passkey creation normally prompts for **user verification** (Face ID / PIN /
  fingerprint). We request `userVerification: "preferred"` and do not require it,
  so security keys without a PIN still work as a second factor.

## Authenticator types (what actually holds the passkey)

WebAuthn works with any of these; the browser/OS decides which are offered.

| Type | Examples | Notes |
|------|----------|-------|
| On-device platform authenticator | Windows Hello, macOS/iOS Touch ID / Face ID (iCloud Keychain), Android screen lock | Bound to the device; may sync within the **same ecosystem** |
| Password-manager platform authenticator | **Google Password Manager** (Chrome/Edge on Windows/macOS/**Linux**/ChromeOS) | Cloud-synced, E2E encrypted; on **Linux this is the only platform authenticator**; needs a signed-in Google account + a **GPM PIN** |
| Roaming security key | YubiKey / other FIDO2+CTAP2 keys | USB / NFC / BLE; needs no OS platform support |
| Cross-device (hybrid / caBLE) | A phone used as the authenticator via QR | Requires **BLE on both devices** (see below) |

## Environment limitations (root cause of "No passkeys available")

A WebAuthn ceremony needs at least one **usable authenticator on the machine
running the browser**. Several environments have none — this is not an e2Mail
bug, it is how the platform is configured. When none is available the browser
shows *"No passkeys available — There aren't any passkeys for &lt;rp&gt; on this
device"*.

### Linux desktops

- Linux has **no OS-level on-device platform authenticator** (no Windows
  Hello / Touch ID equivalent). Google's own support matrix lists `On-device`
  as unsupported on Linux.
- **Google Chrome** provides **GPM** as the platform authenticator on Linux. It
  requires being **signed in to a Google account**; the first passkey created on
  desktop asks for a **GPM PIN** (or an Android device screen lock).
- **Chromium** (the open-source build) has **no GPM / Google Sync integration**,
  so on Linux it has **no platform authenticator at all** — only security keys
  and phone hybrid.
- Chrome's profile secret uses gnome-keyring/libsecret or KWallet; a container
  without a keyring daemon + D-Bus falls back to `--password-store=basic`. That
  weakens local profile encryption but does not by itself add/remove
  authenticators.

### Cross-device (phone) / QR code

- The **QR code only starts** the ceremony. The desktop then performs an
  **encrypted BLE advertisement + handshake** with the phone; the CTAP data
  itself travels over an encrypted WebSocket tunnel (CTAP 2.2). BLE is used for
  **proximity + handshake**, not as the data channel.
- **BLE is required on both the desktop and the phone.** If either has no
  Bluetooth adapter, the flow cannot complete — **the QR code alone is not
  enough**.
- CTAP 2.3 adds BLE as an optional *data* channel; it still requires BLE.
- Chromium: without a BLE adapter the QR/phone option is not offered (or
  dead-ends), leaving only a security key.

### Cloud containers / remote desktops (e.g. LinuxServer **webtop** / KasmVNC)

- Webtop streams an XFCE desktop to your browser, so the WebAuthn call runs in
  the **container's Chromium**, not in your local browser.
- KasmVNC does **no WebAuthn redirection** — your local Face ID / fingerprint /
  security key cannot be used inside the session.
- Cloud containers normally have **no Bluetooth and no USB passthrough**, so
  neither hybrid/phone nor a USB security key is available.
- Chromium has no GPM → **no usable authenticator**.
- The only options inside such a session are: install **Google Chrome + sign in
  to Google (GPM)**, or use **TOTP / backup codes**.
- Contrast: Citrix, Azure Virtual Desktop and Windows 365 support **WebAuthn
  redirection** (RDP `redirectwebauthn`) which forwards the ceremony to the
  local device. KasmVNC/webtop does not.

### "Turn off my phone's Bluetooth" — what actually breaks

Only the cross-device path breaks; a passkey that is already available locally
keeps working:

| Where the passkey lives | Login on a Windows/other desktop | Needs phone BLE? |
|-------------------------|----------------------------------|:---------------:|
| Google Password Manager (Chrome/Edge signed in) | Works (cloud-synced) | No |
| iCloud Keychain (via **iCloud for Windows**) | Works | No |
| Windows Hello / on-device passkey | Works | No |
| Phone as a roaming authenticator (QR / hybrid) | Requires the phone every time | **Yes** |

Android can also act as a **USB** authenticator (no BLE) over a cable; iPhone
has no such USB mode.

## Backend design

### 1. Config — `backend/internal/config/config.go`

Add `WebAuthn *WebAuthnConfig` to `ServerConfig` (`config.go:11`) with a
nil-safe `Ready()`:

| Env var | Meaning | Example |
|---------|---------|---------|
| `WEBAUTHN_RP_ID` | Relying Party ID | `mail.example.com` |
| `WEBAUTHN_RP_ORIGINS` | Comma-separated allowed origins | `https://mail.example.com` |
| `WEBAUTHN_RP_NAME` | Display name in the OS prompt | `e2Mail` (default) |

`Ready()` returns true only when `RPID != ""` **and** at least one origin is set.
When not ready, all passkey endpoints return `403` and the UI hides the feature
(same pattern as `LDAPConfig.Ready()` at `config.go:55`).

### 2. Storage — `backend/internal/storage/sqlite.go`

New table appended to the `schema` constant (`CREATE TABLE IF NOT EXISTS`, so it
applies to existing databases on next boot; `PRAGMA user_version` stays `2`):

```sql
CREATE TABLE IF NOT EXISTS webauthn_credentials (
  owner_id        TEXT NOT NULL,          -- blind index: crypto.OwnerID(email)
  credential_id   TEXT NOT NULL PRIMARY KEY, -- base64url; lookup only, not secret
  name            TEXT NOT NULL DEFAULT '',  -- user label, e.g. "iPhone Face ID"
  credential_json TEXT NOT NULL,          -- serialized webauthn.Credential (public data)
  created_at      INTEGER NOT NULL,
  last_used_at    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_webauthn_owner ON webauthn_credentials(owner_id);
```

The **private key never leaves the authenticator**; only public data is stored.
`credential_json` holds the full `webauthn.Credential` record (ID, public key,
`Flags`, sign count, transports, AAGUID, attestation). The `Flags` and sign count
are **required** for assertion verification — the library rejects a login when the
`BackupEligible` flag is inconsistent, and detects cloned authenticators via a
non-increasing sign count — so the whole record must round-trip.

`credential_json` is **not** DEK-wrapped on purpose: it must be read to verify the
second factor, which happens *before* the password unwraps the DEK. It contains
only public data. The storage layer treats it as an opaque JSON string; the
`auth/webauthn` service does the marshal/unmarshal.

`Store` interface additions (`sqlite.go:109`):

```go
ListWebAuthnCredentials(ownerEmail string) ([]WebAuthnCredential, error)
GetWebAuthnCredential(ownerEmail, credentialID string) (*WebAuthnCredential, error)
CreateWebAuthnCredential(c *WebAuthnCredential) error
UpdateWebAuthnCredential(ownerEmail, credentialID, credentialJSON string) error
RenameWebAuthnCredential(ownerEmail, credentialID, name string) error
DeleteWebAuthnCredential(ownerEmail, credentialID string) (int64, error)
CountWebAuthnCredentials(ownerEmail string) (int, error)
```

### 3. Service — `backend/internal/auth/webauthn.go` (new)

- Wraps `webauthn.WebAuthn` (built from the config's RP ID / origins / name).
- A **ceremony store** for in-flight challenges, modeled on
  `PendingLoginStore` (`backend/internal/auth/pending.go`): an in-memory TTL map
  keyed by a `uuid` challenge id holding `webauthn.SessionData`. Separate stores
  (or one namespaced store) for registration and login assertions.

### 4. API — `backend/internal/api/handler/webauthn.go` (new)

Registration / management (**protected**, registered in the group at
`backend/internal/api/router.go:54`):

| Method | Path | Purpose |
|--------|------|---------|
| `GET` | `/api/2fa/webauthn` | List the user's credentials (+ count) |
| `POST` | `/api/2fa/webauthn/register/begin` | Return `PublicKeyCredentialCreationOptions` |
| `POST` | `/api/2fa/webauthn/register/finish` | Verify attestation, store public key |
| `PATCH` | `/api/2fa/webauthn/{id}` | Rename a credential |
| `DELETE` | `/api/2fa/webauthn/{id}` | Remove a credential |

Login (**public**, next to `router.go:46`):

| Method | Path | Purpose |
|--------|------|---------|
| `POST` | `/api/auth/webauthn/begin` | Body `{ challenge }` (pending-login id) → assertion options with `allowCredentials` for that user |
| `POST` | `/api/auth/webauthn/verify` | Body `{ challenge, assertion }` → on success call `completeLogin()` (`auth.go:519`) |

### 5. Login-flow changes

- `auth.go:256`: the `requires2fa` branch currently triggers on
  `GetTwoFA(email) != nil`. Extend it to also trigger when
  `CountWebAuthnCredentials(email) > 0`, so a passkey-only user still gets a
  second step.
- `LoginResponse` (`auth.go:178`) gains `methods []string` (e.g.
  `["totp","webauthn"]`). `requires2fa` and `challenge` stay for backward
  compatibility.
- `completeLogin()` is reused unchanged — the pending login already holds the
  password needed to unwrap the DEK.
- `/api/2fa/status` (`auth2fa.go:52`) gains `webauthnEnabled` + `passkeyCount`;
  onboarding (`Require2FA`) treats a registered passkey as satisfying the 2FA
  requirement.

### 6. Security

- Origin / RP ID are validated by `go-webauthn` from the configured values — we
  **never** trust the request `Host` / `X-Forwarded-*` to pick the RP ID.
- The passkey verify endpoint reuses the existing rate limiter
  (`pwLimiter`, `backend/internal/auth/attempts.go`), like `Verify2FA`
  (`auth.go:105`).
- **Sign counter**: `go-webauthn` sets `Authenticator.CloneWarning` when the
  assertion counter does not advance (the "possible cloned authenticator"
  signal) and the updated record is written back. It does **not** reject the
  ceremony, and we do not reject on it either: many synced platform passkeys
  always report `signCount = 0`, so hard-rejecting would lock out legitimate
  users. Treat `CloneWarning` as an audit signal, not a gate.
- Completing with **any** enabled method (TOTP, backup code, or passkey) is
  accepted, which is standard multi-factor behaviour and keeps backup codes as a
  fallback.
- CSRF posture is unchanged: `HttpOnly` session cookie + `SameSite=Lax`
  (`auth.go:76`), and WebAuthn binds the ceremony to the origin.
- Passkey **management** endpoints (`register/begin`, `DELETE /2fa/webauthn/{id}`)
  require a step-up confirmation: the body must carry
  `{ "password": "<login password>" }`. The backend unwraps the DEK with
  Argon2id (same path as login) and rate-limits failures via `pwLimiter`
  (`stepup:ip:` / `stepup:email:`). This stops a hijacked session from quietly
  adding a persistent passkey or removing the user's existing ones.

## Frontend design

No `shared/` package on this branch — changes are web-only.

- `frontend/package.json`: add `@simplewebauthn/browser`.
- `frontend/src/types/api.ts`: add `WebAuthnCredential`, begin/finish request and
  response types, and `LoginResponse.methods`.
- `frontend/src/api/2fa.ts`: `webauthnApi` — thin wrappers over `request()` from
  `frontend/src/api/client.ts`; the actual `navigator.credentials` call happens
  in the component via `startRegistration()` / `startAuthentication()`.
- `frontend/src/components/auth/LoginForm.tsx`: in the 2FA step add a
  **“Use Face ID / device key”** button next to the 6-digit field. Guard with a
  `window.PublicKeyCredential` capability check; hide the button on unsupported
  browsers. TOTP + backup code remain the fallback.
- `frontend/src/components/mail/SecurityTab.tsx`: new **Passkeys** section
  (register, list, rename, delete) alongside the existing TOTP UI, each
  independently enable/disable.
- `frontend/src/i18n/locales/{en,zh-Hant}.ts`: new strings.
- Responsive: all new UI must be verified on a mobile viewport (per `AGENTS.md`),
  with touch-friendly targets and no hover-only affordances.

## Environment / deployment

`.env.example` and `docker-compose.yml` comments (and the `README.md` env table):

```dotenv
# Passkey / WebAuthn second factor (leave unset to disable)
# Must be HTTPS and the RP ID must match the origin's registrable domain.
WEBAUTHN_RP_ID=mail.example.com
WEBAUTHN_RP_ORIGINS=https://mail.example.com
WEBAUTHN_RP_NAME=e2Mail
```

## Testing

- **Backend end-to-end**: `internal/api/handler/webauthn_e2e_test.go` drives a full
  **register → login** ceremony through the real HTTP handlers using
  [`descope/virtualwebauthn`](https://github.com/descope/virtualwebauthn) as a
  virtual authenticator (`TestWebAuthnE2ERegisterThenLogin`), plus a
  single-use / unknown-challenge guard test. This validates the
  `go-webauthn` ↔ standard WebAuthn JSON round-trip without a browser.
- **Backend unit**: config `Ready()` gating; storage CRUD + owner isolation;
  ceremony store single-use/TTL; handler input validation.
- **Frontend**: `LoginForm` passkey button render + capability fallback;
  `SecurityTab` list/register/delete; run `npm run test` and `npm run typecheck`.
- **Manual**: iPhone Safari (Face ID), Android Chrome, Windows Hello, and a
  YubiKey across a real HTTPS origin.
- **Gates before push**: `go test ./... -race`, `golangci-lint run ./...` in
  `backend/`, and the frontend Vitest suite.

## Phases

- **P1 — foundation**: `WEBAUTHN_*` config + `Ready()`; `webauthn_credentials`
  table + `Store` CRUD (+ tests).
- **P2 — registration**: `go-webauthn` service + ceremony store; register
  begin/finish, list, rename, delete endpoints; `SecurityTab` passkey UI; i18n.
- **P3 — login**: `/api/auth/webauthn/begin` + `/verify`; `methods` on
  `LoginResponse`; `LoginForm` passkey button and capability fallback.
- **P4 — hardening & docs**: sign-counter write-back, rate-limit wiring,
  onboarding/`2fa/status` integration, README/`.env.example`/`docker-compose`
  updates, manual device matrix.

## Open questions / risks

- **HTTPS is mandatory**; a plain-HTTP deployment simply cannot use passkeys.
- **RP ID is bound to the domain** — moving domains forces re-registration.
- `go-webauthn` version must be confirmed compatible with Go 1.26 (`go get`
  verifies this in P1). **Verified: `github.com/go-webauthn/webauthn v0.18.1`
  builds on Go 1.26.**
- Whether a passkey-only user (no TOTP) should still receive backup codes —
  recommended: yes, keep the existing backup-code flow.
- **Environments with no usable authenticator** (e.g. Linux Chromium, cloud
  containers/VDI without BLE/USB/WebAuthn redirection) cannot use passkeys at
  all — see [Environment limitations](#environment-limitations-root-cause-of-no-passkeys-available).
  Such users must fall back to TOTP / backup codes or install Google Chrome and
  sign in to Google (GPM).

## References

- `backend/internal/api/handler/auth.go:192` — `Login`
- `backend/internal/api/handler/auth.go:256` — 2FA trigger / pending login
- `backend/internal/api/handler/auth.go:358` — `resolveCredential` (DEK wrap)
- `backend/internal/api/handler/auth.go:519` — `completeLogin`
- `backend/internal/api/handler/auth2fa.go` — TOTP setup/enable/disable/backup
- `backend/internal/auth/{totp.go,pending.go,attempts.go}` — 2FA primitives
- `backend/internal/storage/sqlite.go:169` — `users` (wrapped DEK)
- `backend/internal/storage/sqlite.go:178` — `two_fa`
- `backend/internal/config/config.go:11` — `ServerConfig`
- `backend/internal/api/router.go:46` — public auth routes
- `backend/internal/api/router.go:62` — protected `2fa/*` routes
- `backend/internal/api/middleware/auth.go` — session / DEK middleware
- `frontend/src/components/auth/LoginForm.tsx` — 2FA step UI
- `frontend/src/components/mail/SecurityTab.tsx` — security settings UI
- `frontend/src/api/2fa.ts`, `frontend/src/api/client.ts` — API layer
- `frontend/src/types/api.ts:141` — `LoginResponse`
- `docs/LDAP.md` — precedent for a login/credential feature on its own branch
