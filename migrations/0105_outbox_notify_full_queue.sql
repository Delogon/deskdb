-- PostgreSQL's queue for NOTIFY is shared by every database and login of the server. In a full
-- queue the commit of a transaction that notifies fails, so a program with a login of its own could
-- stop every write of DeskDB. When the queue fills up, the notification is left out: the relay
-- looks at the outbox itself every few seconds (outbox.pollEvery).
CREATE OR REPLACE FUNCTION deskdb.notify_outbox() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF pg_catalog.pg_notification_queue_usage() < 0.25 THEN
        PERFORM pg_notify('deskdb_outbox', '');
    END IF;
    RETURN NEW;
END;
$$;
