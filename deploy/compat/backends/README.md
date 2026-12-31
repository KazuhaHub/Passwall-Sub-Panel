# Isolated third-party backends

`third-party.sh` starts a real 3X-UI and a real S-UI panel in containers, mints a
credential for each, seeds what the tests need, and prints the environment those
tests read.

```bash
deploy/compat/backends/third-party.sh up     # pull, run, wait, mint, seed
eval "$(deploy/compat/backends/third-party.sh env)"
node deploy/compat/check-go-results.mjs --profile third-party-3xui-live \
  --input evidence/3xui.jsonl --go-exit-code "$code" --output evidence/3xui.json
deploy/compat/backends/third-party.sh down   # removes only this case's containers
```

Measured on `ghcr.io/mhsanaei/3x-ui:3.8.5` (Xray 26.9.9) and
`ghcr.io/alireza0/s-ui:v1.6.6`, from an empty host:

The current S-UI review is **1.7.2** (2026-12-29), after **1.7.0** and **1.7.1**
(2026-12-26). All three used the official linux/amd64 release archives run natively
(the review host could not pull the image layers); the official
`ghcr.io/alireza0/s-ui:v1.7.2` image pinned in CI carries the same tag and is exercised
by `third-party-isolated`. See
[S-UI 1.7.2 evidence](../../../docs/compat/evidence/s-ui-1.7.2.json),
[S-UI 1.7.0 evidence](../../../docs/compat/evidence/s-ui-1.7.0.json) and
[S-UI 1.7.1 evidence](../../../docs/compat/evidence/s-ui-1.7.1.json). The previous
review, 1.6.11, used an upstream source build
([evidence](../../../docs/compat/evidence/s-ui-1.6.11.json)).

`env` prints `export` statements, because the documented way to consume it is
`eval` and the consumer is a **child** process: `go test` inherits the exported
environment only, so a bare `NAME=value` would set a shell variable, leave every
test to SKIP for want of a variable, and pass any check the evaluating shell
could make about itself. Values are quoted with `%q` — a token or a path is
data, and evaluated unquoted a space word-splits it and a `$(...)` runs.
`third-party_env.test.mjs` asserts both properties from a child process, and the
workflow re-checks them with `printenv`, which is a child too.

| Suite | Pass | N/A | Fail |
| --- | --- | --- | --- |
| 3X-UI adapter | 10 | 2 | 0 |
| S-UI adapter | 1 | 0 | 0 |

CI pins the current tested ceilings recorded separately in
`docs/compat/3x-ui-v4.json` and `docs/compat/sui-v4.json`. The historical container
measurement above used 3X-UI 3.8.5; the 3.9.0 review used the official Windows
release, and the **3.10.0** review ran the pinned Linux container end to end —
all three passed the same nine required adapter tests, with the two fail2ban
probes N/A. See [the review](../../../docs/3xui-compat.md) and
[structured evidence](../../../docs/compat/evidence/3x-ui-3.10.0.json).
The current 3.10.2 review used the official Windows release and the same nine required adapter tests, plus supplementary SS-2022 and lifecycle probes. See [3.10.2 evidence](../../../docs/compat/evidence/3x-ui-3.10.2.json). The 3.10.2 Linux container pin moves with the ceiling and is exercised by CI.

The **3.11.0** review used an upstream SOURCE build rather than a container or a
release archive, because the bundled Xray 26.10.21 has no darwin build and there
was no local container runtime. That is worth knowing before reading its
evidence: no test depends on the core, so the nine required adapter tests passed
against a panel whose `xrayState` was `error` for the whole run, and the Linux
container pin (which does carry a working core) moves with the ceiling. CI did
not actually exercise it at first: the job was skipped on the #302 PR and then
failed on every main commit (see the random-first-user item below). The first
passing run against the pinned digest was workflow run 43377699643. See [3.11.0 evidence](../../../docs/compat/evidence/3x-ui-3.11.0.json).

The current **3.13.5** review (2026-12-31) ran the official v3.13.5 linux/amd64 release
archive the same way, with all ten required tests passing, and the pinned
`ghcr.io/mhsanaei/3x-ui:v3.13.5` image is exercised by `third-party-isolated`; see
[3.13.5 evidence](../../../docs/compat/evidence/3x-ui-3.13.5.json). The **3.13.0** review ran the official v3.13.0 linux/amd64 release archive
natively, seeded with the same requests this launcher sends, because the review host
could not pull the image layers; the pinned `ghcr.io/mhsanaei/3x-ui:v3.13.0` image is
exercised by `third-party-isolated`. All ten required adapter tests passed and the two
fail2ban probes are N/A; `TestLive_XUISurface` ran with `PSP_LIVE_XUI_NO_GITHUB=1`
because that host cannot reach api.github.com. See
[3.13.0 evidence](../../../docs/compat/evidence/3x-ui-3.13.0.json). The previous review,
3.12.0, ran the official container through this launcher
([evidence](../../../docs/compat/evidence/3x-ui-3.12.0.json)).

## The two probes that skip, and why a waiver has to be REQUIRED to count

The fail2ban probes need a fail2ban endpoint the panel image does not run, so
they skip. They are declared `notApplicable` in `profiles-third-party.json` with
a reason, so they are reported **N/A and never counted as coverage** — the
alternative, leaving them to skip, is indistinguishable from a pass to anything
reading the exit code, which is the failure `check-go-results.mjs` exists to
prevent.

**They must be listed in `required` as well as waived**, and that is not
redundant. A waiver only attaches to an item the profile already requires
(`if (!expected.has(name)) continue`); waived-but-not-required is inert, so
nothing reports as N/A and the skipped test instead reports as **unexpected** —
which fails the run when it is top-level. While the launcher exported nothing,
every test skipped and the run failed as `skip`, which hid this; the moment the
environment reached `go test`, the same profile produced `unexpected-test`.
`deploy/compat/profiles.test.mjs` holds that invariant over every shipped
profile, because the validator cannot: its own reasoning — an ignored waiver
leaves "the item still required" — holds only when the name is a typo of a
required one, not when the item is absent from `required` altogether.

## Things the images do not tell you

Each of these cost a run to find, and each produces a failure that reads like a
broken adapter rather than a missing setup step.

- **3X-UI 3.8.x keeps API tokens in a dedicated `api_tokens` table** (name,
  scope, expiry) and only shows the plaintext once, so the token has to be
  created through the panel — which means a cookie session *and* the
  `X-CSRF-Token` header, because the login POST now refuses without it. Inserting
  a row directly does not work: the stored value is not the presented one.
- **3X-UI 3.11.0 seeds a random first user** (`database.EnsureFirstUser`; the
  credentials appear once in its log) instead of admin/admin. `up` therefore sets
  admin/admin through the panel's own `x-ui setting -username -password` before
  logging in. Without it the login is refused with HTTP 200 and
  `success:false`, the token request answers an unauthenticated empty 404, and
  the launcher dies on a `JSONDecodeError`. That is how this job failed on every
  main commit from #302 until the fix.
- **The shared-client tests skip below two inbounds.** A fresh panel has none, so
  the launcher seeds two. Without them five tests report SKIP and the suite still
  exits 0.
- **The traffic-floor matrix needs `PSP_LIVE_XUI_DB` and a writable DIRECTORY**,
  not just a writable file: it seeds usage straight into the panel's SQLite, and
  SQLite creates its journal beside the file. The panel runs as its own root, so
  both belong to uid 0 and `up` hands the folder to the invoking user — without
  that, the open fails as `unable to open database file: out of memory (14)`,
  which reads like a corrupt database rather than a permission on the folder.
  This went unnoticed because the only runs that had ever reached the tests were
  from a root shell, where the folder was writable anyway.
- **S-UI serves the panel under a configurable `webPath`** — `/app/` on a fresh
  install — so the API is at `/app/apiv2/...`. The launcher reads the value out of
  the database rather than assuming it, and waits on the real base: the bare
  origin 404s however healthy the panel is.
- **S-UI's `tokens.expiry` is in seconds**, where PSP's own expiry fields are
  milliseconds. `0` means no expiry.

## Scope

- The panels are pinned by the caller through `PSP_LIVE_3XUI_IMAGE` /
  `PSP_LIVE_SUI_IMAGE`. Nothing here chooses a version, and nothing writes to
  `docs/compat/3x-ui-v4.json` — that file is a record of what a human verified.
  In CI the caller is `.github/workflows/third-party.yml`, run weekly by
  `watch.yml` and before every release tag by `release.yml` (not on a push),
  which defaults both to the recorded ceilings (`max_tested_xui`,
  `max_tested_sui`) as `tag@sha256:digest` and writes what actually ran to
  `evidence/images.txt`. Raising a ceiling means moving its image in the same
  change; `deploy/test_workflow_test.mjs` fails when the two disagree. Whether
  upstream has shipped past the ceiling is the `compat` job's question
  in `watch.yml`, not this job's.
- `down` removes this case's containers only. It never prunes globally.
- The runtime is discovered (`docker`, `nerdctl`, `podman`) with `sudo` added only
  when the runtime cannot be reached without it.
- This is a **surface** check. It says the adapter talks to a real panel
  correctly; it does not say a subscription rendered by PSP connects through a
  real core, which is a different evidence type and a different task.
