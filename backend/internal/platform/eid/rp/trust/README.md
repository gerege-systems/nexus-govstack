# e-ID trust store (copied from ca-eidmongolia-mn `pki/chain/`)

The relying-party client verifies every approved session's certificate chain
against these anchors before it believes `endResult == "OK"`. The source of
truth is `pki/chain/` in the CA repository (`gerege-systems`/GitLab
`products/gerege-line/eid/ca-eidmongolia-mn`); copy from there, never edit here.

- `01-mongolian-national-root-ca.pem` — the only trust anchor (CITA national root).
- `02-mongolian-national-issuing-ca-mddc.pem` → `03-gerege-issuing-ca.pem` —
  intermediates: MDDC national issuing CA → Gerege Issuing CA (Luna K7).
- `04-eid-mongolia-issuing-ca.pem` — e-ID Mongolia Issuing CA, the issuer of
  every citizen AUTH/SIGN certificate (SKI
  `b8a37f2c64ad677912db7d9e34f246358a2fb909`). Re-issued 2026-09-26 by 03 with
  the same key and subject, corrected AIA/CDP (serial `5886A0F1…`).
- `05-eid-mongolia-org-issuing-ca.pem` — e-ID Mongolia Organization Issuing CA
  (RP mTLS, e-seal, organisation representatives), re-issued the same day.
  It chains, but it is **not** a citizen sign-in issuer: `verify.go` admits a
  certificate only when the CA directly above it is in the citizen-issuer
  allowlist (default: 04's SKI; `EID_CITIZEN_ISSUER_SKIS` overrides).

The pre-national self-signed issuing CAs and the DPoD-era (2026-07-28) 04/05
were retired 2026-09-26: the CA's database had no live certificate issued
under any of them, so nothing chains through them any more.

Extra anchors for a staging CA: `EID_ROOT_CA_PEM` (inline, `\n` escaped) or
`EID_ROOT_CA_FILE`, together with that CA's citizen issuer in
`EID_CITIZEN_ISSUER_SKIS`.
