-- Tell the relay about each new event. A notification sent inside a
-- transaction reaches its listeners only when the transaction commits, so an
-- event is never announced before it exists, nor for a change that was rolled
-- back. Before this trigger the relay only saw events when it started.
CREATE FUNCTION datenbank.notify_outbox() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    PERFORM pg_notify('datenbank_outbox', '');
    RETURN NEW;
END;
$$;

CREATE TRIGGER outbox_notify
    AFTER INSERT ON datenbank.outbox
    FOR EACH ROW EXECUTE FUNCTION datenbank.notify_outbox();
