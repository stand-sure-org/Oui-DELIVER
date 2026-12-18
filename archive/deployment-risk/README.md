# Deployment Risk Assessment (archived)

Archived 2026-12-18. This workflow scored a pull request's deployment risk with Claude, using a
remote MCP server for deployment history and live service health. That server and its data were
Innago-era infrastructure, and no repo calls the workflow any more.

A similar idea may come back as a new workflow. Keep this as reference, not as a starting point to
restore unchanged:

- It logs in with an Anthropic API key on claude-code-action v1.0.77. New Claude workflows here use
  keyless login (Workload Identity Federation), as `claude-code-review.yml` does with `use_wif`.
- GitHub only runs workflows directly under `.github/workflows/`, so nothing in this folder runs.
  Paths inside these files still point at their old locations.

Contents:

- `workflows/deployment-risk-assessment.yml`: the reusable workflow (`workflow_call`).
- `workflows/deployment-risk-assessment-internal.yml`: this repo's manual-run caller.
- `workflows/README-DEPLOYMENT-RISK.md`, `workflows/README-DEPLOYMENT-RISK-ARCHITECTURE.md`: usage and
  architecture docs.
- `skills/deployment-risk-workflow-client/SKILL.md`: the skill Claude followed.
