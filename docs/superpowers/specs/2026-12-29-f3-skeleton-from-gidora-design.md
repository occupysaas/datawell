# F3: Server and app skeleton

Status: approved by the maintainer (2026-12-29). This page is both spec and plan.

## Intent

Start DataWell, sign in and see an empty app, on a foundation that already works in the suite.

## Approaches

1. **Copy Whisperwell's skeleton (picked).** It was cut from Gidora on the same day, with the accounts, groups, single sign-on, email, files and languages that the brief asks for.
2. **Copy from Gidora directly.** Released code, but it repeats that trimming: over 100 migrations and about 40 packages.
3. **Copy SereneHR's skeleton.** Merged, but without groups and files, and with five languages.

[siblings.md](../../siblings.md) records the commits and the parts.

## Decisions

- **Packages:** everything in Whisperwell's skeleton. Its documents stay behind, and nothing from Zulip comes along.
- **DataWell's own operations** are under `/datawell/1/`. `/api/` stays free for the compatible API (F5), and unknown paths below it answer 404 in JSON.
- **People and groups have numeric ids.**
- **Parts that need a design of their own,** because this product runs people's code: the runner (K1), notebook output (B2), and keys for runs (A1 and K1). Until then [the rules for user code](../../user-code.md) hold.
- **The database gets a network of its own** in `compose.yaml`, so environments can't reach it.
- **The main menu** has notebooks, SQL editor, jobs and catalog. Each opens an empty page until its item is built.

## Steps

1. Copy at one commit and rename.
2. Menu, empty pages and their texts in the five required languages. The other 26 show English for the new texts.
3. The network, and a check that another network can't reach the database.
4. Documents, and a check for words left over from the source projects.

## Tests

The copied tests: sessions, tokens, requests from other sites, limits on wrong passwords, forged provider answers, files and email. Browser tests at two widths, light and dark, in English, German and Hebrew. Sign-in through ZeroAuthy. The image, built, started with `compose.yaml`, signed in to and restarted.

## Known gaps

- No roles beyond "administrator or not": A1.
- No release pipeline or weekly security check: L1.
- No SCIM, avatars or live updates.
