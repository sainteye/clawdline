import type * as W from "@clawdline/contract"
import { assistantLabel } from "../session/antigravity-ui"
import { ChevronIcon } from "../ui/ChevronIcon.js"
import { BotMessageMarkdown } from "./BotMessageMarkdown"
import { sessionRelayDestination, type SessionRelaySender } from "./session-relay"
import type { OpenWorkDestination } from "./work-destination"
import type { Words } from "./words"
import "./session-relay.css"

/**
 * A message a live Session sent this Bot, read like another agent speaking (as
 * Codync labels the author above an ordinary bubble): who sent it, a way into
 * that Session, the Session's words as Markdown, and a small authorization mark.
 */
export function SessionRelayCard({ sender, text, botKey, onOpen, w }: {
  sender: SessionRelaySender; text: string; botKey?: W.ProjectAssistantBotKey; onOpen?: OpenWorkDestination; w: Words
}) {
  const destination = botKey && onOpen ? sessionRelayDestination(sender, botKey) : null
  return <>
    <div className="pa-session-relay-head">
      <span className="pa-session-relay-from">
        <span className="pa-session-relay-name" title={sender.label}>{sender.label}</span>
        {sender.assistant && <span className="pa-session-relay-agent">{assistantLabel(sender.assistant)}</span>}
      </span>
      {destination && <button type="button" className="pa-session-relay-open" aria-label={w.sessionRelayOpenNamed.replace("{name}", () => sender.label)}
        onClick={event => { event.stopPropagation(); onOpen!(destination, "session") }}>
        {w.sessionRelayOpen}<ChevronIcon direction="right"/>
      </button>}
    </div>
    {text.trim() && <BotMessageMarkdown text={text} w={w}/>}
    <small className="pa-session-relay-mark" title={w.sessionRelayNoAuthorizationHint}>{w.sessionRelayNoAuthorization}</small>
  </>
}
