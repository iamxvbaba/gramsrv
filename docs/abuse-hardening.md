# Abuse hardening

This document describes the content-safety features added in response to a
security report about client-side encrypted media, frozen accounts and bot
uploads. It is operator-facing: every behaviour below is a configurable policy.

## Threat

MTProto uploads are opaque to the server. A modified client can encrypt photos
and videos on the device and upload the ciphertext as a valid-looking document,
so the operator only ever sees blobs; thumbnails and previews reveal nothing.
The same tool exchanges public keys and join proofs as ordinary chat text. Bots
owned by the group can upload through the Bot API, and a frozen account that
keeps read access can keep consuming the shared material.

Blocking "unofficial clients" does not work: MTProto is open and a modded client
is indistinguishable from a real one. The measures below target behaviour and
content structure, not client identity.

## Configuration

| Variable | Values | Default | Meaning |
| --- | --- | --- | --- |
| `TELESRV_FROZEN_ACCOUNT_POLICY` | `ban` \| `readonly` | `ban` | `ban` refuses every login path and every RPC for a frozen account; `readonly` keeps the Telegram-style read-only freeze. |
| `TELESRV_STORAGE_OPAQUE_UPLOAD_POLICY` | `block` \| `log` \| `off` | `log` | Uploads with no recognized structure that look random (client-side ciphertext). `block` returns `MEDIA_INVALID`. |
| `TELESRV_STORAGE_ENCRYPTED_CONTAINER_POLICY` | `block` \| `log` \| `off` | `log` | Recognized encrypted containers (password-protected archives, openssl/age/PGP/KeePass). Flagged by default, not blocked. |
| `TELESRV_CHAT_TEXT_POLICY` | `block` \| `log` \| `off` | `block` | Plain message text carrying encryption-tool markers or bare public keys. |
| `TELESRV_CONTENT_POLICY_AUTO_REPORT` | bool | `true` | File automatic moderation reports for blocked content-policy hits. |

## Frozen accounts

Under the default `ban` policy, an admin freeze is enforced end to end:

- Every login path is refused with `PHONE_NUMBER_BANNED`: `auth.sendCode`,
  `auth.signIn`, email sign-in, QR login (`auth.acceptLoginToken`) and passkey
  login.
- Every authorized RPC is refused with `USER_DEACTIVATED_BAN`; only
  `auth.logOut` is allowed, so a client can clear its local state.
- `auth.importBotAuthorization` refuses a bot whose owner is frozen.
- The Bot API returns `401 BOT_BANNED` if the bot or its owner is frozen. A
  freeze-lookup failure returns `500`, never a false `401`.
- An admin freeze cascades to the bots the user owns, tagged with the reason
  prefix `owner frozen: <id>:`. Unfreezing lifts only those cascaded freezes, so
  a bot that was frozen directly is unaffected.

`readonly` preserves the historical behaviour in which a frozen account can
still read. The Bot API applies the same split: read methods (`getMe`,
`getUpdates`, `getChat*`, `getFile`, and the other read-only getters) remain
available, while every write method returns `401 BOT_BANNED`.

## Upload content inspection

`internal/app/files/content_inspect.go` classifies the leading bytes of every
assembled upload before it is committed, on all storing paths:
`CreateDocumentFromUpload`, `CreateDocumentFromBytes` (Bot API, inline results,
external URL fetch), message photos, avatars and animated avatars.

1. **Hard indicators** are always blocked.
2. **Format-aware validation** checks that a file is structurally what its magic
   bytes claim: zip (central directory + encryption flag), 7z, rar, gzip,
   bzip2, xz, JPEG, PNG, GIF, WebP, WAV, BMP, TIFF, PDF, ISO-BMFF (mp4/mov box
   walk), EBML (mkv/webm), Ogg CRC, MP3 frame chain, FLAC, plus weaker checks
   for PE, ELF, dex, cab, OLE, fonts and ar.
3. **Statistical fallback** for unrecognized bytes: a sample counts as random
   only if Shannon entropy is at the sample-size-corrected maximum (within
   `0.01`) *and* the chi-square over the 256 byte values is `<= 350`. The sample
   is the first 64 KB, with a 4 KB floor.
4. **Fake headers** (`PK\x03\x04` followed by random bytes) fail validation and
   are then found random, so they are blocked.
5. **Broken but real containers are not blocked**: a malformed container only
   blocks when its body is also random, so a genuinely corrupt media file is
   never rejected.

Document thumbnails have trailing bytes after the end-of-image marker stripped
and must decode as an image. Photos and avatars are re-encoded into storage
renditions, so their trailers are removed as a side effect.

## Chat text

Plain message bodies, media captions, forwarded bodies and inline bot results
(MTProto `messages.sendMessage`, `messages.editMessage`, `messages.sendMedia`,
`messages.sendMultiMedia`, `messages.forwardMessages` and
`messages.setInlineBotResults`, plus the Bot API equivalents) are classified:

- **Blocked** (`MESSAGE_CONTENT_BLOCKED`): the encryption-tool markers and bare
  base64 SubjectPublicKeyInfo keys (P-256/384/521, secp256k1, X25519, Ed25519,
  X448, Ed448, RSA).
- **Logged only**: PEM/PGP armored keys and messages dominated by opaque tokens
  (>= 40 characters, >= 2 character classes, entropy >= 4.2, not a URL).

## Automatic moderation reports

When `TELESRV_CONTENT_POLICY_AUTO_REPORT` is on, a blocked hit files a report
into the normal moderation queue immediately; otherwise three flagged hits are
needed. At most one report per user per 24 hours is filed. A human reviews every
report.

## Dry-run before enforcing

`go run ./cmd/content-scan [flags] <blob dir>` runs the same inspector over an
existing blob directory and prints a summary plus one line per hit. It never
modifies or deletes anything.

```
go run ./cmd/content-scan -json data/blobs
```

Run this against real storage before switching `TELESRV_STORAGE_OPAQUE_UPLOAD_POLICY`
from `log` to `block`.

## Known limits

- Secret chats are end-to-end by design and cannot be inspected; only user
  reports and behavioural signals apply.
- Keys exchanged out of band, steganography inside valid media, and links to
  external file hosts can only be flagged, not stopped.
- A forward (or an inline result) is classified when it is sent, so a body that
  was stored before the policy was enabled is only caught when it is forwarded
  again, not retroactively.
- Forwards are not re-inspected: a forwarded message references an
  already-stored message and the policy ran when it was first sent.
- Files under 4 KB are not checked statistically.
- Hash matching of unencrypted media against known-CSAM databases requires each
  operator to apply to the provider.
