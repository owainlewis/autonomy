# Design a mission that keeps working

Autonomy is infrastructure for an agent to pursue a goal over time, not a model or a one-shot script generator. A **mission** is the durable system record, the goal it owns, its context, independently triggered loops and the evidence they produce. This guide describes the design method; [Quickstart](quickstart.md) is the runnable local starting point. Consult the [agent interface](agent-api.md) for exactly which operations this build exposes.

## Start with an outcome

Choose one costly recurring responsibility. Explain who benefits, what result would count as useful, what the system cannot do, and when it must stop. For example, a community manager could aim to surface genuine unanswered questions daily. That does not imply permission to approve people, message members or change paid subscriptions. A content mission could aim to hand the creator fourteen high-quality approved scripts each week; publishing is a separate authority that needs its own provider-confirmed evidence.

| Design question | Example: community manager |
| --- | --- |
| Goal | Make useful questions visible before they get lost. |
| Evidence | A deduplicated list of real unanswered items, source links, and correct classification against a representative fixture. |
| Limits | Read only; no messaging, moderation, billing or personal data export. |
| Budget | Explicit max run time, model spend and amount of data; stop or ask if unknown. |
| Human decision | Approve expanded permission and resolve uncertain cases. |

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

## Improve measured outcomes, not activity

Keep the improvement experiment distinct from ordinary execution. Establish the baseline, define one primary measure and quality guardrails, set time/spend and a stopping rule. Evaluate proposed changes against fixed cases and a held-out sample, record rejected experiments as well as accepted ones, and compare useful results including review/correction effort. Reuse lessons in the next mission only when they hold up; a better number achieved by skipping work is a regression.

A production operating surface should tell an owner what is happening, what evidence exists, what is held, what needs a decision and what was missed. The current local runtime provides execution records and a standalone read-only health check; independent remote monitoring, integrations and external effect verification must be designed and tested separately. See [operating](operating.md), [health](health.md) and [security](../SECURITY.md).
