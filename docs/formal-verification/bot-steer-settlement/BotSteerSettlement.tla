---------------------------- MODULE BotSteerSettlement ----------------------------
(* A queued follow-up that is steered into the running turn: the native
   answer, its durable settlement, storage failures and a process restart.
   See README.md for the code each action stands for. *)
EXTENDS Naturals

CONSTANTS
  N,                        \* queued follow-ups, in queue order 1..N
  MaxFailures,              \* storage outages over the whole history
  MaxRestarts,              \* process restarts over the whole history
  LostClearsOnFailedWrite,  \* TRUE: the code before c5bfabf0e
  ResendAfterRestart        \* TRUE: a deliberately broken recovery

Msgs == 1..N
Outcomes == {"joined", "next", "refused", "lost"}

VARIABLES
  active,    \* the turn that is running when the follow-ups arrive
  state,     \* durable turn state of each follow-up
  steering,  \* durable Steering flag
  called,    \* the native steer call was made for this follow-up
  settle,    \* in-memory settlement: "none" or the native answer
  sent,      \* times the follow-up's content may have reached the agent
  up,        \* storage accepts writes
  failures, restarts,
  alive      \* the process holds its in-memory state

vars == <<active, state, steering, called, settle, sent, up, failures, restarts, alive>>

Init ==
  /\ active = "running"
  /\ state = [m \in Msgs |-> "queued"]
  /\ steering = [m \in Msgs |-> FALSE]
  /\ called = [m \in Msgs |-> FALSE]
  /\ settle = [m \in Msgs |-> "none"]
  /\ sent = [m \in Msgs |-> 0]
  /\ up = TRUE /\ failures = 0 /\ restarts = 0 /\ alive = TRUE

\* One steer or settlement at a time per Bot.
SteerBusy == \E k \in Msgs : steering[k] \/ settle[k] # "none"

\* steerQueuedLocked commits Steering=TRUE before any native call.
StartSteer(m) ==
  /\ alive /\ up /\ active = "running"
  /\ state[m] = "queued" /\ ~called[m] /\ ~SteerBusy
  /\ steering' = [steering EXCEPT ![m] = TRUE]
  /\ UNCHANGED <<active, state, called, settle, sent, up, failures, restarts, alive>>

\* The single native call. "joined" and "lost" may have consumed the input.
Native(m, o) ==
  /\ alive /\ steering[m] /\ ~called[m]
  /\ o = "joined" => active = "running"
  /\ called' = [called EXCEPT ![m] = TRUE]
  /\ settle' = [settle EXCEPT ![m] = o]
  /\ sent' = [sent EXCEPT ![m] = IF o \in {"joined", "lost"} THEN @ + 1 ELSE @]
  /\ UNCHANGED <<active, state, steering, up, failures, restarts, alive>>

Settled(m, o) ==
  CASE o = "joined" -> "joined"
    [] o = "lost"   -> "unknown"
    [] OTHER        -> "queued"

\* settleSteeringOnceLocked: one durable write applies the answer.
Settle(m) ==
  /\ alive /\ up /\ steering[m] /\ settle[m] # "none"
  /\ state' = [state EXCEPT ![m] = Settled(m, settle[m])]
  /\ steering' = [steering EXCEPT ![m] = FALSE]
  /\ settle' = [settle EXCEPT ![m] = "none"]
  /\ UNCHANGED <<active, called, sent, up, failures, restarts, alive>>

\* The same write lands but its reply is lost: the settlement stays.
SettleReplyLost(m) ==
  /\ alive /\ up /\ steering[m] /\ settle[m] # "none"
  /\ state' = [state EXCEPT ![m] = Settled(m, settle[m])]
  /\ steering' = [steering EXCEPT ![m] = FALSE]
  /\ UNCHANGED <<active, called, settle, sent, up, failures, restarts, alive>>

\* A retry finds the turn no longer steering and drops the settlement.
ClearSettled(m) ==
  /\ alive /\ up /\ ~steering[m] /\ settle[m] # "none"
  /\ settle' = [settle EXCEPT ![m] = "none"]
  /\ UNCHANGED <<active, state, steering, called, sent, up, failures, restarts, alive>>

\* Before c5bfabf0e: a failed write of a lost answer still cleared memory.
ClearLostOnFailedWrite(m) ==
  /\ LostClearsOnFailedWrite
  /\ alive /\ ~up /\ settle[m] = "lost"
  /\ settle' = [settle EXCEPT ![m] = "none"]
  /\ UNCHANGED <<active, state, steering, called, sent, up, failures, restarts, alive>>

StorageFails ==
  /\ up /\ failures < MaxFailures
  /\ up' = FALSE /\ failures' = failures + 1
  /\ UNCHANGED <<active, state, steering, called, settle, sent, restarts, alive>>

StorageRecovers ==
  /\ ~up /\ up' = TRUE
  /\ UNCHANGED <<active, state, steering, called, settle, sent, failures, restarts, alive>>

RunningEnds ==
  /\ alive /\ up /\ active = "running"
  /\ active' = "done"
  /\ UNCHANGED <<state, steering, called, settle, sent, up, failures, restarts, alive>>

\* nextQueuedTurnLocked: Steering, unknown and running turns are barriers.
Barrier == \E k \in Msgs : steering[k] \/ state[k] \in {"unknown", "running"}
IsHead(m) == state[m] = "queued" /\ \A k \in Msgs : k < m => state[k] # "queued"

StartOwnTurn(m) ==
  /\ alive /\ up /\ active = "done" /\ IsHead(m) /\ ~Barrier /\ settle[m] = "none"
  /\ state' = [state EXCEPT ![m] = "running"]
  /\ sent' = [sent EXCEPT ![m] = @ + 1]
  /\ UNCHANGED <<active, steering, called, settle, up, failures, restarts, alive>>

FinishOwnTurn(m) ==
  /\ alive /\ up /\ state[m] = "running"
  /\ state' = [state EXCEPT ![m] = "succeeded"]
  /\ UNCHANGED <<active, steering, called, settle, sent, up, failures, restarts, alive>>

\* The person acknowledges an unknown follow-up; it never runs again.
Acknowledge(m) ==
  /\ alive /\ up /\ state[m] = "unknown"
  /\ state' = [state EXCEPT ![m] = "failed"]
  /\ UNCHANGED <<active, steering, called, settle, sent, up, failures, restarts, alive>>

\* The process exits: memory is gone, the running turn is no longer running.
Crash ==
  /\ alive /\ restarts < MaxRestarts
  /\ alive' = FALSE /\ restarts' = restarts + 1
  /\ settle' = [m \in Msgs |-> "none"]
  /\ active' = "done"
  /\ state' = [m \in Msgs |-> IF state[m] = "running" THEN "unknown" ELSE state[m]]
  /\ UNCHANGED <<steering, called, sent, up, failures>>

\* recover(): a durable Steering left by the previous process becomes unknown.
Recover ==
  /\ ~alive /\ up
  /\ alive' = TRUE
  /\ IF ResendAfterRestart
       THEN /\ state' = state
            /\ called' = [m \in Msgs |-> IF steering[m] THEN FALSE ELSE called[m]]
       ELSE /\ state' = [m \in Msgs |-> IF steering[m] THEN "unknown" ELSE state[m]]
            /\ called' = called
  /\ steering' = [m \in Msgs |-> FALSE]
  /\ UNCHANGED <<active, settle, sent, up, failures, restarts>>

Next ==
  \/ \E m \in Msgs :
       \/ StartSteer(m) \/ Settle(m) \/ SettleReplyLost(m) \/ ClearSettled(m)
       \/ ClearLostOnFailedWrite(m) \/ StartOwnTurn(m) \/ FinishOwnTurn(m) \/ Acknowledge(m)
       \/ \E o \in Outcomes : Native(m, o)
  \/ StorageFails \/ StorageRecovers \/ RunningEnds \/ Crash \/ Recover

\* Retries, recovery and the native answer eventually happen; a crash and
\* the person's acknowledgement are never assumed.
Fairness ==
  /\ WF_vars(StorageRecovers) /\ WF_vars(Recover) /\ WF_vars(RunningEnds)
  /\ \A m \in Msgs :
       /\ WF_vars(\E o \in Outcomes : Native(m, o))
       /\ WF_vars(Settle(m)) /\ WF_vars(ClearSettled(m))
       /\ WF_vars(StartOwnTurn(m)) /\ WF_vars(FinishOwnTurn(m))

Spec == Init /\ [][Next]_vars /\ Fairness

TypeOK ==
  /\ active \in {"running", "done"}
  /\ state \in [Msgs -> {"queued", "running", "succeeded", "joined", "unknown", "failed"}]
  /\ steering \in [Msgs -> BOOLEAN] /\ called \in [Msgs -> BOOLEAN]
  /\ settle \in [Msgs -> {"none"} \cup Outcomes] /\ sent \in [Msgs -> 0..3]

\* A follow-up's content reaches the agent at most once.
AtMostOnce == \A m \in Msgs : sent[m] <= 1

\* While the process runs, every durable steer with an answer has an owner
\* in memory that will write it. Otherwise nothing clears it until a
\* restart: the queue stops, and the console cannot see why.
SteerOwned == alive => \A m \in Msgs : (steering[m] /\ called[m]) => settle[m] # "none"

\* A later follow-up never runs ahead of an earlier one still queued.
OrderKept == \A k, m \in Msgs : k < m => ~(state[m] \in {"running", "succeeded"} /\ state[k] = "queued")

\* Every steer eventually settles.
SteersSettle == \A m \in Msgs : [](steering[m] => <>~steering[m])
=============================================================================
