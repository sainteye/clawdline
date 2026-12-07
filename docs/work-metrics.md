# Bot work metrics

Run `clawdline metrics work` in a local Session or Bot shell for the last seven
days. Use `--json` in a routine. To report a particular week in Taiwan time, use
`--since 2026-02-02T00:00:00+08:00 --until 2026-02-09T00:00:00+08:00`. With
`--since` alone, the end defaults to the current time. The window includes
its start and excludes its end. It selects the original human messages that
started Bot turns. A Bot’s internal background brief is linked back to the
request that started it. Linked work can continue after the end of that window,
and evidence retained through `observed_at` is included.

- **Handoffs** count a peer Bot starting a request turn and a dispatched
  child or Root Session opening. The starting Bot, replies returning to the
  sender, supplements to the same recipient turn, failed opens and
  background callbacks add no handoffs. A shared handoff counts once. Child sessions use the root assignment or
  conversation recorded by the broker.
- **Time to launch** reports the median elapsed seconds to the first dated
  main observation or local dev application per request. For main, a sample
  uses the time of a verified broker landing receipt or the time of a Root
  delivery report whose commit can be verified on local main. Retained reports from the same Root are
  considered together. Board landings are attributed by the reporting
  conversation. This is an
  observation time. It does not date the merge or the push. The local dev
  sample requires a matching exact running stamp and the latest healthy
  daemon apply receipt.
  Sample counts are separate for both stages. No dated observations yield
  `median_seconds: null`.
- **Interruptions** count attributable, dated `ask_person` offers, native
  permission prompts, broker decisions and action or answer Notes
  (including secret, browser and computer takeovers). The same durable
  identity counts once. Status-only notifications and read or report Notes
  are excluded. Plain messages have no actionable flag, so the report
  cannot decide from their text whether they asked someone to act.

The report uses retained records on this machine. Work outside the recorded
Bot chain, manual handoffs, expired evidence and deployments on other
destinations can be absent. Old sessions without retained conversation
provenance may be unattributable. The counts describe observed records.
The read-only local usage route is `GET /v1/usage/bot-work` with the same
window parameters and a machine credential. An unavailable source returns
`work_metrics_unavailable` instead of an empty report. The command starts no
background collector and changes no retention.
