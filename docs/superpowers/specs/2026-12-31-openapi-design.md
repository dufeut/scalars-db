# The models as OpenAPI

2026-12-31. **Approved by the owner on 2026-12-31.** Built the same day.

## Why

A models file is already the contract, but only `scalars` and `scalars-db` can read it. So people write `interface User`, the
request types and the API's docs by hand, beside the model. One OpenAPI file with the shapes of every model lets the generators that
exist already make all of these.

The owner works with PostgREST, Hasura and APIs of his own, depending on the project. The file must be useful with each.

## The command

    scalars-db openapi <bundle> [--to <n>] [--for models|tables] [--out <file>]

- Reads a bundle, as every command does. Needs no database. `--to` takes an earlier version; without it, the last.
- Writes OpenAPI 3.1 as JSON to stdout, or to `--out`. (`>` in Windows PowerShell can write another encoding than UTF-8.)
- In the core: `scalarsdb.OpenAPI(bundle []byte, o OpenAPIOptions) ([]byte, error)`. It prints nothing.
- The same bundle and flags give the same bytes, so the file can be committed and compared in CI. Fields keep the order of the models.

### `--for`

A row doesn't look the same everywhere, as the plan of the expenses app shows:

| | `models` (default) | `tables` |
| --- | --- | --- |
| For | an API of your own, which validates with `scalars` | PostgREST, and Hasura with its default names |
| A link | `expense` | `expense_id` |
| `int64`, `uint64`, `decimal`, `decimal128` | string, exact | number; still a string inside `jsonb` |
| Bytes, `duration`, `time` | as `scalars` writes them | text as Postgres writes it, without a pattern |
| An embedded model stored as columns | an object | its columns |
| A link with `many` | a list of ids | left out: it is a table of its own |

## The shapes

For a model `shop:order`:

| Shape | Holds |
| --- | --- |
| `ShopOrder` | the row as it is read. Every field is there; a nullable one can be `null` |
| `ShopOrderCreate` | without fields that are `later` or `never`. Those with a default or nullable are optional. So is `id`, but with `--for tables` only if the project has `id_default`: nobody else makes one |
| `ShopOrderUpdate` | without `id` and fields that are `once` or `never`. All are optional |
| `ShopOrderStatus` | the values of an enum field. A field that copies it uses the same one. `moves` are in the description of the field in `Update`, as a copy can have others |

- With access `workspace`, `workspace_id` and `created_by` are in the row, marked `readOnly`, and never in the other two.
- `shared` has no `Create` or `Update`, as nobody writes it through the API. `private` has no shape at all.
- A shape without fields is left out: a `payment` whose fields are all `once` has no `Update`.
- Fields that the database fills by itself (`since`, `last_change`) count as `never`, also in a project without access rules.
- An embedded model has one shape, and only if something in the file holds it, as `set` can't be inside it. A virtual one has one too.
- **Names always start with the domain**, also when the model's name is the only one: a second domain must not rename the first's types.
  Two names that come out the same are refused, with a message that names both.

### The types

- A type with a pattern or a list of values (`ScalarCountry`, `ScalarEmail`) is in the file once and referred to. Without the
  prefix, generators have to rename a `Date` or an `Int64`, which their languages have already. Plain ones are written in place.
- What OpenAPI has a word for uses it: `default`, `enum`, `maxLength`, `minimum`, `readOnly`.
- `x-scalars` has the rest: the type's name, the target of a link (`to`, `many`, `one`), and limits without a word of their own, such
  as `gt` on an `int64` that is a string. No SQL types, indexes or rules.
- `info` has `"x-scalars": { "format": 1 }`. Adding a key keeps the number; changing what one means raises it.

## To last

- **The shapes are worked out apart from the writing of OpenAPI**: first plain Go values for every shape and field, then one writer. If
  another standard takes OpenAPI's place, only the writer changes. No plugins.
- **Exact numbers are strings** unless the engine sends numbers, as JSON readers turn those into floating point. The file says what arrives.
- The models don't follow the conventions of PostgREST or Hasura. What differs is in `--for tables`, and nowhere else.
- Later, and apart from this: PostgREST may send exact strings through its domain representations (casts from `scalars.int64` to
  `json`). Not tried.

## The one operation

`GET /schemas`, as in astroladb, but with a `schema` that refers to every shape, grouped by domain and model. Generators that drop what
nothing refers to then keep them all. Its description says that it is a list of the models and not an address of the API.

## Not part of it

**A row with its linked rows** (`Details`), dropped by the owner on 2026-12-31 as fragile. Its names would be made up here, an API would have to
answer with the same ones, and a second link between two models would rename a field. Whoever needs one joins the shapes in a line of their
own code, as `ExpensesExpense & { decision: ExpensesDecision[] }`; `x-scalars` says where each link leads. It can be added later without
changing any other shape.

Real endpoints, filters, sorting, pages and errors (each engine has its own), code for any language, YAML, and settings in `$db`: this
only reads those there are.

`README.md` says "no code generation". It will say that the shapes are written as OpenAPI, and that code is left to other tools.

## Approaches

| | For | Against |
| --- | --- | --- |
| **In `scalars-db`, in Go** (the owner's choice) | one command line; `$db` is read by the same code as in `apply`, so the two can't drift apart; it knows the real columns, which `--for tables` needs | no `npx`; this repo does one thing more than migrations |
| A TypeScript tool of its own | `npx`, small | a second reader of `$db` |
| In `scalars` | nearest to the types | `scalars` must ignore `$db` |

## Tests

- Golden files of `expenses`, `inspections` and `tickets`, for both values of `--for`.
- Every golden file is checked against the official JSON Schema of OpenAPI 3.1.
- Examples made for a row, `Create` and `Update` pass the shape, and one with a required field too few doesn't. A field too many is
  refused in `Create` and `Update` only: a row may get new fields later, and who reads it must not break.
- With `--for tables`: the columns of each shape are those of the planned tables, and `Create` and `Update` those of the grants. An
  integration test compares a row that PostgREST answers.
- By hand, once: TypeScript, Python, Go and Swift generated from `expenses`. Some generators support 3.1 only in part; the docs will say
  which worked. If an important one doesn't, the version is a question for the owner.

## Calls made while writing, approved with the design

1. `--for` replaces the `--big-numbers` option that was discussed: links and embedded models differ too, not only numbers.
2. The operation refers to every shape, not only to the main ones, or some generators would drop `Create` and `Update`.
3. `ExpensesExpense`, not `Expense`: longer, but it never changes.
4. JSON only, `models` as the default, and `private` models left out.
