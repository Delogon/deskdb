-- Deterministic sorting (M5-S10, docs/OPERATIONS.md "Sorting and collations").
--
-- The language a workspace's text is sorted in. The query engine turns it into
-- an ICU collation (or, where the server has no ICU, a fixed fallback) and
-- applies it to the ORDER BY of text fields and to ordering comparisons of
-- text. It never touches equality, grouping or unique indexes, so changing it
-- reorders lists and nothing else.
--
-- 'und' is the CLDR root collation: a sensible order for every language
-- (accents and case break ties, digits before letters) and the default until
-- an owner picks a language.
ALTER TABLE deskdb.workspaces
    ADD COLUMN sort_locale text NOT NULL DEFAULT 'und'
        CHECK (sort_locale ~ '^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$' AND length(sort_locale) <= 35);
