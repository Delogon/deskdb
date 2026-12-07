-- A table whose records may be read but not changed while a job rewrites it
-- (M7 wave 3: the conversion of M7-D15). NULL: writable. Otherwise
-- {"reason": "convert", "jobId": "<heavy job id>"}: record writes, imports,
-- deletes, restores from the trash and changes of the table's fields are
-- refused with the job's progress; reads, views and exports continue. The job
-- clears it when it ends, and the heavy lane's recovery clears it after a
-- crash when the job is gone.
ALTER TABLE deskdb.tables ADD COLUMN write_block jsonb;
