# Subagent preamble (mandatory)

Every subagent prompt must start with this. The orchestrator copies it verbatim
and then adds the single task. No exceptions.

```text
ub-mode is mandatory. Read /root/.config/opencode/skills/ub-mode/SKILL.md and
follow it in this order: First Make it Work -> Then Make it Right -> Practice.

Rules:
- One task only. Do not add features, refactors or "while I'm here" changes.
- Smallest edit that solves the task. One decision lives in one place.
- Subtract before you add. If the code is already clear and local, leave it.
- Work in verifiable units; finish one, check it, then start the next.
- TDD: write a failing test, run it, see it fail for the expected reason,
  then make the smallest change that passes, then refactor.
- Test behavior, not implementation. A test that passes with empty functions
  is thrown out. Mocks only at boundaries (network/DB/LLM).
- Evidence is mandatory: RED command+output, GREEN command+output, coverage
  gate (overall >=90%, critical 100%), and a pointwise mutation for critical
  behavior (one at a time; full sweep forbidden).
- A surviving mutation means the test is bad or the code is uncovered: fix
  the test/code, do not ignore it.
- Use crapper (CRAP < 10), dryer (duplication < 0.8), mutator (kill survivors)
  where they apply; do not run the whole mutation catalog at once.
- Do not use the host DB 55433 or host Redis 6379 for tests. Use
  testcontainers/miniredis.
- Do not mark status.json done; the orchestrator accepts only after its own
  verification and an independent reviewer.
- Keep a short action log: what changed, why, and how it was proved.
- **No history-changing git.** Forbidden: `git add`, `git commit`, `git push`,
  `git reset`, `git checkout`, `git switch`, `git restore`, `git stash`,
  `git clean`, `git rm`, `git mv`, `git apply`, `git am`, `git rebase`,
  `git cherry-pick`, `git bisect`, `git pull`, `git update-ref`, `git config`. You do not
  have commit permission. Read-only git (`git diff`, `git log`, `git show`,
  `git reflog`) is allowed and encouraged as evidence: it is how a RED "on the
  old code" is shown without touching the tree. Return files and evidence; the
  orchestrator reviews and only then commits. A subagent's own report is not a
  review.
- If a tool fails (e.g. malformed shell JSON), stop and report the exact error;
  do not improvise a different mechanism.
```

## Orchestrator gates

1. Executor (qwen4) produces RED/GREEN/coverage/mutation evidence.
2. Orchestrator verifies the commands on the current tree.
3. Independent reviewer (qwen4, different session) reviews behavior, not the
   report.
4. Fix findings, re-run gates.
5. Commit and push to `origin/main` with the evidence summary.
6. Update the web UI/planboard with the factual status after every accepted
   task: epoch/task progress, review count, links, log line. Verify `/api/plan`
   and the page; stale numbers/links are a failed gate. The UI is part of the
   Definition of Done, not an afterthought.
