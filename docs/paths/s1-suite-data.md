# S1: Data from the other nine products

Issue: [#32](https://github.com/occupysaas/datawell/issues/32)

- **Area:** Suite
- **Size:** Large
- **Needs:** [J2](j2-schedules.md), [C4](c4-upload-files.md)
- **For 0.1.0:** no

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Copy data into tables on a schedule, from a read-only copy of each product's PostgreSQL database, as [the intended use](../intended-use.md) describes. Where a product's API is the better way, use that:

| Product | For example |
|---|---|
| Zeroauthy | people, organizations and sign-in logs |
| Whisperwell | public channels, topics and message counts |
| SereneHR | people and time off, only the fields that an administrator picks |
| Greetwell | contacts and conversations |
| SalesCompel | accounts, contacts, opportunities and own objects |
| Signxline | envelopes and their status, not the documents |
| Gidora | projects, issues and their history |
| Sophidora | spaces, pages and labels |
| Servidora | incidents, requests and other tables |

- **One table of people** that joins what the products know about the same employee or user: employees from SereneHR, accounts from Zeroauthy, and who does what in the others. Reports about people start from there.
- **Data from a product of your own,** from its PostgreSQL or MySQL database or its API, with a copy per day so that people can ask how things changed. A site with a few million rows is the example to test with.
- One shared part for sign-in, pages, limits and picking up where the last run stopped, so that a product takes little code. One pull request per product.
- Never pay, medical data, private messages, passwords or keys by default. A database holds all of these, and the product's own access checks don't apply there. So each product has a list of tables and columns that may be copied, and everything else is left out.

## Out of scope

- Writing to a product's database.
- Asking a database directly, without a copy ([#95](https://github.com/occupysaas/datawell/issues/95)).

## Code areas

- `connectors/`

## Decisions needed

- How access in the source is kept in the tables.
- How to recognize the same person in two products, without mixing up two people who share an email address or a name.
- Whether the other products also read people from DataWell, and how. Until that is decided, data only comes in.
- What happens when a product changes its tables in a new version.
- Which connector to use for MySQL. The official one for Java has the GPL.
- Which product comes first. A product whose API lacks something gets an issue in its own repository.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-s1-suite-data-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-s1-suite-data.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `s1-suite-data`. The pull request says `Closes #32`.
