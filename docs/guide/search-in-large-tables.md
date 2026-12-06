# Search in large tables

In a small table, search finds any part of a word: `uarter` finds "Quarterly report". To do that, DeskDB reads every text value of the table each time you search. That is fine for thousands of records and unusable for millions.

A **large table** (see [Table health](table-health.md): from `storage.large_rows` records, 1,000,000 on the standard profile) is searched another way. DeskDB keeps a **search index** for each text field, and search answers from the index in milliseconds.

## What changes

- **Whole words and word beginnings.** Every word you type must match a whole word, or the beginning of one, in one of the table's text fields. `quarter rep` finds "Quarterly report"; `uarterly` does not, because it starts in the middle of a word.
- **All words must match, in any order and in any field.** `invoice mül` finds a record that has "invoice" in one field and "Müller" in another.
- **No search syntax.** Quotes, `&`, `|`, `!`, brackets and the like are punctuation, not operators. Text that has no word in it (only punctuation) finds nothing.
- **Plain matching on purpose.** Words are compared as written, without stemming (`run` does not find "running" and the other way round), without stop words (every word counts, "the" too) and the same in every language. Capital letters do not matter; accents do: `muller` does not find "Müller".
- **Text fields only.** The index covers text, long text (rich text as its plain text, without the markup), email, URL and phone fields. Numbers, dates, options, people and computed fields are not searched in a large table; filter on them instead.
- **A hint.** The first time you search a large table, DeskDB tells you in one line that search finds whole words and word beginnings. The answers of the API carry `"matching": "words"`; the AI agent tool `deskdb_search` says which matching it used in its result.

The grid's search box, the search of a view and the search across a base (the command palette) all behave the same.

## When a table gets its index

- When a table becomes large and automatic indexes are on (`storage.auto_index`, and the base's own switch, see [Automatic indexes](automatic-indexes.md)), DeskDB builds one index per text field by itself, one at a time, in the background and without locking the table. The same happens when you add a text field to a large table.
- When automatic indexes are off, the table's health shows **Search is slow** (`search.slow`) with a button that builds the missing indexes. You need the schema right on the table.
- An index is dropped with its field when the field is deleted for good or converted to another type, and built again if the field is still a text field of a large table.

While an index is being built, and until every text field of the table has one, the table is searched the old way: any part of a word, reading every record. A table is only searched by words when **every** text field you may read has a ready index.

## Search across a base

The search across a base keeps its response time. A large table that has no ready index is given a few seconds; if it cannot be searched in that time, the answer says "Not searched: *table*, its search index is being built" (or "it has no search index yet") and goes on with the other tables. The tables that were searched are complete.

## What you may find

A field you cannot see is never searched, whether a rule hides it or it holds [personal data](personal-data.md) you may not see. Each field has its own index, so a hidden field's index is simply not used for you.

## For administrators

- The indexes are managed indexes (`deskdb.managed_indexes`, kind `fulltext`) of the [index advisor](automatic-indexes.md): `CREATE INDEX CONCURRENTLY ... USING gin (to_tsvector('simple', <text of the field>))`, built in the heavy lane. They take disk and make writes to those fields a little slower.
- After a build, DeskDB analyses the table once so that PostgreSQL knows how common the words are; until then searches for rare words can be slow.
- Language-aware search (stemming, stop words, accents folded) is not part of this; it would be a separate index per language.
