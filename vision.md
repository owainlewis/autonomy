# Autonomy

**The autonomous systems engineering platform for AI agents.**

Autonomy is the software companion to Level 3 of 100x Engineering: build agents that work for you 24/7. Its purpose is to make continuous, valuable business work as deliberate, visible and trustworthy as a well-engineered software service.

## Why

Human attention is the bottleneck. Agents can implement a defined task increasingly well, but somebody still has to decide which work matters, trigger it, inspect the results, recover from failures and coordinate the next action. More agents do not automatically create more leverage; they can create more supervision.

Autonomy should remove that supervision tax. A business owner or engineer sets a meaningful outcome, gives the system explicit boundaries, and reviews the evidence and exceptions that matter. The aim is more accepted work at a higher standard, with less human attention after operating costs, failures and review time are accounted for. Running around the clock is an ambition to earn, not a guarantee.

The methodology follows the principles of autonomous systems engineering taught in 100x Engineering.

## The product model

A **system** is a durable goal and a collection of independently testable operating **loops**. It is not a persona or an always-running manager agent.

- A system owns a measurable outcome, such as keeping an engineering portfolio healthy, maintaining a community or producing useful creative work.
- Each loop has a trigger, an approved script or prompt, inputs and outputs, authority, evaluation criteria, explicit stop conditions and an owner. A loop may be manual, scheduled or event-driven.
- Deterministic software handles the work that can be done reliably with rules. Agents handle contextual judgement where it earns its cost. Any trusted CLI or script can be the worker: Codex, Claude Code, Gemini/AGY, Python, Go or something not yet invented.
- A manager may choose priorities, delegate work and inspect results across loops. It is optional; independent loops can run without a manager agent. A single PR management loop can review, independently verify and perform an eligible action within its authority rather than create fragmented review and merge schedules.

The design is **code-first, UI-operated**. Version-controlled YAML should ultimately describe the system and its loops, script references, permissions, evaluations and secret references. The deployed revision must be explicit and reconciled with one canonical source of truth. The interface should not silently drift from Git. Current MVP settings are SQLite-backed and scripts are operator-configured JSON; YAML reconciliation is not implemented yet.

## What Autonomy owns

Autonomy is the control plane. It owns schedules, durable run state, bounded execution, receipts, health and reviewable authority. Agents and ordinary software do the work. External manager agents should be able to inspect and improve systems through a scoped API or MCP interface. Humans continue to own goals, permissions and the decision to expand autonomy.

The operating surface should be simple:

- **Map:** the system's goal and independent loop states, without invented data dependencies.
- **Loops:** triggers, approved scripts, actual prompt templates, authority and evaluations.
- **Runs:** live output, outcome, duration, configuration revision, exceptions and evidence.
- **Review:** inspect the actual effect, correct or stop the loop, and retain the decision for future evaluation.

Integrate with existing operating surfaces such as GitHub, Linear and a purpose-built video editor rather than duplicating the work they already handle well. When a system needs human judgement at scale, make the review interface fit the actual artifacts, not a stream of chat messages.

This is not a generic visual workflow builder, another agent provider, a replacement for a coding harness or a claim to have invented orchestration. Think Jenkins-style infrastructure for goal-aligned business work, designed around agents and the actual evidence of their work.

## Trust is part of the product

Start dry. Use representative fixtures, shadow runs and deterministic checks. Evaluate the evaluator and really test failure cases. Independently verify effects rather than treating a successful process exit as a completed business outcome. Earn broader authority with evidence; separate read-only discovery, drafts, bounded actions and privileged effects. Give each system or worker its own revocable identity and minimum viable permissions.

A system must survive ordinary failures. Version definitions and prompts, limit retries and budgets, preserve a known good revision, pause on uncertain effects and make recovery deliberate. An independent monitor must detect failed or missed runs, stale results and missing evidence even when the scheduler itself is down. No receipt is not a green check.

Keep the operating loop separate from the improvement loop. Measure useful outputs, errors, review effort, time saved and cost. Use real failures and human feedback to improve the system, test against held-out examples, and promote only demonstrated improvements. Prioritise before parallelising; generate broadly, select rigorously, and stop busywork.

## What we have proved, and what comes next

The private Go MVP is a single local binary with embedded UI, SQLite, login, manual and scheduled runs, bounded operator-configured scripts, incremental logs and durable exit receipts. Early bounded experiments verified scheduled execution, agent connectivity, read-only pull-request triage, one independently confirmed authorised label change, and one explicitly approved no-deploy merge after independent review and hosted checks. These are bounded experiments, not proof of production uptime, continuing autonomous work or measured ROI.

The next success criteria are:

1. **Reproducible definitions:** deploy a versioned YAML system from Git; show its revision, detect drift, record revision and prompt evidence per run, and roll back a known-good definition.
2. **Operational reliability:** run a small VPS dogfood system continuously, prove independent missed-run/failure alerts by intentionally stopping or breaking it, and demonstrate safe recovery. No production migration before parity is established.
3. **Earned authority:** demonstrate a scoped agent identity and API/MCP inspection interface, with least-privilege permissions, independent evaluations and explicit gates for external actions.
4. **Useful operating surface:** make real work, prompts, logs, exceptions, approvals and outcomes easy for both owner and agents to inspect; validate it with engineering and at least one non-engineering system.
5. **Measured leverage:** measure accepted outputs, supervision time, defects, run cost and maintenance against the manual baseline. Show meaningful improvements rather than counting runs.

Team authentication, a remote API/MCP deployment, independent alerting and a VPS deployment are roadmap work, not shipped guarantees. Build the smallest version that proves a real recurring job is safer and more valuable, then expand only when the evidence supports it.
