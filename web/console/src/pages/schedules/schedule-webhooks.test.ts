import assert from "node:assert/strict"
import test from "node:test"
import {
  ScheduleWebhookClient,
  scheduleWebhookCanGenerate,
  scheduleWebhookManagementWarning,
} from "./schedule-webhooks.ts"

for (const { tier, enabled, allowed } of [
  { tier: "free", enabled: true, allowed: true },
  { tier: "pro", enabled: false, allowed: false },
  { tier: "free", enabled: undefined, allowed: null },
]) {
  test(`the webhook form follows the Cloud capability for ${tier} / ${enabled}`, async () => {
    const client = new ScheduleWebhookClient({
      origin: "https://cloud.example.test",
      fetch: async (url) => {
        assert.equal(url, "https://cloud.example.test/v1/entitlements")
        return Response.json({ entitlements: { tier, schedule_webhooks: enabled } })
      },
    })
    const entitlements = await client.entitlements()
    assert.equal(entitlements, allowed)
    const context = { bindingAvailability: "unbound", webhooksAllowed: entitlements }
    assert.equal(scheduleWebhookCanGenerate(null, context), allowed === true)
    assert.equal(scheduleWebhookManagementWarning(null, context) === "", allowed === true)
  })
}
