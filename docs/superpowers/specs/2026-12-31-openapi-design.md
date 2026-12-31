# The models as OpenAPI

2026-12-31. **Waiting for the owner's approval.** Nothing is built.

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
| An embedded model stored as columns | an object | its columns |
| A link with `many` | a list of ids | not in the row, only in `Details`: it is a table of its own |

## The shapes

For a model `shop:order`:

| Shape | Holds |
| --- | --- |
| `ShopOrder` | the row as it is read. Every field is there; a nullable one can be `null` |
| `ShopOrderCreate` | without fields that are `later` or `never`. Those with a default or nullable are optional, and so is `id` |
| `ShopOrderUpdate` | without `id` and fields that are `once` or `never`. All are optional |
| `ShopOrderDetails` | the row, with the rows it links to and those that link to it |
| `ShopOrderStatus` | the values of an enum field. A field that copies it uses the same one. `moves` are in its description |

- With access `workspace`, `workspace_id` and `created_by` are in the row, marked `readOnly`, and never in the other two.
- `shared` has no `Create` or `Update`, as nobody writes it through the API. `private` has no shape at all.
- A shape without fields is left out: a `payment` whose fields are all `once` has no `Update`.
- An embedded model has one shape, as `set` can't be inside it. A virtual one has one too.
- **Names always start with the domain**, also when the model's name is the only one: a second domain must not rename the first's types.
  Two names that come out the same are refused, with a message that names both.

### `Details`

One more level and no further: it holds plain rows, never another `Details`, so it can't loop.

- A link holds the row under the name of its field. With `--for tables` its `expense_id` stays beside it.
- Rows that link here are a list under their model's name (`decision`), or one row or `null` if the link is `one` (`payment`).
- If that name is taken, or several links come from the same model, it is `<model>_by_<link>`.
- The API must answer with these names. PostgREST can rename in the request.

### The types

- A type with a pattern or a list of values (`Country`, `Email`) is in the file once and referred to. Plain ones are written in place.
- What OpenAPI has a word for uses it: `default`, `enum`, `maxLength`, `minimum`, `readOnly`.
- `x-scalars` has the rest: the type's name, the target of a link (`to`, `many`, `one`), and limits without a word of their own, such
  as `gt` on an `int64` that is a string. No SQL types, indexes or rules.

## The one operation

`GET /schemas`, as in astroladb, but with a `schema` that refers to every shape, grouped by domain and model. Generators that drop what
nothing refers to then keep them all. Its description says that it is a list of the models and not an address of the API.

## Not part of it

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
- Examples made for a row, `Create` and `Update` pass the shape, and one with a field too many or too few doesn't.
- With `--for tables`: the columns of each shape are those of the planned tables, and `Create` and `Update` those of the grants. An
  integration test compares a row that PostgREST answers.
- By hand, once: TypeScript, Python, Go and Swift generated from `expenses`. Some generators support 3.1 only in part; the docs will say
  which worked. If an important one doesn't, the version is a question for the owner.

## Calls made while writing, to check

1. `--for` replaces the `--big-numbers` option that was discussed: links and embedded models differ too, not only numbers.
2. The operation refers to every shape, not only to the main ones, or some generators would drop `Create` and `Update`.
3. `ExpensesExpense`, not `Expense`: longer, but it never changes.
4. JSON only, `models` as the default, and `private` models left out.
