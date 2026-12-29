# Rules that depend on a status: what others do

Date: 2026-12-29. Asked by the owner before approving `2026-12-29-status-rules-design.md`: is this a wheel that exists?

**Measured** = tried here on throwaway databases, Postgres 16 and 18. **Judgement** = ours. The rest is from the sources at the
end. Read were their documentation pages, not their code; nothing below was installed.

## Conclusion

1. **The parts are proven, the whole isn't for sale.** Lists of moves, rows frozen by status, triggers generated from a
   declaration and a lock on the linked row are all common practice. Nothing we found does them inside Postgres, from a
   model, with the status of the *linked* row, and without tying the apps to one framework.
2. **So build, but copy.** The design uses the common ideas. The research changed three things in it, below.
3. The nearest thing to buy is ZenStack. It would replace our access rules, not add to them.

## Who does what

| | Moves | Freeze by own status | Linked row's status | "All below are done" | Enforced in |
| --- | --- | --- | --- | --- | --- |
| **Our design** | list | yes | yes | yes | database |
| SAP CAP, status flows | `@from`, `@to` on actions | no: "CRUD ... can't be restricted" | not mentioned | own code | app server |
| Frappe / ERPNext | draft, submitted, cancelled, and workflows with roles and conditions | yes, built in | child tables freeze with their parent (forum) | Python condition | app server |
| Dataverse | allowed next values for each | not in the pages read | not in the pages read | not in the pages read | its platform |
| Ash state machine | from, to | no | own code | own code | app, or the `UPDATE` itself |
| ZenStack 3 | rules with `before()` | yes | yes | yes ("every" on a relation) | its TypeScript client |
| django-pgtrigger | list of pairs (`FSM`) | yes (`Protect`) | hand-written SQL | hand-written SQL | **database**, triggers from a declaration |
| lib_fsm, fsm_core | yes | no | no | no | database, as machines beside the rows |

## Could we use one of them?

- **django-pgtrigger** is our approach, proven, for Django models only. It confirms generated triggers; its code doesn't fit bundles.
- **ZenStack** covers the most. Its rules hold only for programs that use its client, while our contract says that any gateway will do and
  the database decides. Its rules are expressions, a language, which the family's principle excludes.
- **Frappe** is the closest in spirit and a whole platform: taking it means building the apps in it.
- **fsm_core** (Apache 2.0, 1.1.0 of June 2026) needs `pgmq` and keeps machines of its own. **lib_fsm**: the original is archived.
- **Cerbos, Cedar, OpenFGA** answer "may they?" from facts that the app sends. The app would still have to read the status, lock the row and
  obey. They add a service and close no gap here.
- **Postgres itself:** a `CHECK` can't look at other tables, and its documentation points to triggers for that. SQL assertions would
  fit `needs`; we found none in the notes of version 19.

## What it changed in the design

1. **A hole in `needs`, found because of Postgres's page on consistency. Measured:** when the one who finishes uses `REPEATABLE READ` or
   `SERIALIZABLE`, and another adds an unanswered row at that moment, the parent is finished with it. With the default,
   `READ COMMITTED`, it is refused as it should be. The page advises to check the level in the trigger; measured, that closes it.
2. **Nobody decides on their own, by default elsewhere.** Frappe's workflows refuse self-approval unless it is
   allowed, and XACML has a profile for such separation of duties. We had put it off as a rare rule of one app. Judgement: an approval without it is
   half an approval, so it should come with `then`. **For the owner to decide.**
3. **A status that nothing leads to is probably a mistake.** Dataverse demands a way from each active status to an inactive one.
   We take the mild form: `check` warns.

## What it confirmed

- From-to lists for moves: CAP, Dataverse, Ash and django-pgtrigger all have them.
- `409` for a wrong status: CAP answers the same.
- Lock the parent, then look, in the same transaction (thoughtbot). A later check at the end of the transaction only makes the gap smaller
  (Cybertec).
- Ash documents the mistake that we avoid: a status checked on a row that was read earlier can be out of date.
- Settings that grow variables and conditions end as a poor language (the "inner-platform effect"). It is the reason for the principle.

## Seen, and left out for now

- **Fields that stay open in a frozen row** (Frappe's "allow on submit"). One of our 13 apps needs it, but others ship it. The
  likeliest next setting; `change` on a field would be its place, and nothing now stands in its way.
- **A record of every move** (lib_fsm, fsm_core). `then` keeps one of approvals. Others stay out until an app needs them.
- Back to the status before (CAP), a role for each move and conditions in code (Frappe).

## Not settled

- Speed, and what others' users complain about: only documentation, one forum guide and blog posts were read.
- Which moves apps outside of `backend-template` need.

## Sources

1. SAP CAP, status-transition flows: https://cap.cloud.sap/docs/guides/services/status-flows
2. Frappe, docstatus: https://docs.frappe.io/framework/doctypes/docstatus
3. ERPNext, workflows: https://docs.frappe.io/erpnext/user/manual/en/workflows
4. Frappe forum, approval lifecycle (a user's guide): https://discuss.frappe.io/t/workflow-in-frappe-the-document-approval-lifecycle/157477
5. Dataverse, status reason transitions: https://learn.microsoft.com/en-us/power-apps/maker/data-platform/define-status-reason-transitions
6. Ash state machine: https://ash-state-machine.hexdocs.pm/readme.html
7. ZenStack, write policies: https://zenstack.dev/docs/orm/access-control/write-policies and post-update: https://zenstack.dev/docs/orm/access-control/post-update
8. django-pgtrigger, cookbook: https://django-pgtrigger.readthedocs.io/en/latest/cookbook/
9. lib_fsm: https://github.com/netwo-io/lib_fsm ; fsm_core: https://pgxn.org/dist/fsm_core/
10. Postgres, consistency in the application: https://www.postgresql.org/docs/current/applevel-consistency.html
11. Postgres, constraints: https://www.postgresql.org/docs/current/ddl-constraints.html ; notes of 19: https://www.postgresql.org/docs/19/release-19.html
12. thoughtbot, inserting state transitions (search extract): https://thoughtbot.com/blog/inserting-state-transitions-in-postgres
13. Cybertec, triggers as constraints (search extract): https://www.cybertec-postgresql.com/en/?p=8151
14. Cerbos, conditions (search extract): https://docs.cerbos.dev/cerbos/latest/policies/conditions
15. XACML, separation of duties (search extract): https://docs.oasis-open.org/xacml/xacml-3.0-duties/v1.0/xacml-3.0-duties-v1.0.html
16. Inner-platform effect (search extract): https://en.wikipedia.org/wiki/Inner-platform_effect
