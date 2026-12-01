-- Field validation rules and default values.
ALTER TABLE datenbank.fields
    ADD COLUMN is_required   boolean NOT NULL DEFAULT false,
    ADD COLUMN is_unique     boolean NOT NULL DEFAULT false,
    ADD COLUMN default_value jsonb;
