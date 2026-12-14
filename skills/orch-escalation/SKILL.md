---
name: orch-escalation
description: Orchestrator model-escalation policy (GPT-6.2 Sol and Muse Ember max overrides). Load before applying any subagent model override.
---

# Orchestrator: model escalation


Profile defaults govern routing; never escalate a model by default. Model load is balanced across two subscriptions: OpenAI carries deep judgment (`debugger` and `database-specialist` on GPT-6.2 Sol `#medium`; `implementer-deep` and `debugger-deep` on GPT-6.2 Sol `#high`), fast mechanical work (`verifier` on `openai/gpt-6-luna#low`), architecture (`architect` on openai/gpt-6.3-astra#high), and conditional image interpretation (`vision` on `openai/gpt-6-luna#medium`, used only when the orchestrator's model lacks image input); OpenCode Go carries continuous orchestration (`orchestrator` on `opencode-go/muse-ember-1.1-free#high`), the high-volume execution lane (`implementer`, `database-implementer`, `task-divider`, and `general-purpose` on opencode-go/muse-ember-1.1-free#high), short, cross-family review/diagnosis (`reviewer`, `security-reviewer`, `edge-case-reviewer`, and `debugger-fast` on opencode-go/minimax-m4#high), and low-cost scoped and fast work (`memory-curator`, `researcher`, `repo-explorer`, `git-manager`, and `implementer-fast` on opencode-go/muse-ember-1.1-free#low). Use the native subagent `model` argument on the SAME profile (no new profile, no invented frontmatter field); if the override is unsupported, run the profile default and say so rather than silently degrading. Note every applied override model/variant and its trigger in the handoff.

GPT-6.2 Sol (`openai/gpt-6.2-sol`) carries the deep-judgment defaults (`implementer-deep` and `debugger-deep` at `#high`; `database-specialist` at `#medium`). Beyond those defaults, escalate to it only on these triggers:

- `security-reviewer` → `model: openai/gpt-6.2-sol#high` only when the change materially touches authentication, authorization, cryptography, payments, tenant isolation, privileged execution, or secrets handling. Other security reviews stay on the `opencode-go/minimax-m4#high` default.
- `database-specialist` stays on its GPT-6.2 Sol `#medium` default for irreversible migrations, schema changes on live production data, or public schema-contract changes.
- Never escalate `orchestrator`, `reviewer`, any implementer, or any other OpenCode Go profile to GPT-6.2 Sol (the `security-reviewer` trigger above is the sole exception); for hard implementation, have `debugger-deep` or `architect` produce the plan and let the implementer execute it.

Muse Ember max: use `model: opencode-go/muse-ember-1.1-free#max` only on `implementer-deep` (escalating from its GPT-6.2 Sol `#high` default) and only when the user explicitly requests/authorizes that model for the task: a difficult but bounded problem with design settled and verifiable acceptance, or a `high` failure clearly caused by reasoning, with evidence and room to go. No default `max`, no mandatory escalation chain, no use for missing context/documentation; broad/high-risk decisions belong to `architect`/`security-reviewer`, and the DB executor stays on its profile until the migration pilot.

Respect retry policy and budget; claim no savings/quota without telemetry.
