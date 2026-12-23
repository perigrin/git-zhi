# git-zhi

A git-native task graph that tells developers — and agents — what to do next.

git-zhi (織, "the loom") manages development work as a dependency graph with
built-in telemetry. All state lives in git refs. No external services, no API
tokens, works offline, syncs when you push.

## Quick Start

```bash
go install github.com/perigrin/git-zhi@latest

cd your-project
git zhi issue add <<'EOF'
---
title: "Implement the parser"
---

## Context

- paths: lib/Parser.pm
- commands: prove -lv t/parser/

## Acceptance Criteria

- [ ] basic expressions parse
- [ ] error messages include line numbers
EOF

git zhi issue show
git zhi issue edit lexer --state start
# do your work, commit as normal
git zhi issue edit lexer --state done
git zhi milestone show
```

An agent does the same thing:

```bash
git zhi issue show --format json   # structured context, ready to work
git zhi issue edit <id> --state start
# agent works using context.paths, context.commands, acceptance_criteria
git zhi issue edit <id> --state done
```

v0.2 adds quality gates, parallel scheduling, and engineering metrics:

```bash
# Quality gates
git zhi milestone edit v0.1 --resolve     # run resolution command
git zhi verify v0.1                       # check all acceptance criteria
git zhi milestone edit v0.1 --state complete  # gated on all checks passing

# Parallelization
git zhi list --ready                      # what can run in parallel?
git zhi next --actor "agent:claude-code"  # per-worker scheduling

# Engineering metrics
git zhi sanbao report v0.1               # DORA, SPACE, sentiment, complexity

# Documentation health
git zhi docs health                       # churn-relative staleness detection
```

## Install

Requires **Go 1.24+** and **git**.

```bash
go install github.com/perigrin/git-zhi@latest
```

Or build from source:

```bash
git clone https://github.com/perigrin/git-zhi.git
cd git-zhi
make build
```

Use `make build` rather than `go build`: the Makefile stamps the version,
commit and build time, and a binary built without it reports
`unknown (built without make)`.

Place `git-zhi` on your `$PATH`. Git discovers it automatically — `git zhi`
just works. The plugin commands (historian, jira, verify, sanbao, docs,
mermaid, project) are subcommands of the same binary.

## Commands

**Issues**

```bash
git zhi issue add                        # create from stdin (--- for batch)
git zhi issue list                       # all open issues
git zhi issue list --state pending       # filter by state
git zhi issue show <ref>                 # detail view (or HEAD if omitted)
git zhi issue show --format json         # structured output for agents
git zhi issue edit <ref> --state start   # start working (records HEAD sha)
git zhi issue edit <ref> --state pause   # pause (closes measurement window)
git zhi issue edit <ref> --state done    # complete (closes final window)
git zhi issue edit <ref> --title "New title" # rename in place, keeps id and graph edges
git zhi issue edit <ref> --block <other> # add dependency edge
git zhi issue edit <ref> --tag parser    # lightweight named reference
git zhi issue edit <ref> --split         # split into multiple issues (stdin)
git zhi issue edit <ref> --merge <other> # combine two issues
git zhi issue edit <ref> --purge --yes   # permanently delete
```

**Milestones**

```bash
git zhi milestone add v0.2 --due 2026-05-01
git zhi milestone list
git zhi milestone show                   # current milestone with telemetry
git zhi milestone show --workers 3       # completion forecast with worker count
git zhi milestone show M --format markdown > chain.md  # the chain as one document
git zhi milestone import chain.md      # rebuild it elsewhere, IDs kept (--replace to overwrite)
git zhi milestone edit v0.1 --name "Parser MVP"
git zhi milestone edit v0.1 --resolve    # execute resolution command
git zhi milestone edit v0.1 --state complete  # gated completion
git zhi milestone prune                  # remove empty, unauthored milestones
git zhi milestone prune --dry-run        # report what would be pruned
```

**Quality Gates**

```bash
git zhi milestone edit <name> --resolve          # execute resolution command
git zhi milestone edit <name> --state complete   # gated completion
git zhi milestone edit <name> --state complete --force   # close despite zero extracted criteria; a genuine regression still refuses to close
```

**Chain**

```bash
git zhi list                             # topological sort, grouped by milestone
git zhi list --all                       # include done and cancelled issues
git zhi list --critical                  # critical chain + parallel work
git zhi list --ready                     # parallel-safe ready set with path analysis
git zhi next                             # what should I work on? (alias: issue show HEAD)
git zhi next --actor <identity>          # per-worker HEAD resolution
git zhi config                           # display configuration
git zhi config default_milestone v0.2    # set default
```

**Verify Plugin**

```bash
git zhi verify <milestone>               # run all AC commands from done issues and the milestone body
git zhi verify <milestone> --fail-fast   # stop on first failure
git zhi verify <milestone> --dry-run     # list commands without running
git zhi verify <milestone> --no-reuse    # rerun a command for each criterion naming it
git zhi verify <milestone> --format json # structured results
```

**Sanbao Observatory**

```bash
git zhi sanbao report <milestone>                  # full engineering report
git zhi sanbao report <milestone> --domain dora    # DORA metrics only
git zhi sanbao report <milestone> --format json
```

**Documentation Health**

```bash
git zhi docs init                        # scaffold canonical docs/ structure
git zhi docs check                       # validate structure and links
git zhi docs health                      # churn-relative staleness detection
```

**Historian**

```bash
git zhi historian                                # reconstruct issues from git log
git zhi historian --title-match "LOPS-*" --label LOPS  # filter by ticket prefix
git zhi historian --dry-run                      # preview without writing
git zhi historian --incremental                  # only new commits since last run
git zhi historian triage                         # interactive cluster review
git zhi historian status                         # coverage report
```

**Jira Sync**

```bash
git zhi jira LOPS-142                            # fetch ticket, emit YAML
git zhi jira sync pull | git zhi issue edit --batch  # inbound sync
git zhi jira sync push                           # outbound sync
git zhi jira resolve <key> --keep-zhi            # resolve conflicts
```

**Cross-Repo Projects**

```bash
git zhi project show project.yaml                # CCPM status across repos
git zhi project next --actor dev-a project.yaml  # cross-repo scheduling
```

**Mermaid Visualization**

```bash
git zhi list --format json | git zhi mermaid gantt  # Gantt chart
git zhi list --format json | git zhi mermaid dag    # dependency DAG
```

## How It Works

State is stored as per-entity git refs under `refs/zhi/`. Each issue gets its
own ref whose commit history is an append-only event log. No mutable state
files, no databases — just git objects and refs.

```
refs/zhi/_/issues/019444a1-...      # one ref per issue
refs/zhi/_/milestones/v0.1          # one ref per milestone
refs/zhi/_/config                   # chain configuration
refs/zhi/_/tags/parser              # lightweight named references
```

Two developers editing different issues touch different refs — zero merge
conflicts. `git push` and `git pull` sync everything.

## Telemetry

git-zhi treats the repository as a sensor. It observes activity signals and
produces derived indicators:

- **MPG** — commits per issue. Are your issues right-sized?
- **Speed** — issues per week. When will you be done?
- **Buffer** — reserve capacity. Are you ahead or behind?
- **Fever chart** — GREEN/YELLOW/RED health at a glance.
- **Time-in-chain** — ratio of focused work to calendar time.
- **Forecast accuracy** — predicted vs. actual delivery. Is your model improving?
- **Ready set width** — how many issues are unblocked at any moment.
- **Parallel efficiency** — fraction of capacity running concurrently.
- **Lineage depth** — dependency chain length from root to leaf.

Nobody enters estimates. The tool watches what happens and projects forward.

## Extending

Seven plugin command trees ship inside the binary:

- `git zhi verify` — acceptance criteria extraction and execution
- `git zhi sanbao` — DORA/SPACE/CALMS metrics, sentiment, complexity
- `git zhi docs` — documentation scaffolding and health checks
- `git zhi historian` — retrospective issue reconstruction from git history
- `git zhi jira` — Jira Cloud bidirectional sync
- `git zhi project` — cross-repo project aggregation with CCPM buffers
- `git zhi mermaid` — Gantt and DAG chart generation

## Design

git-zhi adapts Critical Chain Project Management (Goldratt) to software
development. Tasks are sized for ideal conditions. Uncertainty pools into
shared milestone buffers. The dependency graph determines what is ready, what
is critical, and what to work on next.

For the full design, see [docs/PRD/](docs/PRD/).

## Contributing

See [CONTRIBUTORS.md](CONTRIBUTORS.md) for development setup, conventions,
and how to contribute.

## License

MIT
