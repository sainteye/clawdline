# Bot request card acceptance data

Use this tool from a checkout matching the dev daemon's Bot schema. It lives
under `tools/` so the dev fixture stays out of the shipped CLI and HTTP API.

Run `seed` and `clear` only against a dedicated dev or test state directory.
Never use stable or real user data, including the state directory shared by
a regular dev install and the stable release. Start a separate daemon on a
test port with a new, empty `CLAWDLINE_NEXT_DIR` named `clawdline-next-fixture`
and a separate, empty `HOME`. Before opening SQLite, the tool resolves directory
symlinks, requires that exact directory name, and rejects a symlink at the
database file.

In one test Project on that source, create these two dedicated Bots using the
usual Bots create form.

- `【驗收測試】交辦卡主要持有者`
- `【驗收測試】交辦卡另一位持有者`

Find the source machine ID and both Bot IDs in
`GET /v1/project-assistants/status` and
`GET /v1/project-assistants?machine_id=<machine-id>&query=&cursor=&page_size=20`
on the authenticated dev source. Set the shell variables below to the
corresponding IDs and the dev daemon's absolute state directory.

```sh
go run ./tools/bot-request-fixture \
  -state-dir "$fixture_state_dir" -machine "$fixture_machine" \
  -holder "$fixture_holder" -other "$fixture_other" seed
```

Refresh the dev console. For Cloud acceptance, open the same dev source on
its paired writable browser at `app.clawdline.com`. Use a 390×844 viewport
and open the primary test Bot's chat. Its strip should read 7 held, 3
stalled and 1 waiting. The other test Bot holds one card. Stalled rows offer Ask Again, Hand Off and View. The waiting row offers Check
and Complete and View. Ask Again prepares a draft. Hand Off and completion confirmation write to the source.
Choose the other test Bot when confirming a handoff. Run `seed` again to
restore the cards after trying actions. Wait for a handoff notice to settle
before reseeding.

A running turn suppresses stall detection for every card held by that Bot.
To check this control, run the same `seed` command with `-running-holder`
before `seed`, then refresh. Expect 7 held, 0 stalled and 1 waiting. The
control card now has a failed dispatch and the holder has a running turn.
The default seed instead has a queue blocked by a restart-interrupted turn.
Its queued card has no qualifying failure. The interrupted turn's own card
still shows `turn_and_work`.

Use the same IDs to clear the batch.

```sh
go run ./tools/bot-request-fixture \
  -state-dir "$fixture_state_dir" -machine "$fixture_machine" \
  -holder "$fixture_holder" -other "$fixture_other" clear
```

The tool requires both dedicated names and the same Project. One immediate
SQLite transaction replaces or clears only the eight exact fixture IDs,
verified against their fixture authority, creator and Project. It removes
their card receipts and outbox records and the test Bot's synthetic notices, turns and
work facts. The dedicated Bots and chat history from real interactions stay.
A database schema mismatch or a conflicting card aborts the transaction.

Bot-authored creation needs a real person-rooted model turn. Public person
routes can read, hand off, check, complete or cancel cards. They cannot
create or delete them, or synthesize dispatch and restart outcomes. The
fixture uses the daemon's card domain constructor and its existing SQLite
tables to write those records without running a model. Seed against the
running dev source after startup recovery so a reboot does not settle the
synthetic running turn.
