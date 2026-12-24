# prawn mcp audits

Each audit looks at the open PRs and says what needs doing, one finding a line. `audit_all` counts every audit's findings; call one audit for its own. Every audit takes `service`, `resource`, `author`, `group` and `label` to narrow what it looks at, and `limit` and `offset` to page.

A finding is **critical** when prawn's own data is going wrong, a **warning** when a maintainer should act now, and a **notice** when it is worth knowing. Each names the tool to call next.

| Audit | Finds | Warning when |
|---|---|---|
| `audit_data` | `never_synced`, `sync_stale`, `checks_running`, `checks_failed`, `no_checkout`, `diff_unread` | the last sync is over a day old, or the checks failed; critical when the sync is over a week old, or never ran |
| `audit_close` | the close checks' candidates (`resolved`, `duplicate`, `deprecated`, `stale`), and `stale_verdict` on a PR no check lists any more | an AI is at least 80% sure it should close |
| `audit_unanswered` | `unanswered`: no maintainer reply after 7 days | a month with no reply |
| `audit_maintainer_court` | `maintainer_court`: waiting on the maintainers over 14 days | twice that |
| `audit_author_court` | `author_court`: waiting on its author, untouched over 30 days | never |
| `audit_approved` | `merge_ready`, and `approved_held` with what holds it, 3 days after approval | it is ready to merge |
| `audit_ci` | `ci_failing` over 7 days, `ci_held`, `ci_expired`, `tests_failing`, and on approved PRs `tests_stale` and `tests_none` | ci waits for a maintainer, or an approved PR's tests ran before its latest commits |
| `audit_conflicts` | `conflicts`, and `behind` over 200 commits | an approved PR conflicts |
| `audit_labels` | `no_kind_label` (bug or enhancement), `no_service_label` | never |
| `audit_same_work` | `same_property` and `same_resource`, or `same_file` and `same_service` when asked: open PRs doing the same work | never |
| `audit_stale_drafts` | `stale_draft`: a draft untouched over 90 days | never |

Each limit can be changed per call; [tools.md](tools.md) names the argument.
