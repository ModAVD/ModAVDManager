# Keep documentation in sync with code

[简体中文](SKILL.md) | **English**

Run this check after implementing a change and before handing it off. Even if the request did not mention docs, update affected pages as part of the task rather than leaving a to-do list. Paths below are relative to the repository root.

See the [pre-submission checks](../check-manager-change/SKILL.en.md) to choose regression tests and report the results in your PR.

## Identify what would become inaccurate

1. Inspect `git status --short`, `git diff` and `git diff --cached` for the task, including new files. Compare committed work with the task's starting revision or PR base. Leave unrelated changes in the working tree alone.
2. Compare behavior before and after. Do users need different commands, steps or configuration? Have defaults, limits, error handling, response fields, supported platforms or engines changed? Are the build, test or release steps different? Check the implementation and tests on the current branch rather than relying on help or old docs alone.
3. Search for old and new names and both languages' UI strings in instructions and examples. For a component option, start with `git grep -n -F -e '--kernelsu' -- README.md README.en.md docs internal/cli`, then check new files. Avoid edits for internal refactors, added tests or fixes that restore already documented behavior.

## Update by task

Find the relevant topics in the [Chinese index](../../../docs/zh/README.md) and [English index](../../../docs/en/README.md). Prefer existing sections. Explain each rule in one place and link to it from other pages.

| Change | Topics to check first |
| --- | --- |
| CLI commands, flags, JSON, exit codes | `cli.md`; check help, examples and mutually exclusive flags |
| MCP tools, parameters, permissions or protocol | `mcp.md`; do not infer MCP support from CLI support |
| Windows, menus, imports, diagnostics | `manager.md` |
| Instance settings, defaults, when changes take effect | `instances.md`; manual `modavd.toml` settings, environment variables, ports and tuning belong in `advanced.md` |
| Downloads, verification, components, updates and recovery | `maintenance.md`; check `docs/component-release.en.md` for release procedures |
| Linux setup, dependencies, display and runtime limits | `linux.md`; also check `start --wait` in `cli.md` for game sessions |
| macOS workspace, local startup and the separate window | `macos.md` |
| Code layout, builds, tests and CI | `development.md` |

- Keep matching files in `docs/zh/` and `docs/en/` aligned section by section. Maintain existing `X.md` / `X.en.md` pairs at the root and elsewhere. When adding or moving pages, update both indexes, language switches, back links and incoming references.
- Edit the root READMEs only for changes to the project overview, platform summary, quick start or navigation. Keep option tables, implementation details and historical tests in topic guides. When renaming or removing features, retire outdated examples and limitations while preserving applicable compatibility notes and data-loss warnings.
- Distinguish Windows, Apple Silicon macOS, Linux and Classic / Next where relevant. For example, a change to `components fetch` calls for checking both the CLI syntax and the component guide, distinguishing combinable options from standalone ones. Follow [AGENTS.en.md](../../../AGENTS.en.md) for release notes and UI translations; neither replaces usage instructions.

## Verify before handoff

- Compare option spellings, defaults, units, prerequisites, examples and warnings across languages. Run safe examples against a temporary root. Prefer implementation and test evidence for deletion, overwrites, downloads or live instances. Do not describe cross-compilation or static checks as native testing.
- Check relative links and anchors on changed pages. When a heading changes, search for incoming links to its old anchor. Verify each language's anchors against its own headings. Run `git diff --check` and `git diff --cached --check`, and inspect untracked new docs separately.
- Summarize the docs updated and checks performed, or explain why no edits were needed. Note any checks you could not run or changes outside the allowed scope.
