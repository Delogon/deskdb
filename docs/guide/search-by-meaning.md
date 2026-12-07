# Search by meaning

Normal search finds records that contain the words you type. Search by meaning finds records that are *about* what you type, even when they use other words: "printer will not start" finds a ticket that says "the device shows no power". It works on text and long-text fields that someone has made **searchable by meaning**.

This page explains how to set a field up. Searching itself is described where you search.

## What it needs

- **pgvector**, an extension of PostgreSQL. An instance admin sees on the **Extensions** page of the admin panel whether it is ready.
- **An AI provider with an embedding model** for the workspace. A workspace owner sets it up under the workspace's AI settings. DeskDB sends each text to that provider once and gets back a list of numbers (a *vector*) that stands for its meaning.
- **The schema right** on the table, to switch it on, pause it or switch it off.

If something is missing, the field's settings say what and who can change it instead of showing the switch.

## Switch it on

1. Open the field's settings (the field's menu, **Edit field**).
2. Under **Searchable by meaning**, choose **Make searchable by meaning…**.
3. DeskDB shows what it will send and where: the text of this field of every record, cut after a set number of characters (8,000 by default), and again whenever it changes. You also see an estimate: how many records, how many characters, the cost where the provider's price is known, and the share of this month's AI budget.
4. Choose **Send and make searchable**.

The vectors are made in the background. The settings show the progress ("Making vectors: 640 of 2,000 records"). You can keep working; records you add or change while it runs are taken care of too. When a value changes later, only that value is sent again, and only if its text really changed.

Only the text is sent. Formatting of a rich-text field is removed first. If the instance reduces e-mail addresses, phone numbers and similar values before sending them to the AI provider, the consent text says so.

## Personal data

A field marked as [personal data](personal-data.md) can only be sent when the workspace allows personal data to go to the AI provider. Then the dialog asks you to confirm it once more. If the workspace does not allow it, the field cannot be made searchable by meaning.

If a field is marked as personal data later, or the workspace stops allowing it, DeskDB switches search by meaning off for that field and drops its vectors within the hour.

Search by meaning only searches fields you can read in full. A hidden field, or a personal data field you may not see, is left out of your search.

## Pause, resume and switch off

- **Pause** stops making vectors. Search goes on with the vectors that exist.
- **Resume** goes on where it stopped.
- **Switch off and drop the vectors** removes the vectors at once. Switching it on again sends all texts again.

DeskDB pauses a field by itself when:

- the month's AI budget is used up. It goes on at the start of the next month;
- the AI provider keeps failing. Resume when it works again;
- pgvector is missing, for example after a restore onto another server. It goes on when the extension is back.

Deleting the field or changing it to a type that is not text drops its vectors too.

## A new model

When the workspace switches to another embedding model, the field keeps its old vectors and the settings offer **Embed again with the new model…**. All texts are then sent again. Search goes on with the old vectors until every record has a new one; then DeskDB switches over in one step.

## Searching

Open the search box of a base (Ctrl+K). Once at least one field you may read in full is searchable by meaning, a switch appears under the box with three kinds of search:

- **By text**: as before. Any part of a word, or on large tables whole words and word beginnings.
- **By meaning**: records that are about what you typed, even when they use other words. "Cannot sign in" finds a ticket that says "password reset fails".
- **Both**: the two lists are merged (reciprocal rank fusion), so a record that matches the words and the meaning comes first. Use it when you are not sure: exact names and numbers are found by text, paraphrases by meaning.

The choice is remembered for you in this browser. Searches by meaning and both list records only, at most 100 in all pages; names of tables, views and fields are found by text. Each result says why it was found (text, meaning, or both) and in which field. Across tables the lists are merged by rank, not by distance, because two fields may use different models.

Open a record and its drawer lists **Similar records**. They come from the vectors already stored for that record, so this makes no call to the provider and costs nothing.

### What it costs and what leaves the instance

- The text you type is sent to the AI provider to turn it into a vector, once per search (the same text again within ten minutes is remembered). Nothing else leaves: the vectors of your records stay in the database.
- Each such search uses the workspace's AI budget. When the budget is used up, the provider fails or does not answer within a few seconds, **Both** shows the text results with a note; **By meaning** says why it cannot answer.
- Each member may make a limited number of these searches per minute (setting **search.meaning_per_minute**, shown in the workspace's AI settings); an API token has an hourly cap over MCP (**search.meaning_per_token_hour**). Over the limit, **Both** falls back to text.
- A field you may not read in full (hidden from your role, or personal data that you see masked or as a pseudonym) is never used to rank for you: your results are the same as if that field had no vectors.

### Agents

The MCP tool `deskdb_search` has the argument `mode` (`text`, `meaning` or `hybrid`). It is for questions and paraphrases, not for exact names or numbers, and it spends the operator's AI budget, so it is capped per token and hour.

## Big tables

On a small table, search compares the question with every vector. That is exact and fast enough. When the field has more vectors than the setting **embeddings.exact_rows** (50,000 on the standard profile, 20,000 on the small `pi` and `mini` profiles), DeskDB builds an index for it in the background, which makes search fast and very slightly less exact. [Table health](table-health.md) says when a field searches without an index, how long the last search took, and when vectors are behind or paused.

## Backups and copies

Backups and snapshots include the vectors. A copy of a base keeps them, so its fields need not be sent again. A restore onto a server without pgvector leaves the vectors out and pauses the fields. Once the extension is installed, they go on by themselves within the hour, and every text is sent to the AI provider again to make the vectors anew.
