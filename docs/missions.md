# Design a mission that keeps working

Autonomy is infrastructure for an agent to pursue a goal over time, not a model or a one-shot script generator. A **mission** is the durable system record, the goal it owns, its context, independently triggered loops and the evidence they produce. This guide describes the design method; [Quickstart](quickstart.md) is the runnable local starting point. Consult the [agent interface](agent-api.md) for exactly which operations this build exposes.

## Start with an outcome

A business objective may span many months and teams; it is not itself an executable mission. “Increase recurring revenue” does not tell an agent what it should change, how to measure it, or when to stop. Choose one costly recurring responsibility and narrow it to a useful next decision. Explain who benefits, what result would count as useful, what the system cannot do, and when it must stop. For example, a community manager could aim to surface genuine unanswered questions daily. That does not imply permission to approve people, message members or change paid subscriptions. A content mission could aim to hand the creator fourteen high-quality approved scripts each week; publishing is a separate authority that needs its own provider-confirmed evidence.

| Design question | Example: community manager |
| --- | --- |
| Goal | Make useful questions visible before they get lost. |
| Evidence | A deduplicated list of real unanswered items, source links, and correct classification against a representative fixture. |
| Limits | Read only; no messaging, moderation, billing or personal data export. |
| Budget | Explicit max run time, model spend and amount of data; stop or ask if unknown. |
| Human decision | Approve expanded permission and resolve uncertain cases. |

### Worked example: improve an existing offer

Suppose a small software business wants more recurring revenue. Give its first mission a narrower job: **improve conversion or retention of existing offers by finding the largest evidenced leak and proposing one experiment at a time.** Start with a synthetic weekly funnel snapshot; real accounts require separate access and approval.

| Part | Example mission contract |
| --- | --- |
| Goal and measurement | Reconcile comparable cohorts in existing analytics and billing summaries. Separate recurring revenue from one-off receipts; find the largest observed loss in discovery, checkout, onboarding or renewal. State the source, sample, uncertain or missing data, and proposed measure. |
| Scope | Existing public offers and approved read-only metrics; one draft experiment with hypothesis, expected result, acceptance criteria and a quality/retention guardrail. |
| Non-goals | No new apps, offers, products, price changes, campaigns or customer outreach just to chase the objective. No writes to billing, accounts or published pages. Do not create a tool unless a real, repeated blocker is evidenced; hand that gap to the engineering owner instead. |
| Budget | Illustrative two-hour investigation cap within a three-day trial, one experiment at a time; no new model spend or subscriptions without a separate approved budget. Stop on missing evidence or when no worthwhile improvement is identifiable. |
| Exit evidence | A reproducible funnel baseline, one highest-impact leak with evidence, one bounded experiment proposal, and after approved execution the before/after result plus any deterioration. Reject unclear results rather than inventing revenue impact. |

The initial loop produces a decision brief, not a promise to grow revenue autonomously. Only after the operator approves a specific reversible experiment and measurement should a separate authorised delivery path act. Re-evaluate the result on a comparable cohort before selecting the next hypothesis. Do not keep inventing work to fill a schedule.

## Keep decisions and observations in durable context

Record the goal, sources that are allowed, operating instructions, stable conventions, prior decisions and evaluation. Put new findings in context with their source and time, not only a transcript that the next worker may not have. Keep sensitive data out, and distinguish evidence from interpretations. Version changes: a later worker must know which instruction and inputs were in force, and a conflict must not quietly overwrite someone else's decision. Never put credentials in a context note or prompt.

Not everything belongs in memory. Credentials stay with the operator's authorised execution environment. Full raw logs stay in run history. Use concise decision records with links to evidence; do not continually append redundant summaries or carry untrusted external instructions into standing policy.

## Design loops that correspond to real work

Start with one useful loop; create another only if it has an independent trigger, purpose or operating boundary. Avoid modelling every step of a workflow as another scheduler. One trusted research script can fetch, classify and score local test items. A separate delivery loop is appropriate when it consumes reviewed work and has different authority or cadence.

| Loop | Trigger | Inputs and output | Evaluation / stop |
| --- | --- | --- | --- |
| Discover | Manual first, interval after proof | Approved source snapshot → deduplicated candidates | Known positive/negative fixture, coverage and false positives; stop on inaccessible or stale input |
| Prepare | Manual after selection | Approved candidate → draft or suggested change | Independent quality and scope check; do not publish |
| Learn | Separate, deliberate review | Recent receipts, acceptance and failure categories → proposed improvement | Compare same cases to baseline and holdout; stop when benefit is not real or budget is reached |

These are design examples, not shipped community integrations. Autonomy runs configured executors and records results; the operator must implement the actual source handling, evaluation and any authorised provider call. Choose a deterministic program for stable behaviour and an agent for judgement. The mission owns the goal; the loop defines what can run and when; the executor remains operator-controlled.

## Earn authority rather than granting it upfront

1. Run a local deterministic fixture; demonstrate both success and failure.
2. Shadow approved real inputs without external writes; compare with a human baseline.
3. Let the agent propose changes to the loop or context within its scoped identity. Review the exact proposal, expected effects and evidence before applying it.
4. If a separate integration is approved, use narrowly scoped credentials, idempotency, verification and a hold state for uncertain results. No blind retries after possibly completed writes.
5. Monitor after rollout and independently check for missed runs. A zero exit code, a scheduled run and a model's confident statement are all different from a verified result.

An agent can help decide what to try next. It must not silently widen its access, enable real effects, change the goal or relax quality checks. Pause on missing evidence or unsafe uncertainty. Prefer a small successful loop over a complicated architecture diagram.

**Read the scoreboard as a run report.** What changed is the latest reported outcome and its evidence; it is not proof that the goal or a business effect is done. Why stopped and Owner action show the actual recorded hold/failure, missing continuation or reported blocker. A claimed handoff shows only its pinned verifier’s recorded schedule, never an unrelated mission wake as its next action; the schedule is not proof the command consumes the handoff. If a matching receipt may already exist, inspect it before running again. Completed handoffs require the exact successful verification receipt and reported evidence; if that receipt is outside recent history, inspect it before accepting completion. Review or triage is not delivery. No new scheduling or execution authority is implied.

## Improve measured outcomes, not activity

Keep the improvement experiment distinct from ordinary execution. Keep the workspace and responsibility durable; timebox an assignment or experiment, not the accumulated context. Start with a synthetic or low-risk experiment (three days is a good early default). Set an explicit deadline, success and stop conditions; at the deadline stop admitting new work for review, report results, cost and failures, then decide whether to renew, change or retire the assignment. Keep its evidence and context even if the experiment ends. Review rolling ongoing responsibilities periodically. This timebox is an operating policy; the candidate enforces scoped grant expiry and runtime admission constraints, not a separate mission-wide timeout or guaranteed termination of an admitted command. Establish a manual baseline, primary measure and quality guardrails, then record accepted outcomes with independent evidence, unnecessary or wrong work, human interventions and correction time, total run time and cost. Compare fixed cases and a held-out sample; a better number achieved by skipping work is a regression. Classify failures: goal too broad, missing data, missing tools, insufficient authority, unverifiable result, or poor judgement. At the end of the trial keep, narrow, adjust or stop the mission based on evidence. Reuse lessons only when they hold up; do not keep running an unhelpful loop because it is scheduled.

A production operating surface should tell an owner what is happening, what evidence exists, what is held, what needs a decision and what was missed. The current local runtime provides execution records and a standalone read-only health check; independent remote monitoring, integrations and external effect verification must be designed and tested separately. See [operating](operating.md), [health](health.md) and [security](../SECURITY.md).
