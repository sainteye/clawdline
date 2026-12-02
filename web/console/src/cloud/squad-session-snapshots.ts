const SQUAD_SNAPSHOT_BATCH_API_LEVEL = 141

function rowSnapshot(conversation: string, answer: unknown): Record<string, unknown> | null {
  const body = answer as { snapshot_id?: unknown; snapshot?: { definition_id?: unknown; scope_id?: unknown; skills?: unknown } } | null
  if (!body || typeof body.snapshot_id !== "string" || !body.snapshot) return null
  const skills = Array.isArray(body.snapshot.skills) ? body.snapshot.skills as { id?: unknown; version?: unknown; enabled?: unknown; name?: unknown; purpose?: unknown; icon?: unknown }[] : []
  return { conversation_id: conversation, snapshot_id: body.snapshot_id, definition_id: body.snapshot.definition_id, scope_id: body.snapshot.scope_id,
    skills: skills.filter((skill) => skill?.enabled === true).map(({ id, version, name, purpose, icon }) => ({ id, version, name, purpose, icon })) }
}

export async function readSquadSessionSnapshots(conversations: string[], apiLevel: number | null | undefined,
  offersBatch: boolean, ask: (word: "squad-session-snapshots" | "squad-session-snapshot", body: Record<string, string>) => Promise<Response>,
): Promise<Response> {
  // Older daemons advertise the batch but can redirect it into the single-row route.
  if (offersBatch && (apiLevel ?? 0) >= SQUAD_SNAPSHOT_BATCH_API_LEVEL) {
    return await ask("squad-session-snapshots", { conversations: conversations.join(",") })
  }
  const snapshots: Record<string, unknown>[] = []
  for (const conversation of conversations) {
    let reply: Response
    try {
      reply = await ask("squad-session-snapshot", { conversation })
    } catch (error) {
      // An older Session has no snapshot. Preserve other failures for the caller.
      if ((error as { status?: unknown } | null)?.status === 404) continue
      throw error
    }
    if (reply.status === 404) continue
    if (!reply.ok) return reply
    const row = rowSnapshot(conversation, await reply.json())
    if (row) snapshots.push(row)
  }
  return Response.json({ snapshots })
}
