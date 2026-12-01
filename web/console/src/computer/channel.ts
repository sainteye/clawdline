import { channel } from "../bus/bus.ts"

/** Open the Computer panel for this conversation; it claims nothing until the person takes over. */
export const COMPUTER_TAKEOVER = channel<string>("clawdline:computer-takeover", { target: "window" })
