---
tags: [mech, subagents, skills]
---

# Subagents and Skills

## Modes are skills

Plan / Build / Ask / Review / Research started as modes and became
skills: choosing a mode sets the session's skill, and a skill carries
instructions that ride with every prompt plus the mode it implies
(`skills.go`). Plan/Ask/Review/Research narrow which tools may run
(`ModeTools` in `types.go`); Build imposes nothing. A mode that cannot
change anything is never offered tools that would.

## Built-in skills

Eleven ship with the app: Build, Plan, Ask, Review, Research, Debug,
Test, Docs, Refactor, Security Review, Simplify. In Settings they're
bundled behind one dropdown button ("Built-in skills · 11") — collapsed
by default, one delegated listener (per-render attaches used to pile up
on the 250ms poll). In the composer badge's picker they list flat with
hints. Clicking a row applies it to the current session.

## Custom skills

Settings → Skills → Add skill: name, mode, instructions. Stored in
settings.json (`Settings.Skills`), listed above the bundle with a Remove
button. A custom skill that shadows a built-in id is refused at save
time. The selected skill's prompt is injected by `promptWithGoal` —
see [[Sessions Memory and Rules]].

## The subagent tool

`subagent` delegates an investigation and returns findings, keeping the
main conversation short. The operator approves the delegation once;
inside, calls are not gated one-by-one, but the sandbox still bounds
every path and read-only delegations only get read tools
(`ReadOnlyTools` / `WriteTools` in `toolbridge.go`). No nesting.

Kinds (`kind` argument, `subagents.go`):

| kind | shape |
|---|---|
| research (default) | read-only investigation, ≤8 bullets back |
| testing | read-only, focused on coverage/gaps |
| debug | read-only hunt for the fault |
| design | read-only critique of structure |
| blitz | one quick round |
| judge | screenshots the screen and judges what's wrong |
| vote | several reviewers, winner picked |
| teams | two teams, two approaches, operator's call |

`count` runs several at once (parallel). Writing subagents
(`write: true`) may create/edit files and report what changed; their
writes are snapshotted like everyone else's (the snapshot hook lives in
`ExecuteTool`, below the runtime). Subagent runs get the generic
subagent system prompts (`wire.go`), not the session's rules/skill —
delegation is a fresh pair of eyes by design.

## Questionnaire

`questionnaire` asks the operator a question mid-run (same approval
gate channel, different payload): the window opens a panel with a toast,
the answer returns as the tool result, and Esc leaves it open rather
than dismissing. Use it when a decision genuinely belongs to the operator.
