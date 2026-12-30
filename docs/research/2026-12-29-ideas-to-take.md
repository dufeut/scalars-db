# Ideas to take from other data-layer projects

Date: 2026-12-29. Asked by the owner: which concepts of the best projects can our JSON take over? A list to choose from, **not a design;
nothing is approved or built**. Each idea needs its own design, but for the two that belong to the status rules.

How it was judged: what do the 13 apps in `backend-template` still write in SQL by hand, and who has solved that with a setting? By
the family's principle, an idea needs several apps behind it. Names in the JSON are proposals.

## Take

| | Idea | From | Our apps that need it |
| --- | --- | --- | --- |
| 1 | Refuse if it changed since it was read | Kubernetes, `resourceVersion` | 2: expenses (the amount), wiki (editing a page) |
| 2 | Nobody decides on their own | Frappe, self-approval | 1: expenses, but any app with approvals |
| 3 | Expected answers in a file | OpenFGA, model tests | all: 98 such cases are written in Go for three apps |
| 4 | A field required because of another. **Built 2026-12-30** as `required_when` and `only_when`, in `$db` | Frappe, `mandatory_depends_on` | 1 needs "required" (inspections), 2 need "only allowed" (contracts, crm) |
| 5 | Two fields in order | our apps' `CHECK`s | 3: assets, contracts, okrs |
| 6 | Counts and sums of the rows below | Salesforce, roll-up summary fields | 3 in full (hiring, inspections, stock), 2 in part (work orders, crm) |

**1 and 2, with the status rules.** Tried on Postgres 16 and 18, also with an amount that changes while somebody decides.

```json
"decision": {
  "$db": { "add": { "expense.status": ["submitted"], "expense.created_by": "others" }, "then": { "expense.status": "decision" } },
  "amount_cents": { "type": "int64", "$db": { "set": "once", "matches": "expense.amount_cents" } }
}
```

`matches`: a new row is refused unless the value it sends is the one that the linked row has now. It takes the place of the trigger that the
expenses app would have to keep. Kubernetes has a version on every object and answers `409`. We need no version for this; for the wiki's "only if nobody
saved in between" we would: a field that counts up with each change, and a filter in the request.

**3, beside `attack`.** Who, what, and the expected answer, run in CI. `attack` finds what is open by mistake; this finds what the author got wrong.

```json
{ "as": "member", "do": "delete", "model": "expenses:expense", "row": { "status": "approved" }, "expect": "wrong_status" }
```

**4 and 5 belong in `scalars`,** since they are about one payload: then forms and every language check them too, not only the database.

```json
"comment": { "type": "text", "nullable": true, "required_when": { "result": ["problem"] } },
"ends_on": { "type": "date", "nullable": true, "gte": { "field": "starts_on" } }
```

To settle there: a `patch` that sends only one of the two fields can't be judged without the row. The database can.

**6, the largest.** The apps have 17 views by hand, in 11 of them. Salesforce has four functions: count, sum, min and max, one link away.

```json
"ratings": { "count": "rating" },
"average": { "avg": "rating.score" },
"items_done": { "count": "checklist_item", "where": { "done": [true] } }
```

Computed when read, as Gel does, never stored: so they are never out of date. The rest of the 17 views stays SQL: lists that depend on today's date, totals by
month or stage (reports), and formulas. To settle: a count tells about rows that the person may not see.

## Ways of thinking to keep

- **One form for every condition:** `{ "<field>": [values] }`, in `add`, `change`, `delete`, `needs`, `since`, and later in `required_when` and `where`. Who has
  learned one has learned all.
- **If a language is ever needed, take one that exists.** Kubernetes kept its schema for the simple checks and embedded CEL for the rest, with types checked beforehand
  and a limit on cost. Never let ours grow into one.
- **Check the settings before they run, also for rules that can never apply** (Cedar warns of those). Ours: a status that nothing leads to.
- **Refuse unknown settings.** Kubernetes ignored them, and has made its own tool strict. We do it already, and `plan` is its dry run.

## Leave

| Idea | Why not |
| --- | --- |
| Expressions in the JSON (ZenStack, Hasura, Frappe) | a language of our own; see above |
| Relationship graphs as in OpenFGA | roles in a workspace are enough for all 13 apps |
| Copying a value from the linked row (Frappe, `fetch_from`) | one app: the rate of an hour in timesheets |
| Two versions of the schema at once (pgroll) | good, when an app can't stop for a deployment; none can't yet |
| A log of all changes | one app, the wiki |

## Suggested order

1 and 2 with the status rules; then 3, as it makes everything after it safer; then 4 and 5 in one release of `scalars`; then 6.

## Sources

Read: [Kubernetes API concepts](https://kubernetes.io/docs/reference/using-api/api-concepts/), [CEL in Kubernetes](https://kubernetes.io/blog/2022/09/23/crd-validation-rules-beta/),
[Frappe fields](https://docs.frappe.io/framework/user/en/basics/doctypes/docfield), [ERPNext workflows](https://docs.frappe.io/erpnext/user/manual/en/workflows),
[Salesforce roll-ups](https://trailhead.salesforce.com/content/learn/modules/point_click_business_logic/roll_up_summary_fields), [OpenFGA tests](https://openfga.dev/docs/modeling/testing),
[Gel computeds](https://docs.geldata.com/reference/datamodel/computeds), [Cedar validation](https://docs.cedarpolicy.com/policies/validation.html).
Search extracts only: Frappe's `fetch_from`, Hasura, [pgroll](https://github.com/xataio/pgroll). Frappe's page doesn't say whether the server checks
`mandatory_depends_on`.
