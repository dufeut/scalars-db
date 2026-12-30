# Taking a value out of an enum

Until now a version that takes a value out of an enum is refused (`enum_value_removed`), and so is the rollback of a version that added
one, also when no row has the value. A status added by mistake stays for good. It is a limit of migrations, not a new setting: the models
file says nothing new.

## What happens

- **No row has the value:** it goes, by `apply` and by `rollback`. No row changes.
- **Some rows have it:** nothing of the revision runs. The code stays `enum_value_removed`, and the message says the value, the field and
  how many rows:
  `revision 3 takes "returned" out of status in expenses:expense, but 2 rows have it; change those rows first; nothing of the revision was applied`.
  A value is a word of the models file, not the content of a row, so the message may hold it.
- **scalars-db never changes such rows.** Which value they should get is the author's to say, in SQL.
- A copy of the field is counted too, under its own name, also one that gets a shorter list of its own.
- What names the value elsewhere (`default`, `moves`, conditions) must change in the same version. The models' own check says so already.
- It isn't destructive: nothing is lost. `plan` says when a table is rewritten.
- A revision is judged at its end, as for limits: a value that goes in one step and comes back in a later one never went.

## How

**With access rules** an enum is text with a check. The rows outside a new check are counted before a revision already, and the check is
replaced. Only the refusal is in the way, and the message.

**Without them** it is an enum type, and Postgres can't take a value out of one. The type is made again, in one transaction: the old one is
renamed, the new one made, each column converted (its default off before, on after), the old one dropped. Postgres rewrites those tables, with the app waiting.
This comes at the end of the revision, after the backfills. Until then the type has the values of before and after.

**A rollback that brings a value back** makes the type again too. A rollback is one transaction, and Postgres doesn't let a value be used,
not even as a default, in the transaction that adds it to a type. For a type made there it does.

## Limits, said in the README

- A view, or a trigger that names the column, stops the rebuild of an enum type (`sql_failed`; nothing of that transaction stays). So does anything
  else of the author's that uses the type. scalars-db never drops these.
- A row that gets the value while a revision runs stops it at the end: change the row and run it again.
- Values inside `jsonb` are neither counted nor checked by the database, as with limits.

## Not part of this

- Renaming a value, or saying in the models what the rows get instead. No app asked for it.
- Counting before a text becomes an enum type. That fails as before, with `sql_failed`.
