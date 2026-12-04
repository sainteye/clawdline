package capacity

// Mirrors DispatchedStripRows in the Bot chat's dispatched-work strip. Further
// rows are counted in the strip and remain listed in the Sessions view.
const MaximumBotDispatchedStripRows = 5

const (
	BotsDispatchedStripRows        = "bots.dispatched_strip_rows"
	BotsCompletionWakeRetrySeconds = "bots.completion_wake_retry_seconds"
)

// MaximumDiscoveryPageRows bounds each page a Bot's discovery tools put into
// its prompt; MaximumDiscoveryInboxPageRows bounds each page of findings,
// rounds and rules the person's discovery inbox reads.
const MaximumDiscoveryPageRows = 3
const BotDiscoveryPageRows = "bots.discovery_page_rows"

const MaximumDiscoveryInboxPageRows = 20
const BotDiscoveryInboxPageRows = "bots.discovery_inbox_page_rows"
