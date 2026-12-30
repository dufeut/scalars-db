# A field that depends on another: `required_when` and `only_when`

Status: approved by the owner on 2026-12-30, with approach 1, and built the same day. What turned out otherwise:

- `"given"` on a field that the database empties by itself is refused for `only_when` alone. For `required_when` the need goes with it.
- `then` is refused by the statuses before it and after it, for `only_when` too.
- An upsert must also fit as a new row: Postgres checks that one before it looks for the row that is there.
- `attack` sets these checks aside in its own transaction. It doesn't change the other field in each try.

## Why

Three of the 13 apps in `backend-template` have such a rule, each as a `CHECK` by hand. Read closely, they are not the same rule:

| App | Rule | Shape |
| --- | --- | --- |
| inspections | a `problem` needs a comment | **required** when another field has a value |
| crm | a reason for losing only once the deal is `lost` | **only allowed** when another field has a value |
| contracts | it renews only if it has an end date | **only allowed** when another field is filled in |

So "a field required because of another", as the list of ideas called it, would cover one app. Two words cover all three. No other app has either rule.

Today each is a trigger of about 9 lines, as `drift` reports a `CHECK` that isn't in the models.

## What it looks like

```json
"result":  { "type": "enum", "values": ["ok", "problem", "not_applicable"], "nullable": true },
"comment": { "type": "text", "nullable": true, "blank": false, "$db": { "required_when": { "result": ["problem"] } } }
```

```json
"lost_reason":   { "type": "text", "nullable": true, "$db": { "only_when": { "status": ["lost"] } } },
"renews_months": { "type": "int32", "nullable": true, "$db": { "only_when": { "ends_on": "given" } } }
```

- **`required_when`**: while this holds, the field can't be empty. **`only_when`**: while this doesn't hold, it must be empty.
- The condition has the form of all the others, `{ "<field>": [values] }`, about fields of the row itself. Several must all hold; there is no "or".
- `"given"` in place of the list: the other field is filled in, whatever with. Only this word is new in the form, and only here.
- The other field may be empty. Then it has none of the values.
- Empty means null. An empty text counts as filled in, so a comment that must say something also gets `"blank": false`, which exists.
- A field may have both, for a reason that is there exactly when a deal is lost.

## How it behaves

- **It is about the row as it is after the request.** So `status` and `lost_reason` go in one request, and reopening a deal must empty the reason in
  the same request. Nothing is emptied by itself: that would delete what somebody wrote.
- It holds for every login, a program of yours too, like limits and unlike the rules on a status. It works without access rules.
- What a person gets is Postgres's `23514`, HTTP 400, with the name of the check, as for a limit.
- When a version brings the rule, `apply` first counts the rows that break it, and stops before it changes anything: the field and how many.
  So does `rollback`.

## What is refused, with the place and the reason

- Either word on a required field, on a `many` link, or inside an embedded model.
- A condition on the field itself, on one of another row, or on a field that doesn't exist. With a list: on anything but an enum or a boolean. With `"given"`: on a
  required field, as it always holds.
- `only_when` with a `default`, which would fill the field in when it must be empty.
- Both on one field where they contradict: required for a value for which `only_when` forbids it. No row could have that value.
- `required_when` on a field that nobody can fill in (`"set": "never"`), or that the database empties by itself: a `person`, or a link with `set_null`. Else somebody
  couldn't leave the workspace, or a row couldn't be deleted. The same for `"given"` on such a field.
- `required_when` on a status that a decision sets (`then`): the decision can't send the other field, so it would always fail.
- Removing a field that a condition names, or a value of its enum. Renames are followed.

## Approaches

**1. In `$db`, as a check of the table. Recommended.** One line per rule, and the database can always judge, also a `PATCH` that sends one of the two
fields. Built in scalars-db and Studio only. The price: `validate` in the app doesn't know the rule, so a form shows it only if its author reads it from the models, or
after the database has refused.

**2. In `scalars`, as the list of ideas had it.** Forms and every language would check it too. But `validate` sees only what is sent: with a `PATCH` of one field it
can't say, so the database would have to do it anyway. It is work in Postgres and four languages, and a release of scalars, for three apps. It can follow later: the words and
their form would stay the same.

**3. No setting: `drift` and `attack` leave an author's own `CHECK` alone.** The smallest work, 1 line of SQL per rule, and it would cover "two fields in order" as
well, which three apps need. But Postgres drops such a check without a word when a field in it is removed, a changed enum stops on it, nobody counts the rows beforehand in a
message one can read, and `attack` would need to be told which rows fit. The rules would also stay out of the models, where Studio could show them.

## Tried on Postgres 16

With a throwaway table: all three rules as checks, an empty other field, both fields in one request, and a rename, which the check follows. Removing a field drops the check
silently, so scalars-db must refuse or do that itself.

## What changes in the parts

- **scalars-db:** reading and refusing the settings; a check of the table over two columns, where all checks today are about one; counting beforehand; the order of steps
  within a revision, as neither field may be missing while the check is there; `drift`; `attack`, which must make rows that fit.
- **`contract/`:** the words, their schema, and cases in `db-cases.json`, so that Studio gives the same verdicts.
- **Studio:** carries both settings, renames in them, and shows them with the field. Its editor comes after the JSON.
- **The trial:** in inspections the trigger of 9 lines goes; its own checks must still pass.

## Left out

- Two fields in order (`ends_on` not before `starts_on`): 3 apps, but a comparison, so a design of its own.
- Emptying a field by itself, and conditions on the linked row. Nobody needs them.
- "This or that field": 1 app (stock). It stays SQL.
