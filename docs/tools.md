# prawn mcp tools

Made from the tools themselves by `go test ./cli/mcp -run TestToolsDoc -update`: edit the tools, not this file.

Every tool only reads, except `verdict_record` and `verdict_delete`, which write to prawn's own database, never to GitHub, and load only with `--enable-write`. `--toolsets` picks the groups below, and `core` always comes; `--allow-tools` and `--deny-tools` add and take away by name. [audits.md](audits.md) says what each audit finds.

## core

| Tool | What it does |
|---|---|
| `pr_get` | One PR in full: its review, ci, acceptance tests and mergeability, the close checks' evidence on it, the other open PRs working on the same files, resources, properties and service, and its latest events. pr_events and pr_same_work page through what it cuts short. |
| `pr_list` | List the PRs that match, the way the explore page's filter bar picks them: open ones unless asked, the most recently updated first. Each comes with whose court it is in, its age, review effort, ci and tests, and how many other open PRs change the same files, resources, properties or service. |
| `pr_stats` | Counts over a period: what is open now (by state and court, median age and idle time, never answered), what opened, merged and closed in the period with the median times to a first response and to merge, month by month, and split by service, author, label, court or kind when asked. |
| `pr_steps` | Return what you need to review, merge, close, label or nudge one PR: prawn's facts about it and the steps, each ending in the user's yes. Follow them with the user's own GitHub access (gh, or GitHub tools you have): prawn itself changes nothing on GitHub. |
| `server_info` | Say what prawn holds and how fresh it is: the repository and period, when it last synced with GitHub, how many PRs by state, whether the close checks have run, who is asking, and which tools are loaded. Also names prawn's own build. Start here. |

## prs

| Tool | What it does |
|---|---|
| `pr_events` | Every event on one PR, the latest first: reviews, comments, pushes, labels, state changes, each with when and who. |
| `pr_same_work` | The other open PRs working on the same thing as one PR: the same files, resources, properties of the same resource, or service, the most shared first, each with what it shares. |

## audits

| Tool | What it does |
|---|---|
| `audit_all` | Run every audit at its usual limits and count what each found, by severity: what a maintainer should act on now, and what is worth knowing. Narrow it by service, author, group or label. Start here, then call an audit for its findings. |
| `audit_approved` | PRs a maintainer approved more than 3 days ago (days changes it) and nobody has merged: ready to merge (a warning) or held, with what holds each (ci, acceptance tests, conflicts). |
| `audit_author_court` | Open PRs waiting on their author that nobody has touched for more than 30 days (days changes it): the ones to nudge, or close as stale. |
| `audit_ci` | Open PRs whose ci has failed for more than 7 days (failing_days changes it), is held for a maintainer to approve the run (a warning), or has expired; and acceptance tests that fail, or on an approved PR ran before its latest commits or never ran. |
| `audit_close` | The open PRs prawn's close commands would close: resolved elsewhere, duplicates, moot because what they change is deprecated, or stale. Each comes with its evidence and how sure an AI was, when one has judged it; one an AI is sure of is a warning. Also verdicts on PRs no check lists any more. They are the candidates prawn close resolved, duplicate, deprecated and stale find. |
| `audit_conflicts` | Open PRs that conflict with their base branch (a warning once approved), or have fallen more than 200 commits behind it (behind_over changes it). |
| `audit_data` | What is wrong with prawn's own data, which every other answer rests on: a sync with GitHub that is old or never ran, close checks that failed, are still running or had no provider checkout, and open PRs whose diff was never read. |
| `audit_labels` | Open PRs missing a label the change calls for: bug or enhancement for its kind, and service/<name> for each service it changes where the repo has that label. pr_steps action=label adds them. |
| `audit_maintainer_court` | Open PRs a maintainer has answered that have since waited on the maintainers for more than 14 days (days changes it): a re-review owed after the author pushed or replied. Twice that is a warning. |
| `audit_same_work` | Groups of open PRs that change the same thing, the same property of a resource or the same resource unless asked, so the work is done twice or will conflict: the biggest groups first, each named by its oldest PR. |
| `audit_stale_drafts` | Drafts nobody has touched for more than 90 days (days changes it): ask the author whether they are still on it, or close them. |
| `audit_unanswered` | Open PRs no maintainer has answered, opened more than 7 days ago (days changes it), oldest first: the ones to review first. Maintainers' own PRs and drafts are left out; a month unanswered is a warning. |

## verdicts

| Tool | What it does |
|---|---|
| `verdict_delete` (write) | Remove the verdict on one PR and check from prawn's database, such as one that no longer holds. Without confirm it says what would go and removes nothing. |
| `verdict_list` | List the AI verdicts on close candidates that prawn keeps: prawn's own judge's and those given through prawn mcp, each with how sure it was, why, who gave it and when. |
| `verdict_record` (write) | Record your judgement of a close candidate, how sure you are it should close for its check's reason, where prawn keeps its own judge's, so the explore page shows it as the PR's AI score. It writes to prawn's database only, never to GitHub, and replaces any earlier verdict on that PR and check. dry_run says what it would replace. |
